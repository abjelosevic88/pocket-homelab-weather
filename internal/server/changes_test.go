package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-weather/internal/store"
)

type feedChange struct {
	Kind   string          `json:"kind"`
	ID     string          `json:"id"`
	Op     string          `json:"op"`
	Record json.RawMessage `json:"record"`
}

type feedAnswer struct {
	Format  string         `json:"format"`
	Cursor  string         `json:"cursor"`
	Reset   bool           `json:"reset"`
	Full    bool           `json:"full"`
	More    bool           `json:"more"`
	Meta    map[string]any `json:"meta"`
	Changes []feedChange   `json:"changes"`
}

func (a *app) feed(tok, query string) feedAnswer {
	a.t.Helper()
	code, body := a.raw(tok, "GET", core.ChangesPath+query, "", nil)
	var out feedAnswer
	if code != 200 || json.Unmarshal(body, &out) != nil || out.Format != core.ChangesFormat {
		a.t.Fatalf("changes%s: %d %s", query, code, body)
	}
	return out
}

func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("%v: %s", err, a)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return reflect.DeepEqual(x, y)
}

func fp(v float64) *float64 { return &v }

// feedData gives Alice two places with several diary days (one with a note)
// and Bob a place and days of his own. It returns Alice's two place ids.
func feedData(t *testing.T, a *app) (int64, int64) {
	t.Helper()
	ctx := t.Context()
	l1 := n(id(a.expect(201, a.alice, "POST", "/api/v1/locations", sarajevo())))
	l2 := n(id(a.expect(201, a.alice, "POST", "/api/v1/locations", map[string]any{"name": "Mostar", "country": "Bosnia and Herzegovina", "lat": 43.3433, "lon": 17.8081})))
	lb := n(id(a.expect(201, a.bob, "POST", "/api/v1/locations", map[string]any{"name": "Vienna", "lat": 48.2082, "lon": 16.3738})))
	save := func(uid, loc int64, date string, code int, tmax float64) {
		d := store.DayRecord{LocationID: loc, Date: date, Code: code, TMin: fp(tmax - 8), TMax: fp(tmax), Precip: fp(1.5), Wind: fp(12), Gust: fp(30),
			SunshineH: fp(4.25), Pollen: map[string]float64{"grass": 12}}
		if date == "2026-11-21" {
			d.Snow, d.AQI, d.UV = fp(2), fp(31), fp(1.5)
		}
		if err := a.st.SaveDay(ctx, uid, d); err != nil {
			t.Fatal(err)
		}
	}
	alice, bob := a.ids["Alice"], a.ids["Bob"]
	for i, date := range []string{"2026-11-20", "2026-11-21", "2026-11-22", "2026-11-23", "2026-11-24"} {
		save(alice, l1, date, 3, 10+float64(i))
	}
	save(alice, l2, "2026-11-22", 61, 14)
	save(alice, l2, "2026-11-23", 0, 16)
	save(bob, lb, "2026-11-22", 71, 2)
	save(bob, lb, "2026-11-23", 73, 1)
	a.ok(a.alice, "PUT", fmt.Sprintf("/api/v1/diary/%d/2026-11-24", l1), map[string]any{"note": "First snow on Trebević"})
	a.ok(a.bob, "PUT", fmt.Sprintf("/api/v1/diary/%d/2026-11-22", lb), map[string]any{"note": "Bob's note"})
	return l1, l2
}

// The full listing is the export, element by element: the same places and
// diary days in the same order and the same shape, and the export's
// top-level facts as meta.
func TestChangeFeedFullIsTheExport(t *testing.T) {
	a := moveLinks(t)
	feedData(t, a)
	for _, who := range []string{"alice", "bob"} {
		code, body := a.raw("pcx_"+who+"_export", "GET", "/api/v1/export.json", "", nil)
		if code != 200 {
			t.Fatalf("export: %d %s", code, body)
		}
		var top map[string]json.RawMessage
		var doc struct {
			Locations []json.RawMessage `json:"locations"`
			Days      []json.RawMessage `json:"days"`
		}
		if json.Unmarshal(body, &top) != nil || json.Unmarshal(body, &doc) != nil {
			t.Fatal(string(body))
		}
		full := a.feed("pcx_"+who+"_export", "?full=1")
		if !full.Full || full.Reset || full.More || full.Cursor == "" {
			t.Fatalf("%s full: %+v", who, full)
		}

		// meta: the export's top-level scalars, nothing else
		for k, raw := range top {
			if strings.HasPrefix(string(raw), "[") {
				continue
			}
			var v any
			_ = json.Unmarshal(raw, &v)
			got, ok := full.Meta[k]
			if !ok || (k != "exported_at" && !reflect.DeepEqual(got, v)) {
				t.Errorf("%s meta %s = %v, the export has %v", who, k, got, v)
			}
		}
		if len(full.Meta) != 3 || full.Meta["app"] != "pocket-weather" || full.Meta["exported_at"] == "" {
			t.Errorf("%s meta: %v", who, full.Meta)
		}
		if _, ok := full.Meta["schema_version"]; ok {
			t.Errorf("meta has a schema_version the export does not have: %v", full.Meta)
		}

		var locs, days []feedChange
		for _, c := range full.Changes {
			if c.Op != "upsert" {
				t.Errorf("full listing with %+v", c)
			}
			switch c.Kind {
			case "location":
				locs = append(locs, c)
			case "day":
				days = append(days, c)
			default:
				t.Errorf("kind %q", c.Kind)
			}
		}
		check := func(kind string, got []feedChange, want []json.RawMessage, idOf func(map[string]any) string) {
			if len(got) != len(want) {
				t.Fatalf("%s: %d %s in the feed, %d in the export", who, len(got), kind, len(want))
			}
			for i := range want {
				var el map[string]any
				_ = json.Unmarshal(want[i], &el)
				if got[i].ID != idOf(el) || !sameJSON(t, got[i].Record, want[i]) {
					t.Errorf("%s %s #%d:\nfeed   %s %s\nexport %s", who, kind, i, got[i].ID, got[i].Record, want[i])
				}
			}
		}
		check("location", locs, doc.Locations, func(m map[string]any) string { return id(m) })
		check("day", days, doc.Days, func(m map[string]any) string {
			return fmt.Sprintf("%s:%s", itoa(int64(num(m, "location_id"))), m["date"])
		})
		if who == "alice" && (len(locs) != 2 || len(days) != 7) {
			t.Fatalf("alice: %d places, %d days", len(locs), len(days))
		}
		if who == "bob" && (len(locs) != 1 || len(days) != 2) {
			t.Fatalf("bob: %d places, %d days", len(locs), len(days))
		}
	}
}

// From a cursor: only what changed for the person, as it is now, and what
// is gone as deletions, the days of a deleted place included. A refresh that
// brings the same weather is not a change; one that brings other weather is.
func TestChangeFeedSinceCursor(t *testing.T) {
	a := moveLinks(t)
	l1, l2 := feedData(t, a)
	ctx := t.Context()
	alice := a.ids["Alice"]
	tok := "pcx_alice_export"

	start := a.feed(tok, "")
	if !start.Reset || start.Cursor == "" || len(start.Changes) != 0 {
		t.Fatalf("no cursor: %+v", start)
	}
	if again := a.feed(tok, "?since="+url.QueryEscape(start.Cursor)); again.Reset || len(again.Changes) != 0 {
		t.Fatalf("nothing changed yet: %+v", again)
	}

	day := func(uid, loc int64, date string) store.DayRecord {
		d, err := a.st.GetDay(ctx, uid, loc, date)
		if err != nil {
			t.Fatal(err)
		}
		return *d
	}
	// the check refreshes a day with the weather it already has: no change
	same := day(alice, l1, "2026-11-20")
	same.Pollen = map[string]float64{}
	if err := a.st.SaveDay(ctx, alice, same); err != nil {
		t.Fatal(err)
	}
	if got := day(alice, l1, "2026-11-20"); got.UpdatedAt != same.UpdatedAt {
		t.Fatalf("a refresh with the same weather touched the day: %s → %s", same.UpdatedAt, got.UpdatedAt)
	}
	// … and with other weather: a change
	other := day(alice, l1, "2026-11-21")
	other.TMax = fp(17.5)
	other.UV, other.AQI = nil, nil // kept from before, as the check does
	if err := a.st.SaveDay(ctx, alice, other); err != nil {
		t.Fatal(err)
	}
	// a note written, a day added, a day deleted
	a.ok(a.alice, "PUT", fmt.Sprintf("/api/v1/diary/%d/2026-11-22", l1), map[string]any{"note": "Fog all day"})
	if err := a.st.SaveDay(ctx, alice, store.DayRecord{LocationID: l1, Date: "2026-11-25", Code: 2, TMax: fp(9)}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.DB.ExecContext(ctx, `DELETE FROM days WHERE user_id = ? AND location_id = ? AND date = '2026-11-23'`, alice, l1); err != nil {
		t.Fatal(err)
	}
	// a place deleted: its diary goes with it
	a.expect(204, a.alice, "DELETE", fmt.Sprintf("/api/v1/locations/%d", l2), nil)
	// Bob's changes are his
	lb := a.list(a.bob, "/api/v1/locations")[0].(map[string]any)
	a.ok(a.bob, "PUT", "/api/v1/diary/"+id(lb)+"/2026-11-23", map[string]any{"note": "Bob again"})
	graz := id(a.expect(201, a.bob, "POST", "/api/v1/locations", map[string]any{"name": "Graz", "lat": 47.0707, "lon": 15.4395}))

	got := a.feed(tok, "?since="+url.QueryEscape(start.Cursor))
	if got.Reset || got.Full || got.More || got.Cursor == start.Cursor {
		t.Fatalf("since: %+v", got)
	}
	var list []string
	byKey := map[string]feedChange{}
	for _, c := range got.Changes {
		k := c.Kind + " " + c.ID + " " + c.Op
		list = append(list, k)
		byKey[c.Kind+" "+c.ID] = c
	}
	sort.Strings(list)
	d := func(loc int64, date, op string) string { return fmt.Sprintf("day %d:%s %s", loc, date, op) }
	want := []string{
		d(l1, "2026-11-21", "upsert"), d(l1, "2026-11-22", "upsert"), d(l1, "2026-11-23", "delete"), d(l1, "2026-11-25", "upsert"),
		d(l2, "2026-11-22", "delete"), d(l2, "2026-11-23", "delete"),
		fmt.Sprintf("location %d delete", l2),
	}
	sort.Strings(want)
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("changes since the cursor:\n got %v\nwant %v", list, want)
	}

	// each upsert is the day as the export now writes it
	_, body := a.raw(tok, "GET", "/api/v1/export.json", "", nil)
	var doc struct {
		Days []json.RawMessage `json:"days"`
	}
	_ = json.Unmarshal(body, &doc)
	exported := map[string]json.RawMessage{}
	for _, raw := range doc.Days {
		var r store.DayRecord
		_ = json.Unmarshal(raw, &r)
		exported[r.Key()] = raw
	}
	for _, c := range got.Changes {
		if c.Op == "upsert" && !sameJSON(t, c.Record, exported[c.ID]) {
			t.Errorf("%s %s:\nfeed   %s\nexport %s", c.Kind, c.ID, c.Record, exported[c.ID])
		}
	}
	var rec store.DayRecord
	_ = json.Unmarshal(byKey[fmt.Sprintf("day %d:2026-11-21", l1)].Record, &rec)
	if rec.TMax == nil || *rec.TMax != 17.5 || rec.UV == nil || *rec.UV != 1.5 {
		t.Errorf("the refreshed day: %+v", rec)
	}
	_ = json.Unmarshal(byKey[fmt.Sprintf("day %d:2026-11-22", l1)].Record, &rec)
	if rec.Note != "Fog all day" {
		t.Errorf("the noted day: %+v", rec)
	}

	// read up to the head: nothing more
	if next := a.feed(tok, "?since="+url.QueryEscape(got.Cursor)); next.Reset || len(next.Changes) != 0 {
		t.Fatalf("after the head: %+v", next)
	}
	// Bob sees his own changes and none of Alice's
	b := a.feed("pcx_bob_export", "?since="+url.QueryEscape(start.Cursor))
	var bobs []string
	for _, c := range b.Changes {
		bobs = append(bobs, c.Kind+" "+c.ID+" "+c.Op)
	}
	sort.Strings(bobs)
	if want := []string{"day " + id(lb) + ":2026-11-23 upsert", "location " + graz + " upsert"}; !reflect.DeepEqual(bobs, want) {
		t.Fatalf("bob's changes:\n got %v\nwant %v", bobs, want)
	}
}

// The feed is part of the export: a link reaches it with move:export only.
func TestChangeFeedLinkScope(t *testing.T) {
	a := moveLinks(t)
	feedData(t, a)
	for _, c := range []struct {
		tok, query string
		want       int
	}{
		{"pcx_alice_export", "?full=1", 200},
		{"pcx_alice_export", "", 200},
		{"pcx_alice_import", "?full=1", 403},
		{"pcx_alice_read", "?full=1", 403},
		{a.alice, "?full=1", 200}, // the person's own token, as any route
		{"", "?full=1", 401},
	} {
		if code, body := a.raw(c.tok, "GET", core.ChangesPath+c.query, "", nil); code != c.want {
			t.Errorf("%s GET %s%s → %d, want %d (%s)", c.tok, core.ChangesPath, c.query, code, c.want, body)
		}
	}
	req := func(method string) *http.Request { return httptest.NewRequest(method, core.ChangesPath, nil) }
	if !linkAllows([]string{core.ScopeMoveExport}, req("GET")) || linkAllows([]string{core.ScopeMoveExport}, req("DELETE")) ||
		linkAllows([]string{core.ScopeMoveImport}, req("GET")) || linkAllows([]string{"weather:read", "weather:write"}, req("GET")) {
		t.Fatal("linkAllows: only GET with move:export")
	}
}

// A place given to someone else with its diary: gone for the one, new for
// the other.
func TestChangeFeedPlaceMoved(t *testing.T) {
	a := moveLinks(t)
	_, l2 := feedData(t, a)
	alice, bob := a.feed("pcx_alice_export", ""), a.feed("pcx_bob_export", "")
	tx, err := a.st.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`UPDATE locations SET user_id = ? WHERE id = ?`, `UPDATE days SET user_id = ? WHERE location_id = ?`} {
		if _, err := tx.Exec(q, a.ids["Bob"], l2); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	list := func(tok, cursor string) []string {
		var out []string
		for _, c := range a.feed(tok, "?since="+url.QueryEscape(cursor)).Changes {
			out = append(out, c.Kind+" "+c.ID+" "+c.Op)
		}
		sort.Strings(out)
		return out
	}
	l := itoa(l2)
	if got, want := list("pcx_alice_export", alice.Cursor), []string{"day " + l + ":2026-11-22 delete", "day " + l + ":2026-11-23 delete", "location " + l + " delete"}; !reflect.DeepEqual(got, want) {
		t.Errorf("alice:\n got %v\nwant %v", got, want)
	}
	if got, want := list("pcx_bob_export", bob.Cursor), []string{"day " + l + ":2026-11-22 upsert", "day " + l + ":2026-11-23 upsert", "location " + l + " upsert"}; !reflect.DeepEqual(got, want) {
		t.Errorf("bob:\n got %v\nwant %v", got, want)
	}
}
