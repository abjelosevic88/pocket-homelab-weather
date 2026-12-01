package server

import (
	"fmt"
	"net/http"
	"strconv"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// Only what changed (docs/changes.md in pocket-homelab-core): next to the
// full export, GET /api/v1/pocket/changes lists the places and diary days
// that changed since a reader's cursor, deletions included, each record
// exactly as export.json writes it. Pocket Insights reads it every night. It
// is part of the export: move:export reaches it, and it carries the person's
// places (locations[]) and diary (days[]), nothing else.
//
// A diary day has no id of its own: its id is "<location_id>:<date>".
var changeFeed = &core.ChangeFeed{Sources: []core.ChangeSource{
	{Kind: "location", Table: "locations", ID: "{row}.id", Owner: "{row}.user_id"},
	// Only an update of what the day's record carries is a change. The
	// check rewrites today and yesterday every 30 minutes; SaveDay leaves a
	// day whose weather is unchanged alone, so that is not one either.
	{Kind: "day", Table: "days", ID: "{row}.location_id || ':' || {row}.date", Owner: "{row}.user_id",
		Columns: []string{"user_id", "location_id", "date", "code", "t_min", "t_max", "precip", "snow", "wind", "gust", "uv", "sunshine_h", "aqi", "pollen", "note", "updated_at"}},
	// A place deleted (its diary goes with it, by the cascade) or moved
	// names its days: they are deletions for whoever no longer has them.
	{Kind: "day", Table: "locations", Columns: []string{"id", "user_id"},
		Rows: "SELECT {row}.user_id AS owner, d.location_id || ':' || d.date AS id FROM days d WHERE d.location_id = {row}.id"},
}}

// changeReader is the feed as the person the request acts for.
func (s *Server) changeReader() core.ChangeReader {
	return core.ChangeReader{
		Owner: func(r *http.Request) (string, error) {
			return strconv.FormatInt(actorID(r.Context()), 10), nil
		},
		Meta: func(r *http.Request) (map[string]any, error) {
			h := exportHead()
			return map[string]any{"app": h.App, "version": h.Version, "exported_at": h.Exported}, nil
		},
		Load: s.feedLoad,
		IDs:  s.feedIDs,
	}
}

// feedLoad returns the records among ids that the person's export holds,
// through the export's own code (exportLocations, exportDays).
func (s *Server) feedLoad(r *http.Request, kind string, ids []string) (map[string]any, error) {
	ctx, uid := r.Context(), actorID(r.Context())
	out := map[string]any{}
	switch kind {
	case "location":
		nums := []int64{}
		for _, id := range ids {
			if n, err := strconv.ParseInt(id, 10, 64); err == nil {
				nums = append(nums, n)
			}
		}
		if len(nums) == 0 {
			return out, nil
		}
		locs, err := s.exportLocations(ctx, uid, nums)
		if err != nil {
			return nil, err
		}
		for _, l := range locs {
			out[strconv.FormatInt(l.ID, 10)] = l
		}
	case "day":
		if len(ids) == 0 {
			return out, nil
		}
		days, err := s.exportDays(ctx, uid, ids)
		if err != nil {
			return nil, err
		}
		for _, d := range days {
			out[d.Key()] = d
		}
	}
	return out, nil
}

// feedIDs lists every record of a kind that the export holds, in its order.
func (s *Server) feedIDs(r *http.Request, kind string) ([]string, error) {
	ctx, uid := r.Context(), actorID(r.Context())
	switch kind {
	case "location":
		locs, err := s.exportLocations(ctx, uid, nil)
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(locs))
		for i, l := range locs {
			ids[i] = strconv.FormatInt(l.ID, 10)
		}
		return ids, nil
	case "day":
		days, err := s.exportDays(ctx, uid, nil)
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(days))
		for i, d := range days {
			ids[i] = d.Key()
		}
		return ids, nil
	}
	return nil, fmt.Errorf("no kind %q", kind)
}
