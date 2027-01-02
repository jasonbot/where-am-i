package where

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/transit"
)

// TransitRoute plans a journey on one authority's published schedule: the
// depart-after search runs on the feed, then the walking legs at the two ends
// are measured on the street network, so "8 minutes on foot" means the block
// rather than a straight line through it.
func (s *Service) TransitRoute(ctx context.Context, req api.TransitRouteRequest) (api.TransitRouteResult, error) {
	start := time.Now()
	if req.From.Lat == 0 && req.From.Lon == 0 {
		return api.TransitRouteResult{}, fmt.Errorf("from is required")
	}
	if req.To.Lat == 0 && req.To.Lon == 0 {
		return api.TransitRouteResult{}, fmt.Errorf("to is required")
	}
	// The walking pace is a rider's, not a fit adult's: 2 mph, so an itinerary
	// still works when the walk takes longer than planned.
	walkMPS := transit.DefaultWalkMPS
	if req.WalkKMH > 0 {
		walkMPS = req.WalkKMH / 3.6
	}
	var at time.Time
	if strings.TrimSpace(req.Start) != "" {
		t, err := time.Parse(time.RFC3339, req.Start)
		if err != nil {
			return api.TransitRouteResult{}, fmt.Errorf("start %q is not an RFC 3339 time, e.g. 2026-03-02T08:00:00-08:00", req.Start)
		}
		at = t
	}
	window := time.Duration(0)
	if req.WindowMinutes > 0 {
		if req.WindowMinutes > 1440 {
			req.WindowMinutes = 1440
		}
		window = time.Duration(req.WindowMinutes * float64(time.Minute))
	}

	feeds, srcs, err := s.routeFeeds(ctx, req.Agencies, req.Agency, req.From, req.To, req.Refresh)
	if err != nil {
		return api.TransitRouteResult{}, err
	}
	net, err := transit.NewNetwork(feeds)
	if err != nil {
		return api.TransitRouteResult{}, transitErr(err)
	}
	transfers := transfersAllowed(req.MaxTransfers)
	// The stops at each end are the ones within a walking isochrone of it, on
	// streets rather than as the crow flies; the crow-flies range is what the
	// search falls back to when the streets reach nothing, or when a service
	// with no road data behind it is asked.
	accessSecs := transit.DefaultAccessSecs
	if req.AccessMinutes > 0 {
		accessSecs = req.AccessMinutes * 60
	}
	walk := WalkIsochrone{Service: s, Speed: walkMPS, Workers: 4}
	if s.Fetch == nil || req.AccessMinutes < 0 {
		// No road data, or the caller asked for the crow-flies range alone.
		walk.Service = nil
	}
	j, err := net.Plan(transit.RouteQuery{
		From:            [2]float64{req.From.Lon, req.From.Lat},
		To:              [2]float64{req.To.Lon, req.To.Lat},
		Start:           at,
		MaxTransfers:    transfers,
		WalkSpeedMPS:    walkMPS,
		AccessM:         req.AccessM,
		Walk:            walk,
		AccessSecs:      accessSecs,
		TransferPenalty: transit.DefaultTransferPenalty,
		Window:          window,
	})
	if err != nil {
		return api.TransitRouteResult{}, transitErr(err)
	}

	root, _ := s.transitRoot()
	res := api.TransitRouteResult{
		From:       req.From,
		To:         req.To,
		Found:      j.Found,
		Rides:      j.Rides,
		Transfers:  j.Transfers,
		WalkMetres: j.WalkMetres,
		Note:       j.Note,
	}
	// A ride leg names its feed by SourceID; the name it carries as well is
	// only a convenience, and two feeds can share (or lack) one, so the id wins.
	label := make(map[string]string, 4*len(srcs))
	idOf := make(map[string]string, 4*len(srcs))
	for _, src := range srcs {
		v := s.agencyView(root, src)
		res.Agencies = append(res.Agencies, v)
		for _, k := range []string{v.ID, v.Name, v.Provider, v.Label} {
			if k == "" {
				continue
			}
			label[k] = v.Label
			idOf[k] = v.ID
		}
	}
	if len(res.Agencies) > 0 {
		res.Agency = res.Agencies[0]
	}
	for _, leg := range j.Legs {
		out := api.TransitRouteLeg{
			Kind:     leg.Kind,
			From:     api.Point{Lon: leg.From[0], Lat: leg.From[1]},
			To:       api.Point{Lon: leg.To[0], Lat: leg.To[1]},
			FromName: leg.FromName, ToName: leg.ToName,
			FromStopID: leg.FromStopID, ToStopID: leg.ToStopID,
			Start: leg.Start, Arrive: leg.Arrive,
			Seconds: leg.Seconds, Minutes: int((time.Duration(leg.Seconds) * time.Second).Minutes() + 0.5),
			Metres: leg.Metres, WaitSeconds: leg.WaitSeconds,
			RouteID: leg.RouteID, RouteShortName: leg.RouteShort,
			RouteLongName: leg.RouteLong, RouteLabel: leg.RouteLabel,
			RouteType: leg.RouteType,
			TripID:    leg.TripID, ServiceDate: leg.ServiceDate, Stops: leg.Stops,
		}
		if leg.Kind == transit.LegRide {
			key := leg.SourceID
			if key == "" {
				key = leg.Agency
			}
			out.AgencyID = idOf[key]
			out.AgencyLabel = label[key]
			if out.AgencyLabel == "" {
				out.AgencyLabel = leg.Agency
			}
			out.Headsign = leg.Headsign
			out.RouteTypeName = transit.RouteTypeName(leg.RouteType)
			if res.FromStop == "" {
				res.FromStop = leg.FromStopID
			}
			res.ToStop = leg.ToStopID
		} else {
			out.WalkSource = "crow-flies"
		}
		res.Legs = append(res.Legs, out)
	}

	// How the two ends were found is worth saying: a "crow-flies" here means the
	// street data was not there, or reached no stop, and the radius answered.
	switch {
	case j.AccessSource == "" || j.EgressSource == "":
	case j.AccessSource == j.EgressSource:
		res.AccessWalk = j.AccessSource
	default:
		res.AccessWalk = "mixed"
	}

	// No itinerary: there is nothing to time, and nothing to measure.
	if len(res.Legs) == 0 {
		res.WalkLegs = "none"
		res.ElapsedMS = time.Since(start).Milliseconds()
		return res, nil
	}

	// The walking legs at the two ends are the ones where a straight line is
	// most wrong, so measure them on the street when the road data is there.
	if req.WalkGraph == nil || *req.WalkGraph {
		res.WalkLegs = s.refineWalkLegs(ctx, res.Legs, walkMPS)
	} else {
		res.WalkLegs = "crow-flies"
	}

	res.Depart = res.Legs[0].Start
	res.Arrive = res.Legs[len(res.Legs)-1].Arrive
	res.Seconds = int(res.Arrive.Sub(res.Depart).Seconds())
	res.Minutes = int((time.Duration(res.Seconds) * time.Second).Minutes() + 0.5)
	res.ElapsedMS = time.Since(start).Milliseconds()
	return res, nil
}

// transfersAllowed reads the request's transfer count: absent means the
// default, an explicit 0 means a single vehicle, and anything below that is
// nonsense a request should not be able to ask for.
func transfersAllowed(v *int) int {
	if v == nil {
		return transit.DefaultMaxTransfers
	}
	if *v < 0 {
		return 0
	}
	return *v
}

// refineWalkLegs replaces the crow-flies walks at the origin and the destination
// with street-network ones and re-times them against the vehicle they feed.
// Transfers between stops keep the index's footpath length: those are short and
// already measured stop to stop. It reports how the legs were measured.
func (s *Service) refineWalkLegs(ctx context.Context, legs []api.TransitRouteLeg, walkMPS float64) string {
	_ = ctx
	if len(legs) < 1 {
		return "crow-flies"
	}
	measured := 0
	// The walk to the first stop: leave as late as the first vehicle allows.
	if len(legs) > 1 && legs[0].Kind == transit.LegWalk && legs[1].Kind == transit.LegRide {
		if m, secs, ok := s.walkLeg(legs[0]); ok {
			slack := legs[1].Start.Sub(legs[0].Start)
			if time.Duration(secs)*time.Second <= slack || legs[0].Seconds == 0 {
				legs[0].Metres, legs[0].Seconds = m, secs
				legs[0].Minutes = int((time.Duration(secs) * time.Second).Minutes() + 0.5)
				legs[0].Arrive = legs[1].Start
				legs[0].Start = legs[0].Arrive.Add(-time.Duration(secs) * time.Second)
				legs[0].WalkSource = "graph"
				measured++
			}
		}
	}
	// The walk from the last stop to the destination.
	last := len(legs) - 1
	if last > 0 && legs[last].Kind == transit.LegWalk {
		if m, secs, ok := s.walkLeg(legs[last]); ok {
			legs[last].Metres, legs[last].Seconds = m, secs
			legs[last].Minutes = int((time.Duration(secs) * time.Second).Minutes() + 0.5)
			legs[last].Start = legs[last-1].Arrive
			legs[last].Arrive = legs[last].Start.Add(time.Duration(secs) * time.Second)
			legs[last].WalkSource = "graph"
			measured++
		}
	}
	walks := 0
	for _, leg := range legs {
		if leg.Kind == transit.LegWalk && leg.From != leg.To {
			walks++
		}
	}
	switch {
	case measured == 0:
		return "crow-flies"
	case measured < walks:
		return "mixed"
	}
	return "graph"
}

// walkLeg routes one walking leg on the street network. A service with no
// Overture fetcher (the transit-only CLI verbs) has no street data to route on,
// and the caller keeps the straight-line measure.
func (s *Service) walkLeg(leg api.TransitRouteLeg) (float64, int, bool) {
	if s.Fetch == nil || leg.From == leg.To {
		return 0, 0, false
	}
	parts := s.IndexDir + "/transport"
	r := s.NewRouter(RouterOptions{Mode: ModeWalk, PartsDir: parts, Workers: 4, MaxLoads: 4})
	rt, err := r.Route(leg.From.Lon, leg.From.Lat, leg.To.Lon, leg.To.Lat)
	if err != nil || rt.Meters <= 0 || rt.Seconds <= 0 {
		return 0, 0, false
	}
	// A street path in either direction of wrong is a snapping or geometry
	// failure — a pier, a gated block, an off-ramp, a footway whose length is
	// short — and believing it would wreck the itinerary, so the straight line
	// is the better answer there. A walk on streets is never much shorter than
	// the crow's line through them, allowing for where each end snapped.
	direct := geo.DistanceM(leg.From.Lon, leg.From.Lat, leg.To.Lon, leg.To.Lat)
	// The shortest a street path can be is the crow's line less what the two
	// ends gave up when they snapped to a road; a little under that is noise,
	// much under it is a footway whose length is wrong.
	floor := 0.9 * (direct - rt.SnapFrom - rt.SnapTo)
	if rt.Meters > 2.5*direct+200 || (floor > 0 && rt.Meters < floor) {
		return 0, 0, false
	}
	return rt.Meters, int(rt.Seconds), true
}

// routeFeeds picks the feeds a journey is searched on. Named agencies are used
// as given, comma separated or one per request field; with none named, every
// catalog feed whose coverage contains both ends is a candidate, cached ones
// first, because a city is usually split across a bus feed, a rail feed and the
// municipal operator next door, and a journey may need any of them.
func (s *Service) routeFeeds(ctx context.Context, list []string, single string, from, to api.Point, refresh bool) ([]*transit.Feed, []transit.Source, error) {
	refs := append([]string{}, list...)
	for _, part := range strings.Split(single, ",") {
		if v := strings.TrimSpace(part); v != "" {
			refs = append(refs, v)
		}
	}
	var srcs []transit.Source
	if len(refs) > 0 {
		for _, ref := range refs {
			src, _, err := s.resolveAgency(ctx, ref)
			if err != nil {
				return nil, nil, err
			}
			srcs = append(srcs, src)
		}
	} else {
		cat, err := s.transitCatalog()
		if err != nil {
			return nil, nil, err
		}
		if err := cat.Ensure(ctx, false); err != nil {
			return nil, nil, err
		}
		box := geo.Rect{
			XMin: math.Min(from.Lon, to.Lon), XMax: math.Max(from.Lon, to.Lon),
			YMin: math.Min(from.Lat, to.Lat), YMax: math.Max(from.Lat, to.Lat),
		}
		hits, err := cat.Find(transit.Query{BBox: &box, Limit: 40})
		if err != nil {
			return nil, nil, err
		}
		root, _ := s.transitRoot()
		type cand struct {
			src    transit.Source
			cached bool
			area   float64
		}
		var cands []cand
		for _, src := range hits {
			// A feed that merely clips the corridor cannot carry both ends.
			if !src.BBox.Contains(from.Lon, from.Lat) || !src.BBox.Contains(to.Lon, to.Lat) {
				continue
			}
			area := (src.BBox.XMax - src.BBox.XMin) * (src.BBox.YMax - src.BBox.YMin)
			// A feed whose box is wider than a few degrees is not a local
			// operator: a mislabelled national or worldwide feed would
			// otherwise answer a city journey with nothing.
			if area > maxCoverageArea {
				continue
			}
			_, err := os.Stat(filepath.Join(transit.FeedDir(root, src.ID), "meta.json"))
			cands = append(cands, cand{src: src, cached: err == nil, area: area})
		}
		// A cached feed costs nothing to search; then the tighter box is the
		// more local operator: the bus and rail feeds of a city beat a state
		// operator that happens to cover it too.
		sort.SliceStable(cands, func(i, j int) bool {
			if cands[i].cached != cands[j].cached {
				return cands[i].cached
			}
			return cands[i].area < cands[j].area
		})
		// Three feeds is a city; more is a commute across the state, and each
		// one costs a download the first time.
		if len(cands) > 3 {
			cands = cands[:3]
		}
		for _, c := range cands {
			srcs = append(srcs, c.src)
		}
		if len(srcs) == 0 {
			return nil, nil, fmt.Errorf("%w: no transit feed covers both ends; name one with agencies", api.ErrNotFound)
		}
	}
	feeds := make([]*transit.Feed, 0, len(srcs))
	var kept []transit.Source
	for _, src := range srcs {
		f, err := s.openFeed(ctx, src, refresh, false)
		if err != nil {
			// One dead feed should not take the journey with it.
			if len(srcs) == 1 {
				return nil, nil, err
			}
			continue
		}
		feeds = append(feeds, f)
		kept = append(kept, src)
	}
	if len(feeds) == 0 {
		return nil, nil, fmt.Errorf("%w: no feed could be opened", api.ErrNotFound)
	}
	return feeds, kept, nil
}

// maxCoverageArea is the largest feed box auto-discovery will consider, in
// square degrees: about 400 km on a side, which is a regional operator and not a
// worldwide one.
const maxCoverageArea = 4.0
