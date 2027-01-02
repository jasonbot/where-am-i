package where

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/transit"
)

// The transit verbs read GTFS feeds published by transit authorities. The
// catalog of feeds is the Mobility Database repository's source archive,
// unpacked in the cache; one authority's feed is downloaded and indexed on
// first use.

// transitRoot is where the catalog and the feeds live.
func (s *Service) transitRoot() (string, error) {
	if s.TransitDir == "" {
		return "", fmt.Errorf("no transit cache directory is configured")
	}
	return s.TransitDir, nil
}

// transitCatalog is the (possibly not yet fetched) catalog of feeds.
func (s *Service) transitCatalog() (*transit.Catalog, error) {
	root, err := s.transitRoot()
	if err != nil {
		return nil, err
	}
	c := transit.NewCatalog(filepath.Join(root, "mobility-database-catalogs"))
	// A mirror of the archive, for a network that cannot reach codeload.
	if u := os.Getenv("WHEREAMI_CATALOG_TARBALL"); u != "" {
		c.URL = u
	}
	c.Debug = s.Debug
	return c, nil
}

// TransitAgencies lists the transit authorities covering a point, an area, or
// matching a name, with what has been cached for each.
func (s *Service) TransitAgencies(ctx context.Context, req api.TransitAgenciesRequest) (api.TransitAgenciesResult, error) {
	cat, err := s.transitCatalog()
	if err != nil {
		return api.TransitAgenciesResult{}, err
	}
	if err := cat.Ensure(ctx, req.Refresh); err != nil {
		return api.TransitAgenciesResult{}, err
	}
	q := transit.Query{
		Text:              req.Query,
		IncludeDeprecated: req.IncludeDeprecated,
		Limit:             req.Limit,
	}
	if req.Point != nil {
		q.Point = &[2]float64{req.Point.Lon, req.Point.Lat}
	}
	if len(req.BBox) == 4 {
		q.BBox = &geo.Rect{XMin: req.BBox[0], YMin: req.BBox[1], XMax: req.BBox[2], YMax: req.BBox[3]}
	}
	if q.Point == nil && q.BBox == nil && q.Text == "" {
		// Listing everything is rarely what someone wants and the catalog has
		// thousands of feeds, so say how to narrow it.
		if q.Limit <= 0 {
			q.Limit = 25
		}
	}
	srcs, err := cat.Find(q)
	if err != nil {
		return api.TransitAgenciesResult{}, err
	}
	all, err := cat.Sources()
	if err != nil {
		return api.TransitAgenciesResult{}, err
	}
	// A portal feed whose catalog entry has gone still answers by its own
	// bounding box and name, because that much is kept here. Nothing is
	// downloaded: the box is enough to place the agency.
	srcs = withSyntheticSources(srcs, all, q)
	root, err := s.transitRoot()
	if err != nil {
		return api.TransitAgenciesResult{}, err
	}
	res := api.TransitAgenciesResult{
		CatalogDir:     cat.Dir,
		CatalogSources: len(all),
		Agencies:       []api.TransitAgency{},
	}
	for _, src := range srcs {
		res.Agencies = append(res.Agencies, s.agencyView(root, src))
	}
	switch {
	case len(res.Agencies) > 0:
	case req.Query != "":
		res.Note = fmt.Sprintf("no feed in the catalog matches %q; try a shorter name, or a point with lat/lon", req.Query)
	case req.Point != nil:
		res.Note = "no feed in the catalog covers that point; try a nearby point, or q with a name"
	default:
		res.Note = "no feed in the catalog covers that area; try a nearby point, or q with a name"
	}
	return res, nil
}

// withSyntheticSources appends the portal entries the catalog does not list, when
// they answer q. Their bounding box and name are kept in the source tree, so a
// search still finds the authority without fetching anything.
func withSyntheticSources(srcs, all []transit.Source, q transit.Query) []transit.Source {
	known := make(map[string]bool, len(all))
	for _, s := range all {
		known[strings.ToLower(s.ID)] = true
	}
	out := srcs
	for _, s := range transit.SyntheticSources() {
		if known[strings.ToLower(s.ID)] {
			continue
		}
		if syntheticMatches(s, q) {
			out = append(out, s)
		}
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out
}

// syntheticMatches applies the same narrowing as the catalog's search, on the
// one source it is given.
func syntheticMatches(s transit.Source, q transit.Query) bool {
	if q.Point != nil {
		lon, lat := (*q.Point)[0], (*q.Point)[1]
		if lon < s.BBox.XMin || lon > s.BBox.XMax || lat < s.BBox.YMin || lat > s.BBox.YMax {
			return false
		}
	}
	if q.BBox != nil {
		b := *q.BBox
		if b.XMax < s.BBox.XMin || b.XMin > s.BBox.XMax || b.YMax < s.BBox.YMin || b.YMin > s.BBox.YMax {
			return false
		}
	}
	if q.Text != "" {
		want := strings.ToLower(strings.Join(strings.Fields(q.Text), " "))
		hay := strings.ToLower(s.Provider + " " + s.Name + " " + s.Municipality)
		if !strings.Contains(hay, want) {
			return false
		}
	}
	return true
}

// agencyView adds the cache state of one source.
func (s *Service) agencyView(root string, src transit.Source) api.TransitAgency {
	dir := transit.FeedDir(root, src.ID)
	a := api.TransitAgency{
		ID: src.ID, MDBID: src.MDBID, Provider: src.Provider, Name: src.Name,
		Label: src.Label(), Country: src.Country, Subdivision: src.Subdivision,
		Municipality: src.Municipality,
		BBox:         []float64{src.BBox.XMin, src.BBox.YMin, src.BBox.XMax, src.BBox.YMax},
		FeedURL:      src.FeedURL(), License: src.License, Status: src.Status,
		Official: src.Official, NeedsKey: src.NeedsKey(), AuthParam: src.AuthParam,
		AuthInfo: src.AuthInfo, FeedDir: dir, PortalPage: src.PortalPage,
	}
	if a.PortalPage == "" {
		a.PortalPage = transit.PortalPageFor(src.ID)
	}
	// The portal needs no key, so a source fetched from there does not need one
	// either, whatever the catalog says about the publisher's own URL.
	if a.PortalPage != "" {
		a.NeedsKey, a.AuthParam, a.AuthInfo = false, "", ""
	}
	if len(src.RealtimeURLs) > 0 {
		a.RealtimeURLs = src.RealtimeURLs
	}
	if _, err := os.Stat(filepath.Join(dir, "feed.zip")); err == nil {
		a.Cached = true
	}
	if meta, err := transit.ReadMetaFile(filepath.Join(dir, "meta.json")); err == nil {
		a.Indexed = true
		a.Stops, a.Routes, a.Trips = meta.Counts.Stops, meta.Counts.Routes, meta.Counts.Trips
		if meta.FeedURL != "" {
			// The URL the zip actually came from, which is not always the one
			// the catalog names first.
			a.FeedURL = meta.FeedURL
		}
		a.FeedNote = meta.Note
		a.Timezone = meta.Timezone
		a.FeedBytes = meta.ZipBytes
		a.ServiceStart = ymdText(meta.ServiceStart)
		a.ServiceEnd = ymdText(meta.ServiceEnd)
		if !meta.Downloaded.IsZero() {
			a.DownloadedAt = meta.Downloaded.Format(time.RFC3339)
		}
		if !meta.BuiltAt.IsZero() {
			a.BuiltAt = meta.BuiltAt.Format(time.RFC3339)
		}
		// A feed whose calendar has run out has not failed, it has expired: say
		// so, because otherwise an empty schedule looks like a bug.
		if meta.ServiceEnd != 0 {
			today := time.Now().Format("20060102")
			a.Expired = meta.ServiceEnd < atoiDate(today)
		}
	}
	return a
}

// atoiDate reads a YYYYMMDD string as an integer.
func atoiDate(s string) int {
	v := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		v = v*10 + int(s[i]-'0')
	}
	return v
}

// ymdText renders a GTFS YYYYMMDD date as ISO.
func ymdText(v int) string {
	if v == 0 {
		return ""
	}
	y, m, d := v/10000, (v/100)%100, v%100
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

// resolveAgency turns an id or a name into one catalog source.
func (s *Service) resolveAgency(ctx context.Context, ref string) (transit.Source, *transit.Catalog, error) {
	cat, err := s.transitCatalog()
	if err != nil {
		return transit.Source{}, nil, err
	}
	if strings.TrimSpace(ref) == "" {
		return transit.Source{}, nil, fmt.Errorf("agency is required: an id from TransitAgencies, e.g. mdb-29, or a name such as LA Metro")
	}
	if err := cat.Ensure(ctx, false); err != nil {
		return transit.Source{}, nil, err
	}
	if src, err := cat.Get(ref); err == nil {
		return src, cat, nil
	}
	// A feed the catalog no longer lists, but that is published on its own
	// portal, is still resolvable by id.
	if src, ok := transit.SyntheticSource(ref); ok {
		return src, cat, nil
	}
	hits, err := cat.Find(transit.Query{Text: ref, Limit: 5})
	if err != nil {
		return transit.Source{}, nil, err
	}
	if len(hits) == 0 {
		return transit.Source{}, nil, fmt.Errorf("%w: no transit agency matches %q", api.ErrNotFound, ref)
	}
	return hits[0], cat, nil
}

// openFeed fetches and indexes one agency's feed if that has not happened yet,
// and returns it open for queries. The feed is kept open between calls.
func (s *Service) openFeed(ctx context.Context, src transit.Source, refresh, rebuild bool) (*transit.Feed, error) {
	root, err := s.transitRoot()
	if err != nil {
		return nil, err
	}
	dir := transit.FeedDir(root, src.ID)
	// Index a month-old zip again: a GTFS feed's calendar usually runs a few
	// months, so a stale copy quietly stops answering.
	if _, _, err := transit.EnsureFeed(ctx, src, dir, refresh, rebuild, 30*24*time.Hour); err != nil {
		return nil, transitErr(err)
	}
	return s.feed(dir)
}

// feed opens a built index, reusing the one already open until the index on disk
// changes underneath it.
func (s *Service) feed(dir string) (*transit.Feed, error) {
	st, err := os.Stat(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, fmt.Errorf("%w: no index for %s yet: fetch the feed first", api.ErrNotFound, dir)
	}
	s.trMu.Lock()
	defer s.trMu.Unlock()
	if s.trFeeds == nil {
		s.trFeeds = make(map[string]*transit.Feed)
	}
	if f, ok := s.trFeeds[dir]; ok {
		if f.Stamp.Equal(st.ModTime()) {
			return f, nil
		}
		f.Close()
		delete(s.trFeeds, dir)
	}
	f, err := transit.Open(dir)
	if err != nil {
		return nil, err
	}
	s.trFeeds[dir] = f
	return f, nil
}

// TransitFeed downloads one authority's GTFS feed and builds its stop and
// schedule index.
func (s *Service) TransitFeed(ctx context.Context, req api.TransitFeedRequest) (api.TransitFeedResult, error) {
	start := time.Now()
	src, _, err := s.resolveAgency(ctx, req.Agency)
	if err != nil {
		return api.TransitFeedResult{}, err
	}
	root, err := s.transitRoot()
	if err != nil {
		return api.TransitFeedResult{}, err
	}
	dir := transit.FeedDir(root, src.ID)
	_, downloaded, err := transit.EnsureFeed(ctx, src, dir, req.Refresh, req.Rebuild, 0)
	if err != nil {
		return api.TransitFeedResult{}, transitErr(err)
	}
	res := api.TransitFeedResult{
		Agency:     s.agencyView(root, src),
		Downloaded: downloaded,
		Built:      true,
		ElapsedMS:  time.Since(start).Milliseconds(),
	}
	if !res.Agency.Cached {
		res.Note = "no feed zip on disk; the catalog has no downloadable URL for this source"
	}
	return res, nil
}

// TransitStops searches one authority's stops, with the lines serving each.
func (s *Service) TransitStops(ctx context.Context, req api.TransitStopsRequest) (api.TransitStopsResult, error) {
	src, _, err := s.resolveAgency(ctx, req.Agency)
	if err != nil {
		return api.TransitStopsResult{}, err
	}
	f, err := s.openFeed(ctx, src, false, false)
	if err != nil {
		return api.TransitStopsResult{}, transitErr(err)
	}
	withLines := req.WithLines == nil || *req.WithLines
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	q := transit.StopQuery{Text: req.Query, Limit: limit}
	if req.Point != nil {
		q.Point = &[2]float64{req.Point.Lon, req.Point.Lat}
		q.RadiusM = req.RadiusM
		if q.RadiusM <= 0 {
			q.RadiusM = 500
		}
	}
	if len(req.BBox) == 4 {
		q.BBox = &geo.Rect{XMin: req.BBox[0], YMin: req.BBox[1], XMax: req.BBox[2], YMax: req.BBox[3]}
	}
	if q.Text == "" && q.Point == nil && q.BBox == nil {
		q.Limit = min(limit, 20)
	}
	hits := f.FindStops(q)
	root, err := s.transitRoot()
	if err != nil {
		return api.TransitStopsResult{}, err
	}
	res := api.TransitStopsResult{Agency: s.agencyView(root, src), Count: len(hits), Stops: []api.TransitStop{}}
	for _, h := range hits {
		st := api.TransitStop{
			ID: h.ID, Code: h.Code, Name: h.Name,
			Point:        api.Point{Lon: h.Lon, Lat: h.Lat},
			LocationType: h.Type, ParentID: h.Parent, Platform: h.Platform,
			Wheelchair: h.Wheelchair, DistanceM: h.DistanceM,
		}
		if withLines {
			idx, _ := f.StopIndex(h.ID)
			lines, err := f.Lines(idx)
			if err != nil {
				return api.TransitStopsResult{}, err
			}
			for _, l := range lines {
				st.Lines = append(st.Lines, api.TransitLine{
					RouteID: l.RouteID, ShortName: l.ShortName, LongName: l.LongName,
					Label: l.Label, Type: l.Type, TypeName: l.TypeName, Color: l.Color,
					Headsigns: l.Headsigns, Pickup: l.Pickup, Dropoff: l.Dropoff,
					TripsHere: l.TripsHere,
				})
			}
		}
		res.Stops = append(res.Stops, st)
	}
	if len(res.Stops) == 0 {
		res.Note = "no stop in this feed matches; the stop ids and names are the feed's own"
	}
	return res, nil
}

// TransitDepartures lists the scheduled calls at one stop from a moment on,
// marking each as boardable, alightable or both.
func (s *Service) TransitDepartures(ctx context.Context, req api.TransitDeparturesRequest) (api.TransitDeparturesResult, error) {
	src, _, err := s.resolveAgency(ctx, req.Agency)
	if err != nil {
		return api.TransitDeparturesResult{}, err
	}
	if strings.TrimSpace(req.StopID) == "" {
		return api.TransitDeparturesResult{}, fmt.Errorf("stop_id is required; find one with TransitStops")
	}
	f, err := s.openFeed(ctx, src, false, false)
	if err != nil {
		return api.TransitDeparturesResult{}, transitErr(err)
	}
	at := time.Time{}
	if strings.TrimSpace(req.At) != "" {
		t, err := parseWhen(req.At, f.Location())
		if err != nil {
			return api.TransitDeparturesResult{}, err
		}
		at = t
	}
	window := time.Duration(req.Minutes * float64(time.Minute))
	if window <= 0 {
		window = 90 * time.Minute
	}
	if window > 24*time.Hour {
		window = 24 * time.Hour
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	idx, _ := f.StopIndex(req.StopID)
	stop := f.Stops[idx]
	root, err := s.transitRoot()
	if err != nil {
		return api.TransitDeparturesResult{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "departures"
	}
	events, err := f.Departures(transit.DepartureQuery{
		StopID: req.StopID, At: at, Window: window, Limit: limit, Mode: mode,
		Route: req.Route,
	})
	if err != nil {
		return api.TransitDeparturesResult{}, transitErr(err)
	}
	from := at
	if from.IsZero() {
		from = time.Now().In(f.Location())
	}
	res := api.TransitDeparturesResult{
		Agency: s.agencyView(root, src),
		Stop: api.TransitStop{
			ID: stop.ID, Code: stop.Code, Name: stop.Name,
			Point:        api.Point{Lon: stop.Lon, Lat: stop.Lat},
			LocationType: stop.Type, ParentID: stop.Parent, Platform: stop.Platform,
		},
		At: from.In(f.Location()), Until: from.In(f.Location()).Add(window),
		Mode: mode, Count: len(events), Events: []api.TransitEvent{},
	}
	for _, e := range events {
		res.Events = append(res.Events, api.TransitEvent{
			StopID: e.StopID, StopName: e.StopName,
			RouteID: e.RouteID, RouteShortName: e.RouteShortName, RouteLongName: e.RouteLongName,
			RouteLabel: e.RouteLabel, RouteType: e.RouteType, RouteTypeName: e.RouteTypeName,
			Color: e.Color, Headsign: e.Headsign, DirectionID: e.DirectionID,
			TripID: e.TripID, ServiceID: e.ServiceID, ServiceDate: e.ServiceDate,
			Arrival: e.Arrival, Departure: e.Departure,
			ArrivalSeconds: e.ArrivalSeconds, DepartureSeconds: e.DepartureSeconds,
			MinutesAway: e.MinutesAway, Pickup: e.Pickup, Dropoff: e.Dropoff,
			StopSequence: e.StopSequence,
		})
	}
	if len(res.Events) == 0 {
		what := map[string]string{"departures": "departures", "arrivals": "arrivals"}[mode]
		if what == "" {
			what = "scheduled calls"
		}
		note := fmt.Sprintf("no %s at this stop between %s and %s; the feed schedules %s to %s",
			what, res.At.Format("2006-01-02 15:04"), res.Until.Format("2006-01-02 15:04"),
			orQ(f.Meta.ServiceStart), orQ(f.Meta.ServiceEnd))
		if today := atoiDate(time.Now().Format("20060102")); f.Meta.ServiceStart > today {
			note += fmt.Sprintf("; this feed starts %s", ymdText(f.Meta.ServiceStart))
		} else if f.Meta.ServiceEnd < today {
			note += "; this feed has expired: fetch it again with TransitFeed to refresh"
		}
		res.Note = note
	}
	return res, nil
}

func orQ(v int) string {
	if t := ymdText(v); t != "" {
		return t
	}
	return "unknown"
}

// parseWhen accepts RFC 3339, or a bare local time the feed's zone explains,
// such as "2026-03-02 07:50" or "07:50" (today).
func parseWhen(s string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	for _, layout := range []string{"15:04:05", "15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			now := time.Now().In(loc)
			return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot read %q as a time: use RFC 3339, e.g. 2026-03-02T07:50:00-08:00", s)
}

// transitErr turns the transit package's missing-source and missing-stop errors
// into the not-found the transports answer 404 with.
func transitErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, transit.ErrNotFound) && !errors.Is(err, api.ErrNotFound) {
		return notFound{msg: err.Error()}
	}
	return err
}
