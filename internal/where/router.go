package where

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
)

// The on-demand router. A bbox up front is a guess: too small and there is no
// path, too big and it reads a city's worth of road it never touches. So the
// router loads the row groups around the two ends, tries A*, and on failure
// widens around the node that got closest to the destination — which is exactly
// the corridor that was missing. Row groups are spatially clustered and each
// covers a good few kilometres of city, so in practice this is two to four
// loads per route, cached on disk as parts for the next one.

// RouterOptions configures a router.
type RouterOptions struct {
	Mode     Mode
	PartsDir string
	Workers  int
	// MaxLoads bounds the widening loop; each load pulls the row groups around
	// one point.
	MaxLoads int
	// Radius of the box loaded around a point, in metres. The box is the
	// geodesic circle's extent (geo.Around), so it is right at any latitude;
	// a square in degrees is not.
	LoadRadiusM float64
	// WalkSpeed is the walking pace in metres per second, for ModeWalk. Zero
	// means the mode's own 1.4, which is 5 km/h; a rider's pace is slower, and
	// an isochrone drawn at a fast pace reaches stops the rider cannot.
	WalkSpeed float64
	// Cost, when set, prices each edge: a multiplier on its travel time, and
	// optionally a travel time of its own.
	Cost CostFunc
	// Start is the time the journey sets out. When set, the clock advances along
	// the route by each edge's travel time, every cost function call sees the
	// time it would reach that edge, and the result carries per-leg times.
	Start time.Time
}

// RouterStats reports what a route cost.
type RouterStats struct {
	Loads    int           `json:"loads"`
	Segments int           `json:"segments"`
	Nodes    int           `json:"nodes"`
	Bytes    int64         `json:"bytes"`
	Elapsed  time.Duration `json:"elapsed"`
	Widened  []string      `json:"widened,omitempty"`
}

func (r RouterStats) String() string {
	return fmt.Sprintf("%d loads, %d segments, %d nodes, %.1f MB, %s",
		r.Loads, r.Segments, r.Nodes, float64(r.Bytes)/1e6, r.Elapsed.Round(time.Millisecond))
}

// Router grows a graph from the network on disk.
type Router struct {
	svc   *Service
	opt   RouterOptions
	g     *Graph
	names SegNames
	segID map[string]bool
	// loaded holds the bounding boxes of the row groups already read, so a
	// point inside one costs nothing.
	loaded []geo.Rect
	Stats  RouterStats
	startB int64
}

// NewRouter starts a router with an empty graph.
func (s *Service) NewRouter(opt RouterOptions) *Router {
	if opt.Mode == "" {
		opt.Mode = ModeDrive
	}
	if opt.Workers <= 0 {
		opt.Workers = 6
	}
	if opt.MaxLoads <= 0 {
		opt.MaxLoads = 12
	}
	if opt.LoadRadiusM <= 0 {
		opt.LoadRadiusM = 2000 // larger than the longest city segment
	}
	if opt.PartsDir == "" {
		opt.PartsDir = filepath.Join(s.IndexDir, "transport")
	}
	// The part cache is two directories, one per theme type.
	for _, d := range []string{"segment", "connector"} {
		_ = os.MkdirAll(filepath.Join(opt.PartsDir, d), 0o755)
	}
	return &Router{
		svc:    s,
		opt:    opt,
		g:      &Graph{nodeIdx: map[string]int{}},
		segID:  map[string]bool{},
		startB: s.Fetch.Stats().Bytes,
	}
}

// Load pulls every row group that intersects rect into the graph, keeping each
// row group whole. That matters twice: a row group is spatially tight, so its
// own bbox is the right filter, and a part cached from it is then reusable by
// any later query that touches the same ground.
func (r *Router) Load(rect geo.Rect) (bool, error) {
	if r.covered(rect) {
		return false, nil
	}
	type part struct {
		path string
		box  geo.Rect
	}
	var segParts, conParts []part

	collect := func(theme, typ, dir string, into *[]part, areas ...geo.Rect) error {
		area := rect
		if len(areas) > 0 {
			area = areas[0]
		}
		items, err := r.svc.Cat.Items(theme, typ)
		if err != nil {
			return err
		}
		for _, it := range items {
			if !it.BBox.Intersects(area) {
				continue
			}
			at, size, err := r.svc.Fetch.Reader(it.URL)
			if err != nil {
				return err
			}
			d, err := overture.OpenDataset(at, size, it)
			if err != nil {
				return err
			}
			for _, rg := range d.Select(area, 0) {
				*into = append(*into, part{
					path: filepath.Join(dir, fmt.Sprintf("%s-%04d.jsonl", clip(it.ID, 12), rg)),
					box:  d.RGs[rg].Rect,
				})
			}
		}
		return nil
	}
	if err := collect("transportation", "segment", filepath.Join(r.opt.PartsDir, "segment"), &segParts); err != nil {
		return false, err
	}
	// Endpoints of a segment can sit in the next connector row group over, so
	// connectors are pulled from a slightly wider box.
	if err := collect("transportation", "connector", filepath.Join(r.opt.PartsDir, "connector"), &conParts, expandM(rect, 1000)); err != nil {
		return false, err
	}
	if len(segParts) == 0 {
		return false, nil
	}

	// Scan the missing parts. Each is filtered by its own row group's bbox.
	loaded := false
	for _, sp := range segParts {
		if _, err := os.Stat(sp.path); err == nil {
			continue
		}
		box := sp.box
		if err := r.scanPart("transportation", "segment", sp.path, box, func(d *overture.Dataset, rg int) ([]Segment, error) {
			return readSegments(d, rg, box)
		}); err != nil {
			return false, err
		}
		loaded = true
	}
	for _, cp := range conParts {
		if _, err := os.Stat(cp.path); err == nil {
			continue
		}
		box := cp.box
		if err := r.scanPartConnectors(cp.path, box); err != nil {
			return false, err
		}
	}

	// Merge the parts this rectangle touches into the graph.
	net := Network{Connectors: map[string][2]float64{}}
	for _, sp := range segParts {
		rows, err := readJSONL[Segment](sp.path)
		if err != nil {
			continue
		}
		net.Segments = append(net.Segments, rows...)
	}
	for _, cp := range conParts {
		rows, err := readJSONL[connRow](cp.path)
		if err != nil {
			continue
		}
		for _, c := range rows {
			if _, seen := net.Connectors[c.ID]; !seen {
				net.Connectors[c.ID] = c.XY
			}
		}
	}
	r.add(net)
	for _, sp := range segParts {
		r.loaded = append(r.loaded, sp.box)
	}
	for _, cp := range conParts {
		r.loaded = append(r.loaded, cp.box)
	}
	r.Stats.Loads++
	return loaded || true, nil
}

// connRow is one connector row in a part file.
type connRow struct {
	ID string     `json:"id"`
	XY [2]float64 `json:"xy"`
}

// scanPart finds the row groups of a theme that intersect box and caches each.
func (r *Router) scanPart(theme, typ, path string, box geo.Rect, read func(*overture.Dataset, int) ([]Segment, error)) error {
	return r.withRowGroup(theme, typ, path, box, func(d *overture.Dataset, rg int) error {
		rows, err := read(d, rg)
		if err != nil {
			return err
		}
		return writeJSONL(path, rows)
	})
}

func (r *Router) scanPartConnectors(path string, box geo.Rect) error {
	return r.withRowGroup("transportation", "connector", path, box, func(d *overture.Dataset, rg int) error {
		rows, err := readConnectors(d, rg, box)
		if err != nil {
			return err
		}
		return writeJSONL(path, rows)
	})
}

// withRowGroup finds the row group whose cached part is at path and calls fn.
func (r *Router) withRowGroup(theme, typ, path string, box geo.Rect, fn func(*overture.Dataset, int) error) error {
	items, err := r.svc.Cat.Items(theme, typ)
	if err != nil {
		return err
	}
	base := filepath.Base(path)
	for _, it := range items {
		if !it.BBox.Intersects(box) {
			continue
		}
		at, size, err := r.svc.Fetch.Reader(it.URL)
		if err != nil {
			return err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return err
		}
		for rg := range d.RGs {
			if filepath.Join(filepath.Dir(path), fmt.Sprintf("%s-%04d.jsonl", clip(it.ID, 12), rg)) == path {
				if err := fn(d, rg); err != nil {
					return err
				}
				return nil
			}
		}
	}
	return fmt.Errorf("where: no row group for %s", base)
}

// segmentTouches reports whether any vertex of a segment is inside rect.
func segmentTouches(seg Segment, rect geo.Rect) bool {
	for _, p := range seg.Line {
		if rect.Contains(p[0], p[1]) {
			return true
		}
	}
	return false
}

// add merges a network into the graph.
func (r *Router) add(net Network) {
	for _, seg := range net.Segments {
		if r.segID[seg.ID] {
			continue
		}
		ok, speed := modeAllows(r.opt.Mode, seg.Class)
		if !ok || len(seg.Connects) < 2 {
			continue
		}
		// A walking class keeps its own relative pace — steps stay slower — but
		// moves at the rider's speed rather than the mode's brisk 1.4 m/s.
		if r.opt.Mode == ModeWalk && r.opt.WalkSpeed > 0 {
			speed *= r.opt.WalkSpeed / walkModeMPS
		}
		// A segment's endpoint connectors can live in a connector row group that
		// was not loaded, even when the segment itself was. Dropping such
		// segments shatters the graph into components, so fall back to the
		// segment's own end vertices: the connector id is the node key, and the
		// geometry gives the position.
		a, okA := net.Connectors[seg.Connects[0]]
		if !okA {
			a = seg.Line[0]
		}
		b, okB := net.Connectors[seg.Connects[len(seg.Connects)-1]]
		if !okB {
			b = seg.Line[len(seg.Line)-1]
		}
		metres := polylineMeters(seg.Line)
		if metres == 0 {
			continue
		}
		secs := metres / speed
		si := len(r.names)
		r.names = append(r.names, seg.Name)
		r.g.segClass = append(r.g.segClass, seg.Class)
		ia := r.g.node(seg.Connects[0], a)
		ib := r.g.node(seg.Connects[len(seg.Connects)-1], b)
		leave, arrive := edgeBearings(seg.Line, true)
		r.g.adj[ia] = append(r.g.adj[ia], halfEdge{to: ib, metres: metres, secs: secs, seg: si, leaveBearing: leave, arriveBearing: arrive})
		if !seg.Oneway {
			rleave, rarrive := edgeBearings(seg.Line, false)
			r.g.adj[ib] = append(r.g.adj[ib], halfEdge{to: ia, metres: metres, secs: secs, seg: si, leaveBearing: rleave, arriveBearing: rarrive})
		}
		r.segID[seg.ID] = true
	}
	r.Stats.Segments = len(r.segID)
	r.Stats.Nodes = len(r.g.Nodes)
	r.g.comp = nil // the graph grew: components must be recomputed
}

// node returns the index for a connector, adding it if new.
func (g *Graph) node(id string, xy [2]float64) int {
	if i, ok := g.nodeIdx[id]; ok {
		return i
	}
	i := len(g.Nodes)
	g.Nodes = append(g.Nodes, id)
	g.XY = append(g.XY, xy)
	g.adj = append(g.adj, nil)
	g.nodeIdx[id] = i
	return i
}

// covered reports whether rect is inside a box already loaded.
func (r *Router) covered(rect geo.Rect) bool {
	for _, l := range r.loaded {
		if l.XMin <= rect.XMin && l.XMax >= rect.XMax && l.YMin <= rect.YMin && l.YMax >= rect.YMax {
			return true
		}
	}
	return false
}

// Route finds a route, loading network as needed.
func (r *Router) Route(fromLon, fromLat, toLon, toLat float64) (Route, error) {
	t0 := time.Now()
	fromRect := geo.Around(fromLon, fromLat, r.opt.LoadRadiusM)
	toRect := geo.Around(toLon, toLat, r.opt.LoadRadiusM)
	if _, err := r.Load(fromRect); err != nil {
		return Route{}, err
	}
	if _, err := r.Load(toRect); err != nil {
		return Route{}, err
	}

	for attempt := 0; attempt <= r.opt.MaxLoads; attempt++ {
		// Try the few nearest nodes at each end: the closest can be an isolated
		// stub, and the real road is a few metres further away.
		minSize := 20
		fromNodes, fromDists := r.g.NearestUsable(fromLon, fromLat, 3, minSize)
		toNodes, toDists := r.g.NearestUsable(toLon, toLat, 3, minSize)
		if len(fromNodes) == 0 || len(toNodes) == 0 {
			return Route{}, fmt.Errorf("where: no %s network loaded near the ends", r.opt.Mode)
		}
		var best Route
		var frontier []int
		for i, a := range fromNodes {
			for j, b := range toNodes {
				rt, fr := r.g.FindRouteCostedAt(a, b, r.opt.Mode, r.names, r.opt.Cost, r.opt.Start)
				if rt.Meters > 0 {
					rt.SnapFrom, rt.SnapTo = fromDists[i], toDists[j]
					if best.Meters == 0 || rt.Meters+fromDists[i]+toDists[j] < best.Meters+best.SnapFrom+best.SnapTo {
						best = rt
					}
					continue
				}
				if len(fr) > 0 {
					frontier = append(frontier, fr...)
				}
			}
		}
		if best.Meters > 0 {
			r.Stats.Bytes = r.svc.Fetch.Stats().Bytes - r.startB
			r.Stats.Elapsed = time.Since(t0)
			return best, nil
		}
		if len(frontier) == 0 {
			break
		}
		// Widen around the settled nodes that came closest to the destination:
		// several, because one frontier can be stuck behind a river.
		loaded := false
		for i, node := range frontier {
			if i == 5 {
				break
			}
			x, y := r.g.XY[node][0], r.g.XY[node][1]
			box := geo.Around(x, y, r.opt.LoadRadiusM)
			got, err := r.Load(box)
			if err != nil {
				return Route{}, err
			}
			if got {
				loaded = true
				r.Stats.Widened = append(r.Stats.Widened, fmt.Sprintf("%.4f,%.4f", y, x))
			}
		}
		if !loaded {
			// Already covered: widen further out and keep trying.
			r.opt.LoadRadiusM *= 2
			if r.opt.LoadRadiusM > 44000 {
				break
			}
		}
	}
	r.Stats.Bytes = r.svc.Fetch.Stats().Bytes - r.startB
	r.Stats.Elapsed = time.Since(t0)
	return Route{}, fmt.Errorf("where: no %s route found after %d loads", r.opt.Mode, r.Stats.Loads)
}

// expandM grows a rect by metres on every side, each side by its own scale: a
// degree of longitude is cos(lat) shorter than a degree of latitude, so a margin
// in metres buys more degrees of longitude.
func expandM(r geo.Rect, metres float64) geo.Rect {
	dLat := metres / 110574.0 // the shortest degree of latitude on WGS84
	cos := math.Cos(r.YMax * math.Pi / 180)
	if c := math.Cos(r.YMin * math.Pi / 180); c < cos {
		cos = c
	}
	if cos < 1e-6 {
		cos = 1e-6
	}
	dLon := dLat / cos
	return geo.Rect{XMin: r.XMin - dLon, YMin: r.YMin - dLat, XMax: r.XMax + dLon, YMax: r.YMax + dLat}
}
