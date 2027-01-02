package where

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
)

// Routing and isochrones as the shared api.Service sees them. The router and the
// hull live in this package; these two methods are the argument checking and
// result shaping layer that the REST handlers and the MCP tools both call, so
// neither transport has to know about Mode or geo.Rect.

// parseMode accepts the three modes the transport network is tagged with.
func parseMode(s string, def Mode) (Mode, error) {
	if s == "" {
		return def, nil
	}
	switch m := Mode(s); m {
	case ModeWalk, ModeBike, ModeDrive:
		return m, nil
	}
	return "", fmt.Errorf("%q is not a mode; use walk, bike or drive", s)
}

// Route plans a path between two points. Given a BBox it extracts that area up
// front; without one it pulls the row groups the search needs, widening around
// whichever node came closest to the destination until a path exists.
func (s *Service) Route(ctx context.Context, req api.RouteRequest) (api.RouteResult, error) {
	_ = ctx
	mode, err := parseMode(req.Mode, ModeDrive)
	if err != nil {
		return api.RouteResult{}, err
	}
	workers := req.Workers
	if workers <= 0 {
		workers = 8
	}
	// The clock is optional: without a start time the route is timeless, exactly
	// as before.
	var start time.Time
	if req.Start != "" {
		t, perr := time.Parse(time.RFC3339, req.Start)
		if perr != nil {
			return api.RouteResult{}, fmt.Errorf("start %q is not an RFC 3339 time, e.g. 2026-07-04T17:30:00-07:00", req.Start)
		}
		start = t
	}
	var cost CostFunc
	if req.Weight != "" {
		src := req.Weight
		if b, rerr := os.ReadFile(req.Weight); rerr == nil {
			src = string(b)
		}
		prog, cerr := CompileJS(src)
		if cerr != nil {
			return api.RouteResult{}, cerr
		}
		if cost, cerr = prog.NewWeigher(); cerr != nil {
			return api.RouteResult{}, cerr
		}
	}
	parts := filepath.Join(s.IndexDir, "transport")

	var rt Route
	var loads, segments, nodes int
	var bytes int64
	var widened []string
	var elapsed time.Duration

	if len(req.BBox) == 4 {
		rect := geo.Rect{XMin: req.BBox[0], YMin: req.BBox[1], XMax: req.BBox[2], YMax: req.BBox[3]}
		net, xerr := s.ExtractNetwork(rect, parts, workers)
		if xerr != nil {
			return api.RouteResult{}, xerr
		}
		g, names := BuildGraph(net, mode)
		if len(g.Nodes) == 0 {
			return api.RouteResult{}, fmt.Errorf("no %s network in that area", mode)
		}
		fromNode, fromSnap := g.Nearest(req.From.Lon, req.From.Lat)
		toNode, toSnap := g.Nearest(req.To.Lon, req.To.Lat)
		rt, _ = g.FindRouteCostedAt(fromNode, toNode, mode, names, cost, start)
		rt.SnapFrom, rt.SnapTo = fromSnap, toSnap
		if rt.Meters == 0 {
			return api.RouteResult{}, fmt.Errorf("no route found (snapped %.0f m and %.0f m from the ends)", fromSnap, toSnap)
		}
		segments, nodes, bytes, elapsed = len(net.Segments), len(g.Nodes), net.Stats.Bytes, net.Stats.Elapsed
	} else {
		r := s.NewRouter(RouterOptions{Mode: mode, PartsDir: parts, Workers: workers, MaxLoads: req.MaxLoads, Cost: cost, Start: start})
		if rt, err = r.Route(req.From.Lon, req.From.Lat, req.To.Lon, req.To.Lat); err != nil {
			return api.RouteResult{}, err
		}
		loads, segments, nodes, bytes = r.Stats.Loads, r.Stats.Segments, r.Stats.Nodes, r.Stats.Bytes
		widened, elapsed = r.Stats.Widened, r.Stats.Elapsed
	}

	out := api.RouteResult{
		Mode: string(rt.Mode), Meters: rt.Meters, Seconds: rt.Seconds, Minutes: rt.Seconds / 60,
		CostedSeconds: rt.CostedSeconds, Nodes: nodes, SnapFromM: rt.SnapFrom, SnapToM: rt.SnapTo,
		Loads: loads, Segments: segments, Bytes: bytes, Widened: widened,
		Start: rt.Start, Arrive: rt.Arrive,
	}
	out.ElapsedMS = elapsed.Milliseconds()
	for _, leg := range rt.Legs {
		out.Legs = append(out.Legs, api.RouteLeg{
			Name: leg.Name, Meters: leg.Meters, Seconds: leg.Seconds,
			Start: leg.Start, Arrive: leg.Arrive,
		})
	}
	return out, nil
}

// Isochrone is everything reachable from a point within a time budget, drawn as
// the convex hull of the junctions reached.
func (s *Service) Isochrone(ctx context.Context, req api.IsochroneRequest) (api.IsochroneResult, error) {
	_ = ctx
	mode, err := parseMode(req.Mode, ModeWalk)
	if err != nil {
		return api.IsochroneResult{}, err
	}
	seconds := req.Seconds
	if seconds <= 0 {
		seconds = req.Minutes * 60
	}
	if seconds <= 0 {
		seconds = 600
	}
	workers := req.Workers
	if workers <= 0 {
		workers = 8
	}
	iso, err := s.ReachableArea(req.Point.Lon, req.Point.Lat, seconds, mode,
		filepath.Join(s.IndexDir, "transport"), workers)
	if err != nil {
		return api.IsochroneResult{}, err
	}
	return api.IsochroneResult{
		Mode: string(iso.Mode), Seconds: iso.Seconds, Minutes: iso.Seconds / 60,
		Nodes: iso.Nodes, AreaM2: iso.AreaM2, AreaKM2: iso.AreaM2 / 1e6, Hull: iso.Hull,
		GeoJSON: iso.GeoJSON, Loads: iso.State.Loads, Segments: iso.State.Segments,
		Bytes: iso.State.Bytes, ElapsedMS: iso.State.Elapsed.Milliseconds(),
	}, nil
}
