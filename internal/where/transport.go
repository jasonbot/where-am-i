package where

import (
	"bufio"
	"container/heap"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/parquet-go/parquet-go"
)

// The street network, pulled from the transportation theme. Unlike a place
// search this reads topology and class rather than names: connectors are the
// nodes and segments the edges, which is exactly how Overture models them.

// TransportColumns are the segment columns a router needs. Connectors and road
// flags are nested lists in the data — connectors carry a connector_id and an
// "at" position, flags are a list of lists — so they are projected separately.
var TransportColumns = []string{"id", "class", "subtype", "names.primary", "geometry"}

// TransportMulti are the nested columns the router also needs.
var TransportMulti = []string{
	"connectors.list.element.connector_id",
	"road_flags.list.element.values.list.element",
}

// ConnectorColumns are the connector columns (a point each).
var ConnectorColumns = []string{"id", "geometry"}

// Segment is one edge of the network.
type Segment struct {
	ID       string       `json:"id"`
	Class    string       `json:"class"`
	Subtype  string       `json:"subtype"`
	Name     string       `json:"name,omitempty"`
	Connects []string     `json:"connectors"`
	Oneway   bool         `json:"oneway,omitempty"`
	Line     [][2]float64 `json:"line"`
}

// Network is the extracted street graph input.
type Network struct {
	Segments   []Segment             `json:"segments"`
	Connectors map[string][2]float64 `json:"connectors"`
	Stats      NetStats              `json:"stats"`
}

// NetStats reports what an extraction read.
type NetStats struct {
	SegmentRowGroups   int           `json:"segment_row_groups"`
	ConnectorRowGroups int           `json:"connector_row_groups"`
	Bytes              int64         `json:"bytes"`
	Elapsed            time.Duration `json:"elapsed"`
}

func (s NetStats) String() string {
	return fmt.Sprintf("%d segment + %d connector row groups, %.1f MB, %s",
		s.SegmentRowGroups, s.ConnectorRowGroups, float64(s.Bytes)/1e6, s.Elapsed.Round(time.Millisecond))
}

// ExtractNetwork pulls the segments and connectors intersecting a rect, caching
// one part file per row group so a repeat run — including graph rebuilds while
// tuning the router — reads no network at all.
func (s *Service) ExtractNetwork(rect geo.Rect, partsDir string, workers int) (Network, error) {
	if workers <= 0 {
		workers = 6
	}
	if partsDir == "" {
		partsDir = filepath.Join(s.IndexDir, "transport")
	}
	for _, d := range []string{filepath.Join(partsDir, "segment"), filepath.Join(partsDir, "connector")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return Network{}, err
		}
	}
	var net Network
	net.Connectors = map[string][2]float64{}
	t0 := time.Now()
	bytesBefore := s.Fetch.Stats().Bytes

	segRG, err := s.sweep("transportation", "segment", rect, TransportColumns,
		filepath.Join(partsDir, "segment"), workers, func(d *overture.Dataset, rg int, part string) error {
			rows, err := readSegments(d, rg, rect)
			if err != nil {
				return err
			}
			return writeJSONL(part, rows)
		})
	if err != nil {
		return net, err
	}
	conRG, err := s.sweep("transportation", "connector", rect, ConnectorColumns,
		filepath.Join(partsDir, "connector"), workers, func(d *overture.Dataset, rg int, part string) error {
			rows, err := readConnectors(d, rg, rect)
			if err != nil {
				return err
			}
			return writeJSONL(part, rows)
		})
	if err != nil {
		return net, err
	}

	segParts, _ := filepath.Glob(filepath.Join(partsDir, "segment", "*.jsonl"))
	for _, p := range segParts {
		rows, err := readJSONL[Segment](p)
		if err != nil {
			return net, err
		}
		net.Segments = append(net.Segments, rows...)
	}
	conParts, _ := filepath.Glob(filepath.Join(partsDir, "connector", "*.jsonl"))
	type conn struct {
		ID string     `json:"id"`
		XY [2]float64 `json:"xy"`
	}
	for _, p := range conParts {
		rows, err := readJSONL[conn](p)
		if err != nil {
			return net, err
		}
		for _, c := range rows {
			net.Connectors[c.ID] = c.XY
		}
	}

	net.Stats = NetStats{SegmentRowGroups: segRG, ConnectorRowGroups: conRG,
		Bytes: s.Fetch.Stats().Bytes - bytesBefore, Elapsed: time.Since(t0)}
	return net, nil
}

// sweep walks the row groups of a theme/type that intersect rect, calling fn
// once per row group that has no cached part yet.
func (s *Service) sweep(theme, typ string, rect geo.Rect, cols []string, partsDir string, workers int, fn func(*overture.Dataset, int, string) error) (int, error) {
	items, err := s.Cat.Items(theme, typ)
	if err != nil {
		return 0, err
	}
	type job struct {
		d  *overture.Dataset
		rg int
		it overture.Item
	}
	var jobs []job
	for _, it := range items {
		if !it.BBox.Intersects(rect) {
			continue
		}
		at, size, err := s.Fetch.Reader(it.URL)
		if err != nil {
			return 0, err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return 0, err
		}
		for _, rg := range d.Select(rect, 0) {
			jobs = append(jobs, job{d: d, rg: rg, it: it})
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	var firstErr error
	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(j job) {
			defer wg.Done()
			defer func() { <-sem }()
			part := filepath.Join(partsDir, fmt.Sprintf("%s-%04d.jsonl", clip(j.it.ID, 12), j.rg))
			if _, err := os.Stat(part); err == nil {
				return
			}
			if err := fn(j.d, j.rg, part); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}(j)
	}
	wg.Wait()
	return len(jobs), firstErr
}

// readSegments reads one row group of road segments.
func readSegments(d *overture.Dataset, rg int, rect geo.Rect) ([]Segment, error) {
	proj, err := d.Project(TransportColumns...)
	if err != nil {
		return nil, err
	}
	if err := proj.AddMulti(d, TransportMulti...); err != nil {
		return nil, err
	}
	connIdx := proj.MultiIndex("connectors.list.element.connector_id")
	flagIdx := proj.MultiIndex("road_flags.list.element.values.list.element")
	idx := map[string]int{}
	for i, p := range proj.Paths {
		idx[p] = i
	}
	var out []Segment
	err = overture.ScanMulti(d.RowGroup(rg), proj, func(v []parquet.Value, reps [][]parquet.Value) {
		line, ok := geo.ParseWKBLine(v[idx["geometry"]].ByteArray())
		if !ok || len(line) == 0 {
			return
		}
		// Keep segments that come anywhere near the box.
		near := false
		for _, p := range line {
			if rect.Contains(p.X, p.Y) {
				near = true
				break
			}
		}
		if !near {
			return
		}
		seg := Segment{
			ID:      str(v[idx["id"]]),
			Class:   str(v[idx["class"]]),
			Subtype: str(v[idx["subtype"]]),
			Name:    str(v[idx["names.primary"]]),
			Line:    make([][2]float64, 0, len(line)),
		}
		for _, p := range line {
			seg.Line = append(seg.Line, [2]float64{p.X, p.Y})
		}
		if connIdx >= 0 && connIdx < len(reps) {
			for _, cv := range reps[connIdx] {
				seg.Connects = append(seg.Connects, cv.String())
			}
		}
		if flagIdx >= 0 && flagIdx < len(reps) {
			for _, fv := range reps[flagIdx] {
				if f := fv.String(); f == "is_oneway" || f == "is_one_way" {
					seg.Oneway = true
				}
			}
		}
		out = append(out, seg)
	})
	return out, err
}

// readConnectors reads one row group of connector points.
func readConnectors(d *overture.Dataset, rg int, rect geo.Rect) ([]struct {
	ID string     `json:"id"`
	XY [2]float64 `json:"xy"`
}, error) {
	proj, err := d.Project(ConnectorColumns...)
	if err != nil {
		return nil, err
	}
	idx := map[string]int{}
	for i, p := range proj.Paths {
		idx[p] = i
	}
	var out []struct {
		ID string     `json:"id"`
		XY [2]float64 `json:"xy"`
	}
	err = overture.Scan(d.RowGroup(rg), proj, func(v []parquet.Value) {
		lon, lat, ok := geo.ParseWKBPoint(v[idx["geometry"]].ByteArray())
		if !ok || !rect.Contains(lon, lat) {
			return
		}
		out = append(out, struct {
			ID string     `json:"id"`
			XY [2]float64 `json:"xy"`
		}{ID: str(v[idx["id"]]), XY: [2]float64{lon, lat}})
	})
	return out, err
}

func writeJSONL[T any](path string, rows []T) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var v T
		if err := json.Unmarshal(line, &v); err != nil {
			continue
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

// ------------------------------- the graph ---------------------------------

// Mode is a travel mode.
type Mode string

const (
	ModeWalk  Mode = "walk"
	ModeBike  Mode = "bike"
	ModeDrive Mode = "drive"
)

// Graph is the routable network: nodes are connectors, edges are segments.
type Graph struct {
	Nodes   []string     // connector id per node
	XY      [][2]float64 // lon/lat per node
	adj     [][]halfEdge // outgoing edges
	nodeIdx map[string]int
	comp    *components // invalidated whenever the graph grows
	// segClass is the road class per edge index, for cost functions.
	segClass []string
}

type halfEdge struct {
	to     int
	metres float64
	secs   float64
	seg    int // index into names
	// leaveBearing is the compass bearing as the edge is left, arriveBearing as
	// it is arrived on: together with the previous edge's arriveBearing they make
	// a turn angle, which is what a no-left-turns rule needs.
	leaveBearing  float64
	arriveBearing float64
}

// SegNames keeps the street name of each edge for turn-by-turn output.
type SegNames []string

var classSpeed = map[string]float64{ // km/h, free flow
	"motorway": 100, "motorway_link": 60, "trunk": 90, "trunk_link": 50,
	"primary": 60, "primary_link": 40, "secondary": 50, "secondary_link": 35,
	"tertiary": 40, "tertiary_link": 30, "residential": 30, "living_street": 10,
	"unclassified": 30, "service": 15, "alley": 10, "track": 15,
}

// walkModeMPS is the walking mode's own pace: 5 km/h, brisk. A rider goes
// slower, which is what RouterOptions.WalkSpeed is for.
const walkModeMPS = 1.4

// modeAllows reports whether a class is usable in a mode, and the speed in m/s.
func modeAllows(m Mode, class string) (bool, float64) {
	switch m {
	case ModeWalk:
		switch class {
		case "motorway", "motorway_link", "trunk", "trunk_link":
			return false, 0
		}
		// 5 km/h, and steps cost double.
		return true, walkModeMPS
	case ModeBike:
		switch class {
		case "motorway", "motorway_link":
			return false, 0
		case "trunk", "trunk_link":
			// Many US arterials tagged trunk are ridden; the alternative is
			// losing crossings entirely.
			return true, 4.5
		case "footway", "pedestrian", "steps":
			// A bike can be walked down these, so they are passable at walking
			// pace rather than excluded: excluding them cuts the network apart at
			// every footbridge and plaza.
			return true, 1.4
		}
		// 16 km/h.
		return true, 4.5
	case ModeDrive:
		if s, ok := classSpeed[class]; ok {
			return true, s / 3.6
		}
		return false, 0
	}
	return false, 0
}

// BuildGraph turns an extracted network into a routable graph for one mode.
func BuildGraph(net Network, mode Mode) (*Graph, SegNames) {
	g := &Graph{nodeIdx: map[string]int{}}
	var names SegNames
	var edgeName []string

	addNode := func(id string, xy [2]float64) int {
		if i, ok := g.nodeIdx[id]; ok {
			return i
		}
		i := len(g.Nodes)
		g.Nodes = append(g.Nodes, id)
		g.XY = append(g.XY, xy)
		g.nodeIdx[id] = i
		return i
	}

	for _, seg := range net.Segments {
		ok, speed := modeAllows(mode, seg.Class)
		if !ok || len(seg.Connects) < 2 {
			continue
		}
		a, okA := net.Connectors[seg.Connects[0]]
		b, okB := net.Connectors[seg.Connects[len(seg.Connects)-1]]
		if !okA || !okB {
			continue
		}
		metres := polylineMeters(seg.Line)
		if metres == 0 {
			continue
		}
		secs := metres / speed
		si := len(edgeName)
		edgeName = append(edgeName, seg.Name)
		g.segClass = append(g.segClass, seg.Class)

		ia, ib := addNode(seg.Connects[0], a), addNode(seg.Connects[len(seg.Connects)-1], b)
		leave, arrive := edgeBearings(seg.Line, true)
		g.adj = growTo(g.adj, ia, ib)
		g.adj[ia] = append(g.adj[ia], halfEdge{to: ib, metres: metres, secs: secs, seg: si, leaveBearing: leave, arriveBearing: arrive})
		if !seg.Oneway {
			rleave, rarrive := edgeBearings(seg.Line, false)
			g.adj[ib] = append(g.adj[ib], halfEdge{to: ia, metres: metres, secs: secs, seg: si, leaveBearing: rleave, arriveBearing: rarrive})
		}
	}
	names = edgeName
	return g, names
}

func growTo(adj [][]halfEdge, i, j int) [][]halfEdge {
	max := i
	if j > max {
		max = j
	}
	for len(adj) <= max {
		adj = append(adj, nil)
	}
	return adj
}

// polylineMeters is the length of a lon/lat polyline.
// bearing is the initial compass bearing from one point to another, degrees
// clockwise from north.
func bearing(lon1, lat1, lon2, lat2 float64) float64 {
	rad := math.Pi / 180
	dLon := (lon2 - lon1) * rad
	y := math.Sin(dLon) * math.Cos(lat2*rad)
	x := math.Cos(lat1*rad)*math.Sin(lat2*rad) - math.Sin(lat1*rad)*math.Cos(lat2*rad)*math.Cos(dLon)
	return math.Mod(math.Atan2(y, x)/rad+360, 360)
}

// edgeBearings returns the leave and arrive bearings of a polyline, in either
// direction.
func edgeBearings(line [][2]float64, forward bool) (leave, arrive float64) {
	if len(line) < 2 {
		return 0, 0
	}
	first, second := line[0], line[1]
	last, penult := line[len(line)-1], line[len(line)-2]
	if forward {
		return bearing(first[0], first[1], second[0], second[1]),
			bearing(penult[0], penult[1], last[0], last[1])
	}
	return bearing(last[0], last[1], penult[0], penult[1]),
		bearing(second[0], second[1], first[0], first[1])
}

// turnDegrees is the signed angle from one bearing to the next, in [-180,180],
// positive to the right.
func turnDegrees(fromBearing, toBearing float64) float64 {
	d := math.Mod(toBearing-fromBearing+540, 360) - 180
	return d
}

func polylineMeters(line [][2]float64) float64 {
	var m float64
	for i := 1; i < len(line); i++ {
		m += geo.DistanceM(line[i-1][0], line[i-1][1], line[i][0], line[i][1])
	}
	return m
}

// Nearest returns the node closest to a point.
func (g *Graph) Nearest(lon, lat float64) (int, float64) {
	nodes, dists := g.NearestN(lon, lat, 1)
	if len(nodes) == 0 {
		return -1, dists[0]
	}
	return nodes[0], dists[0]
}

// compID and compSize are the connected components, computed on demand and
// thrown away when the graph grows.
// snapTieM is how much further a node may be and still count as "the same
// place" as the closest one when two components are compared: half a block.
const snapTieM = 60.0

type components struct {
	id   []int
	size []int
}

// EnsureComponents labels every node with its component.
func (g *Graph) EnsureComponents() *components {
	if g.comp != nil {
		return g.comp
	}
	c := &components{id: make([]int, len(g.Nodes)), size: nil}
	for i := range c.id {
		c.id[i] = -1
	}
	for i := range g.Nodes {
		if c.id[i] >= 0 {
			continue
		}
		label := len(c.size)
		queue := []int{i}
		c.id[i] = label
		n := 0
		for len(queue) > 0 {
			x := queue[0]
			queue = queue[1:]
			n++
			for _, e := range g.adj[x] {
				if c.id[e.to] < 0 {
					c.id[e.to] = label
					queue = append(queue, e.to)
				}
			}
		}
		c.size = append(c.size, n)
	}
	g.comp = c
	return c
}

// NearestUsable returns the closest nodes that sit in a real component, best
// first: the nearest node to a bar can be a two-node driveway stub, and routing
// from there is impossible however far the search widens, so components smaller
// than minSize are skipped.
//
// Among what is left, distance leads: a street five metres away beats a junction
// five hundred metres away that happens to belong to a bigger component, which
// is what ranking by size alone would pick. Size only breaks the tie between
// nodes that are all at the same place, within snapTieM of the closest.
func (g *Graph) NearestUsable(lon, lat float64, n int, minSize int) ([]int, []float64) {
	c := g.EnsureComponents()
	type cand struct {
		node int
		dist float64
		size int
	}
	var cands []cand
	for i, xy := range g.XY {
		d := geo.DistanceM(lon, lat, xy[0], xy[1])
		if d > 1000 {
			continue
		}
		sz := c.size[c.id[i]]
		if sz < minSize {
			continue
		}
		cands = append(cands, cand{node: i, dist: d, size: sz})
	}
	if len(cands) == 0 {
		return g.NearestN(lon, lat, n)
	}
	closest := cands[0].dist
	for _, cd := range cands {
		if cd.dist < closest {
			closest = cd.dist
		}
	}
	// "At the same place" stretches with distance: half a block when the end is
	// already close, proportionally further when the nearest road is far.
	tie := closest + snapTieM
	if half := closest * 1.5; half > tie {
		tie = half
	}
	sort.SliceStable(cands, func(a, b int) bool {
		an, bn := cands[a].dist <= tie, cands[b].dist <= tie
		if an != bn {
			return an
		}
		if an && cands[a].size != cands[b].size {
			return cands[a].size > cands[b].size
		}
		return cands[a].dist < cands[b].dist
	})
	// One candidate per component, nearest first within the biggest ones.
	nodes := make([]int, 0, n)
	dists := make([]float64, 0, n)
	seenComp := map[int]bool{}
	for _, cd := range cands {
		label := c.id[cd.node]
		if seenComp[label] {
			continue
		}
		seenComp[label] = true
		nodes = append(nodes, cd.node)
		dists = append(dists, cd.dist)
		if len(nodes) == n {
			break
		}
	}
	return nodes, dists
}

// NearestN returns the n closest nodes with their distances. Snapping to the
// single closest node is not enough: at the edge of a parking lot the closest
// node can be a three-node footway island, and the route then looks impossible
// when a road is 20 m away.
func (g *Graph) NearestN(lon, lat float64, n int) ([]int, []float64) {
	if n <= 0 {
		n = 1
	}
	type cand struct {
		node int
		dist float64
	}
	best := make([]cand, 0, n)
	for i, xy := range g.XY {
		d := geo.DistanceM(lon, lat, xy[0], xy[1])
		if len(best) == n && d >= best[len(best)-1].dist {
			continue
		}
		best = append(best, cand{node: i, dist: d})
		for j := len(best) - 1; j > 0 && best[j].dist < best[j-1].dist; j-- {
			best[j], best[j-1] = best[j-1], best[j]
		}
		if len(best) > n {
			best = best[:n]
		}
	}
	nodes := make([]int, len(best))
	dists := make([]float64, len(best))
	for i, c := range best {
		nodes[i], dists[i] = c.node, c.dist
	}
	return nodes, dists
}

// Route is the result of a shortest-path search.
type Route struct {
	Meters  float64 `json:"meters"`
	Seconds float64 `json:"seconds"` // travel time, after any cost function overrides
	// CostedSeconds is the objective the search minimised, which differs from
	// Seconds when a weight function is in play.
	CostedSeconds float64    `json:"costed_seconds,omitempty"`
	Nodes         int        `json:"nodes"`
	Legs          []RouteLeg `json:"legs"`
	SnapFrom      float64    `json:"snap_from_m"`
	SnapTo        float64    `json:"snap_to_m"`
	Mode          Mode       `json:"mode"`
	// Start and Arrive are the journey's clock: the time it set out from the
	// start node and the time it reached the destination. They are set only when
	// the caller gave a start time.
	Start  *time.Time `json:"start,omitempty"`
	Arrive *time.Time `json:"arrive,omitempty"`
}

// RouteLeg is one named stretch of the route.
type RouteLeg struct {
	Name    string  `json:"name,omitempty"`
	Meters  float64 `json:"meters"`
	Seconds float64 `json:"seconds"`
	// Start and Arrive bound the leg on the journey's clock, when there is one.
	Start  *time.Time `json:"start,omitempty"`
	Arrive *time.Time `json:"arrive,omitempty"`
}

// FindRoute is A* over the graph with a straight-line heuristic at the mode's
// fastest speed, which is admissible: no edge can beat a straight line at the
// speed limit of the fastest class.
func (g *Graph) FindRoute(from, to int, mode Mode, names SegNames) Route {
	rt, _ := g.FindRouteCosted(from, to, mode, names, nil)
	return rt
}

// FindRouteCosted is FindRoute with a pluggable traversal cost.
func (g *Graph) FindRouteCosted(from, to int, mode Mode, names SegNames, cost CostFunc) (Route, []int) {
	return g.FindRouteCostedAt(from, to, mode, names, cost, time.Time{})
}

// FindRouteCostedAt is FindRouteCosted starting the journey at a given wall
// clock time. The clock advances along the path by each edge's travel time — the
// cost function's own figure when it gives one — and every cost function call
// sees the time the journey would reach that edge, so a rule can price the
// evening rush differently from the morning.
//
// The clock is a property of the path, so it is tracked per node like any other
// state. The heuristic still assumes free-flow times, so a rule that makes a
// segment *quicker* than its default can only make the search less exact.
func (g *Graph) FindRouteCostedAt(from, to int, mode Mode, names SegNames, cost CostFunc, start time.Time) (Route, []int) {
	cache := newCostCache(cost)
	return g.findRoute(from, to, mode, names, cache, start)
}

// FindRouteWithFrontier is FindRoute, and also reports the settled nodes that
// came closest to the destination, best first. When there is no path — because
// the network has not been pulled yet — those are where to widen the search;
// one node is not enough, because a single frontier can sit behind a river with
// no bridge for kilometres.
func (g *Graph) FindRouteWithFrontier(from, to int, mode Mode, names SegNames) (Route, []int) {
	return g.findRoute(from, to, mode, names, nil, time.Time{})
}

func (g *Graph) findRoute(from, to int, mode Mode, names SegNames, cache *costCache, start time.Time) (Route, []int) {
	if from < 0 || to < 0 || from == to {
		return Route{}, nil
	}
	fastest := 1.4
	switch mode {
	case ModeBike:
		fastest = 4.5
	case ModeDrive:
		fastest = 100 / 3.6
	}
	h := func(n int) float64 {
		return geo.DistanceM(g.XY[n][0], g.XY[n][1], g.XY[to][0], g.XY[to][1]) / fastest
	}

	n := len(g.Nodes)
	arriveBearing := make([]float64, n)
	// Path state and a version per node: the version is part of the cost cache
	// key, so a node whose best path changes invalidates its cached weights.
	states := make([]State, n)
	stateVer := make([]uint32, n)
	gScore := make([]float64, n)
	// clock is the seconds from the start at which the best path reaches a node,
	// and usedSecs the travel time of the edge into it, after any cost function
	// override; together they give every leg its start and arrival time.
	clock := make([]float64, n)
	usedSecs := make([]float64, n)
	prev := make([]int, n)
	prevEdge := make([]int, n)
	done := make([]bool, n)
	for i := range gScore {
		gScore[i] = math.Inf(1)
		prev[i] = -1
	}
	gScore[from] = 0
	open := &nodeHeap{{node: from, f: h(from)}}

	// The settled nodes closest to the destination, for the widening loop.
	var frontier []int
	frontierH := math.Inf(1)
	for open.Len() > 0 {
		cur := heapPop(open)
		if done[cur.node] {
			continue
		}
		if hh := h(cur.node); hh < frontierH*1.5 || len(frontier) < 8 {
			frontier = append(frontier, cur.node)
			if hh < frontierH {
				frontierH = hh
			}
			if len(frontier) > 8 {
				frontier = frontier[1:]
			}
		}
		if cur.node == to {
			break
		}
		done[cur.node] = true
		for _, e := range g.adj[cur.node] {
			if done[e.to] {
				continue
			}
			edgeSecs := e.secs
			edgeCost := e.secs
			var nextState State
			if cache != nil {
				prevSeg := -1
				if cur.node != from {
					prevSeg = prevEdge[cur.node]
				}
				t := Traversal{
					Metres: e.metres, Seconds: e.secs,
					Class: g.classOf(e.seg), Name: nameOf(names, e.seg),
					From: g.XY[cur.node], To: g.XY[e.to],
					TurnDeg: turnDegrees(arriveBearing[cur.node], e.leaveBearing),
					State:   states[cur.node].Clone(),
				}
				if prevSeg < 0 {
					t.TurnDeg = 0
					t.PrevClass, t.PrevName = "", ""
				} else {
					t.PrevClass = g.classOf(prevSeg)
					t.PrevName = nameOf(names, prevSeg)
				}
				if !start.IsZero() {
					t.Elapsed = clock[cur.node]
					t.At = clockAt(start, clock[cur.node])
				}
				got := cache.weight(cur.node, stateVer[cur.node], e, t)
				// A cost function may replace the edge's travel time, not just
				// weight it: that is what moves the journey's clock.
				edgeSecs = e.secs
				if got.secs > 0 {
					edgeSecs = got.secs
				}
				edgeCost = edgeSecs * got.weight
				nextState = got.next
			}
			tent := gScore[cur.node] + edgeCost
			if tent < gScore[e.to] {
				gScore[e.to] = tent
				prev[e.to] = cur.node
				prevEdge[e.to] = e.seg
				arriveBearing[e.to] = e.arriveBearing
				clock[e.to] = clock[cur.node] + edgeSecs
				usedSecs[e.to] = edgeSecs
				if cache != nil {
					states[e.to] = nextState
					stateVer[e.to]++
				}
				heapPush(open, heapItem{node: e.to, f: tent + h(e.to)})
			}
		}
	}
	if math.IsInf(gScore[to], 1) {
		return Route{}, bestByDistance(g, frontier, to)
	}

	// Walk back.
	var path []int
	var segs []int
	for at := to; at != -1; at = prev[at] {
		path = append(path, at)
		if prevEdge[at] >= 0 {
			segs = append(segs, prevEdge[at])
		}
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	for i, j := 0, len(segs)-1; i < j; i, j = i+1, j-1 {
		segs[i], segs[j] = segs[j], segs[i]
	}

	rt := Route{Nodes: len(path), Mode: mode}
	elapsed := 0.0
	for i := 1; i < len(path); i++ {
		a, b := path[i-1], path[i]
		for _, e := range g.adj[a] {
			if e.to != b {
				continue
			}
			secs := usedSecs[b]
			if secs == 0 {
				secs = e.secs
			}
			leg := RouteLeg{Name: names[e.seg], Meters: e.metres, Seconds: secs}
			if !start.IsZero() {
				from := clockAt(start, elapsed)
				to := clockAt(start, elapsed+secs)
				leg.Start, leg.Arrive = &from, &to
			}
			elapsed += secs
			rt.Meters += e.metres
			rt.Seconds += secs
			rt.Legs = append(rt.Legs, leg)
			break
		}
	}
	if !start.IsZero() {
		s0 := start
		end := clockAt(start, elapsed)
		rt.Start, rt.Arrive = &s0, &end
	}
	rt.CostedSeconds = gScore[to]
	rt.Legs = mergeLegs(rt.Legs)
	return rt, nil
}

// clockAt is start plus secs, to the millisecond: float seconds carry more noise
// than a journey clock needs.
func clockAt(start time.Time, secs float64) time.Time {
	return start.Add(time.Duration(math.Round(secs*1000)) * time.Millisecond)
}

// classOf returns the road class of an edge index.
func (g *Graph) classOf(seg int) string {
	if seg < 0 || seg >= len(g.segClass) {
		return ""
	}
	return g.segClass[seg]
}

// nameOf returns the street name of an edge index.
func nameOf(names SegNames, seg int) string {
	if seg < 0 || seg >= len(names) {
		return ""
	}
	return names[seg]
}

// bestByDistance sorts candidate frontier nodes by their distance to the goal.
func bestByDistance(g *Graph, nodes []int, to int) []int {
	sort.SliceStable(nodes, func(i, j int) bool {
		di := geo.DistanceM(g.XY[nodes[i]][0], g.XY[nodes[i]][1], g.XY[to][0], g.XY[to][1])
		dj := geo.DistanceM(g.XY[nodes[j]][0], g.XY[nodes[j]][1], g.XY[to][0], g.XY[to][1])
		return di < dj
	})
	return nodes
}

func mergeLegs(legs []RouteLeg) []RouteLeg {
	var out []RouteLeg
	for _, l := range legs {
		if n := len(out); n > 0 && out[n-1].Name == l.Name {
			out[n-1].Meters += l.Meters
			out[n-1].Seconds += l.Seconds
			if l.Arrive != nil {
				out[n-1].Arrive = l.Arrive
			}
			continue
		}
		out = append(out, l)
	}
	return out
}

// heap

type heapItem struct {
	node int
	f    float64
}
type nodeHeap []heapItem

func (h nodeHeap) Len() int           { return len(h) }
func (h nodeHeap) Less(i, j int) bool { return h[i].f < h[j].f }
func (h nodeHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *nodeHeap) Push(x any)        { *h = append(*h, x.(heapItem)) }
func (h *nodeHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}
func heapPush(h *nodeHeap, it heapItem) { heap.Push(h, it) }
func heapPop(h *nodeHeap) heapItem      { return heap.Pop(h).(heapItem) }
