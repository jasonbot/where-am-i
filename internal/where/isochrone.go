package where

import (
	"fmt"
	"math"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/geom"
)

// Isochrones: everything reachable from a point within a time budget. The router
// already builds the network on demand, so this reuses it — load the area the
// budget could possibly cover, run Dijkstra with a cutoff, and draw the hull of
// what was reached.

// Isochrone is the reachable area.
type Isochrone struct {
	Mode    Mode        `json:"mode"`
	Seconds float64     `json:"seconds"`
	Nodes   int         `json:"nodes"`
	State   RouterStats `json:"stats"`
	AreaM2  float64     `json:"area_m2"`
	GeoJSON string      `json:"geojson,omitempty"`
	// Hull is what the polygon is: a convex hull of reachable junctions. It
	// overestimates wherever the network is concave — across a river with one
	// bridge, the hull fills the river.
	Hull bool `json:"hull"`
}

// Reachable runs Dijkstra from a node and returns the nodes reachable within
// maxSecs, with the time to each.
func (g *Graph) Reachable(from int, maxSecs float64) ([]int, []float64) {
	dist, _ := g.ReachableDist(from, maxSecs)
	var reached []int
	var out []float64
	for node, d := range dist {
		if math.IsInf(d, 1) {
			continue
		}
		reached = append(reached, node)
		out = append(out, d)
	}
	return reached, out
}

// ReachableDist is Reachable's Dijkstra without the list: for every node, the
// quickest time to it and the metres walked or ridden along that path, both
// +Inf where the budget does not reach.
func (g *Graph) ReachableDist(from int, maxSecs float64) (dist, metres []float64) {
	return g.reachFrom([]walkSource{{node: from}}, maxSecs)
}

// walkSource is one way onto the network: a node, and the time and metres it
// takes to get to it from where the rider stands.
type walkSource struct {
	node   int
	secs   float64
	metres float64
}

// reachFrom is one Dijkstra from several starting nodes at once, each beginning
// at its own time and metres. That is how a point is joined to the graph: a
// rider beside two pieces of network that do not meet can leave along either.
func (g *Graph) reachFrom(src []walkSource, maxSecs float64) (dist, metres []float64) {
	n := len(g.Nodes)
	dist = make([]float64, n)
	metres = make([]float64, n)
	done := make([]bool, n)
	for i := range dist {
		dist[i] = math.Inf(1)
	}
	open := &nodeHeap{}
	for _, s := range src {
		if s.node < 0 || s.node >= n || s.secs > maxSecs || s.secs >= dist[s.node] {
			continue
		}
		dist[s.node] = s.secs
		metres[s.node] = s.metres
		heapPush(open, heapItem{node: s.node, f: s.secs})
	}
	for open.Len() > 0 {
		cur := heapPop(open)
		if done[cur.node] {
			continue
		}
		done[cur.node] = true
		if dist[cur.node] > maxSecs {
			break
		}
		for _, e := range g.adj[cur.node] {
			if done[e.to] {
				continue
			}
			if t := dist[cur.node] + e.secs; t < dist[e.to] && t <= maxSecs {
				dist[e.to] = t
				metres[e.to] = metres[cur.node] + e.metres
				heapPush(open, heapItem{node: e.to, f: t})
			}
		}
	}
	return dist, metres
}

// ReachableArea loads the network a time budget could reach and returns the hull
// of the reachable junctions. The api.Service method Isochrone is the thin
// wrapper the two transports call.
func (s *Service) ReachableArea(lon, lat, seconds float64, mode Mode, partsDir string, workers int) (Isochrone, error) {
	if seconds <= 0 {
		return Isochrone{}, fmt.Errorf("where: isochrone needs a positive time budget")
	}
	// How far the budget could possibly reach, at the mode's fastest speed.
	speed := walkModeMPS
	switch mode {
	case ModeBike:
		speed = 4.5
	case ModeDrive:
		speed = 100 / 3.6
	}
	reach := seconds * speed
	// Load the ground the budget could reach at the fastest speed, plus a
	// margin: the geodesic circle's own box, not a square in degrees.
	loadM := reach*1.15 + 250
	r := s.NewRouter(RouterOptions{Mode: mode, PartsDir: partsDir, Workers: workers, LoadRadiusM: loadM})
	if _, err := r.Load(geo.Around(lon, lat, loadM)); err != nil {
		return Isochrone{}, err
	}
	nodes, _ := r.g.NearestUsable(lon, lat, 1, 20)
	if len(nodes) == 0 {
		return Isochrone{}, fmt.Errorf("where: no %s network near that point", mode)
	}
	reached, _ := r.g.Reachable(nodes[0], seconds)
	if len(reached) < 3 {
		return Isochrone{}, fmt.Errorf("where: fewer than three junctions reachable in %.0f s", seconds)
	}

	// A MultiPoint of the reachable junctions, then its convex hull.
	var mp []byte
	mp = append(mp, `{"type":"MultiPoint","coordinates":[`...)
	for i, n := range reached {
		if i > 0 {
			mp = append(mp, ',')
		}
		mp = append(mp, fmt.Sprintf("[%g,%g]", r.g.XY[n][0], r.g.XY[n][1])...)
	}
	mp = append(mp, `]}`...)
	g, err := geom.ParseGeoJSON(mp)
	if err != nil {
		return Isochrone{}, err
	}
	hull := g.ConvexHull()
	raw, err := geom.MarshalGeoJSON(hull)
	if err != nil {
		return Isochrone{}, err
	}
	return Isochrone{
		Mode: mode, Seconds: seconds, Nodes: len(reached), State: r.Stats,
		AreaM2: geom.AreaM2(hull), GeoJSON: string(raw), Hull: true,
	}, nil
}
