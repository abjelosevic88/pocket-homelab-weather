package server

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-weather/internal/store"
)

// Pocket Core app links (docs/links.md in pocket-homelab-core), Weather as
// the target: another Pocket app the person allowed in Core may act here for
// them with a pcx_ token, only within these scopes. Every route not listed
// in linkRoutes stays closed to it (403).

var linkOffers = []core.Offer{
	{Scope: "weather:read", Name: "See your weather", Description: "Read the weather for your places and any spot: now, 48 hours, 10 days, air quality and pollen, your warnings, and the weather diary of any date — for your journal, your trips, dashboards and Pocket AI. Not your calendar, plants, car or pets."},
	{Scope: "weather:write", Name: "Add places to follow", Description: "Add a place whose weather you follow (a trip's city) and change or remove the places that app added itself."},
}

// portable is what Pocket Move may copy out and bring in for a person
// (docs/move.md in pocket-homelab-core); Register adds move:export/import.
var portable = &core.Portable{
	Exports: []core.PortableExport{
		{Path: "/api/v1/export.json", File: "weather.json", Kind: core.KindPocket, Title: "Your places, the weather diary with your notes, your warnings and what you did with the advice"},
		{Path: "/api/v1/export.csv", File: "weather-diary.csv", Kind: core.KindCSV, Title: "The weather diary, one row per place and day"},
	},
	Imports: []core.PortableImport{
		{Path: "/api/v1/import", Kind: core.KindPocket, ContentType: "application/json", Title: "Adds the places and their diary from another box; places and days you already have are left alone"},
	},
}

// capabilities is what Pocket Search, Pocket Day and Pocket Hub may ask
// (docs/capabilities.md in pocket-homelab-core); Register adds the
// pocket:search, pocket:day, pocket:widget and pocket:capture offers. The
// routes are in capabilities.go.
var capabilities = core.Capabilities{
	Search: &core.Searchable{What: "Your places with the weather now, your warnings and your weather diary notes", Kinds: []string{"place", "warning", "diary"},
		Bangs: []string{"weather", "forecast"}},
	Day: &core.DayFeed{Label: "Weather", One: "note", Many: "notes",
		What: "The weather that day at your main place, the warnings for that day and your note in the weather diary"},
	Widget: &core.Widget{Title: "Weather", What: "Now and today at your main place, the warnings that are on, and your other places or the coming hours"},
	Capture: &core.QuickCapture{Kinds: []core.CaptureKind{{Kind: "diary", Label: "Weather diary",
		What: "A line under the note of today (or the day you pick) in the weather diary of your main place", Fields: []string{"date"}}}},
}

type linkRoute struct {
	methods string
	path    *regexp.Regexp
	scope   string // "" = any linked app
}

// The plans (/plans, /advice) are left out on purpose: they carry what
// other apps told Weather (event titles, plant and pet names).
var linkRoutes = []linkRoute{
	{"GET", regexp.MustCompile(`^/api/v1/auth/me$`), ""},
	{"GET", regexp.MustCompile(`^/api/v1/(overview|summary|forecast|air|warnings|diary|search|reverse|locations|day/\d{4}-\d{2}-\d{2})$`), "weather:read"},
	{"GET", regexp.MustCompile(`^/api/v1/locations/\d+$`), "weather:read"},
	{"POST", regexp.MustCompile(`^/api/v1/locations$`), "weather:write"},
	{"PUT DELETE", regexp.MustCompile(`^/api/v1/locations/\d+$`), "weather:write"},
}

var errLinkScope = errors.New("outside the link's scope")

// linkAllows reports whether a link token with these scopes may make this request.
func linkAllows(scopes []string, r *http.Request) bool {
	if portable.LinkAllows(scopes, r) || changeFeed.LinkAllows(scopes, r) || capabilities.LinkAllows(scopes, r) {
		return true
	}
	for _, lr := range linkRoutes {
		if !strings.Contains(" "+lr.methods+" ", " "+r.Method+" ") || !lr.path.MatchString(r.URL.Path) {
			continue
		}
		if lr.scope == "" {
			return true
		}
		for _, sc := range scopes {
			if sc == lr.scope {
				return true
			}
		}
	}
	return false
}

// linkUser validates a pcx_ token, checks the route against its scopes and
// maps it to the person it acts for. The second value is the acting app's slug.
func (s *Server) linkUser(ctx context.Context, tok string, r *http.Request) (*store.User, string, error) {
	in, err := s.core.Introspect(ctx, tok)
	if err != nil {
		return nil, "", err
	}
	if !in.Active || !in.Delegated() || in.Audience != "weather" || in.User == nil || in.User.Email == "" || in.App == nil || in.App.Slug == "" {
		return nil, "", http.ErrNoCookie
	}
	if !linkAllows(strings.Fields(in.Scope), r) {
		return nil, "", errLinkScope
	}
	u, err := s.coreIdentityUser(ctx, in)
	return u, in.App.Slug, err
}

const linkAppKey ctxKey = 2

// linkApp is the acting app's slug when the request came in on a link token.
func linkApp(ctx context.Context) string {
	a, _ := ctx.Value(linkAppKey).(string)
	return a
}
