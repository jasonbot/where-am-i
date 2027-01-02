package where

import (
	"math"
	"sort"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/transit"
)

// snapM is how far a stop may be from the walking network and still count as on
// it. A stop is a sign at the kerb, and the road it stands beside is nearer than
// this everywhere it is published.
const snapM = 250.0

// joinM is how far a rider may be from the walking network and still count as
// standing on it. Every node inside it is a way onto the graph, so a rider
// beside two pieces of network that do not join — a sidewalk island in a plaza,
// the far side of a fence — is not stranded by which one happened to be nearest.
const joinM = 150.0

// joinNodes bounds how many ways onto the network one point may use.
const joinNodes = 8

// minJoinComponent is how many nodes a component needs before a point may join
// it: the same threshold Graph.NearestUsable snaps a route to. A pier deck or a
// scrap beside a gate is a small island of footway that the street network does
// not touch, and a rider standing on one is not on the streets yet. Should every
// node inside joinM be on such a scrap — a genuinely short network, a box loaded
// too tight to hold more — the nearest nodes are used anyway, so this can only
// take away a way onto the network that went nowhere.
const minJoinComponent = 20

// WalkIsochrone prices walking on the street network: given a point and the
// stops around it, it says how long the walk to each takes. That is the access
// and egress half of a transit journey — transit.WalkProvider is the interface
// the search talks to, and this is the implementation with road data behind it.
//
// It is a walk on streets rather than a straight line, which is what makes it
// worth the loading: a station across a river with one bridge is priced for the
// bridge, a stop on the far side of a motorway is priced for the crossing, and
// the pace is the rider's, not a fit adult's.
//
// The transit package cannot import this one, so the wiring lives in
// Service.TransitRoute, which builds a WalkIsochrone per journey and hands it
// to the search.
type WalkIsochrone struct {
	// Service reads the road data. A nil Service, or one with no Overture
	// fetcher, answers false and the search keeps its crow-flies range.
	Service *Service
	// Speed is the walking pace in metres per second; zero means
	// transit.DefaultWalkMPS, a rider's 2 mph.
	Speed float64
	// PartsDir is where the extracted road parts are cached; empty means the
	// service's own transport directory.
	PartsDir string
	// Workers bounds the parallel row-group scans.
	Workers int
}

// WalkTimes implements transit.WalkProvider: for each stop, the walk time and
// the metres along the quickest path, or Secs below zero for a stop the network
// does not reach within maxSecs. It reports false when it has no walk network to
// answer with at all — that is the cue for the caller's fallback, not an error.
func (w WalkIsochrone) WalkTimes(lon, lat float64, maxSecs float64, stops []transit.WalkStop) ([]transit.WalkTime, bool) {
	out := make([]transit.WalkTime, len(stops))
	for i := range out {
		out[i].Secs = -1
	}
	s := w.Service
	if s == nil || s.Fetch == nil || maxSecs <= 0 || len(stops) == 0 {
		return out, false
	}
	dbg := func(format string, a ...any) {
		if s.Debug != nil {
			s.Debug("walk isochrone: "+format, a...)
		}
	}
	speed := w.Speed
	if speed <= 0 {
		speed = transit.DefaultWalkMPS
	}
	parts := w.PartsDir
	if parts == "" {
		parts = s.IndexDir + "/transport"
	}
	// Load the ground the isochrone could cover: the budget at the rider's pace
	// as the crow flies, which is the most a shorter street path can reach.
	reach := maxSecs * speed
	loadM := reach*1.15 + 250
	r := s.NewRouter(RouterOptions{
		Mode: ModeWalk, PartsDir: parts, Workers: w.Workers,
		LoadRadiusM: loadM, WalkSpeed: speed,
	})
	if _, err := r.Load(geo.Around(lon, lat, loadM)); err != nil {
		dbg("no road data at %.5f,%.5f: %v", lon, lat, err)
		return out, false
	}
	if len(r.g.Nodes) == 0 {
		dbg("no walking network at %.5f,%.5f", lon, lat)
		return out, false
	}
	times := walkTimesFrom(r.g, newNodeIndex(r.g.XY), lon, lat, maxSecs, speed, stops)
	reached := 0
	for _, t := range times {
		if t.Secs >= 0 {
			reached++
		}
	}
	dbg("%d of %d stops walkable from %.5f,%.5f inside %.0f s", reached, len(stops), lon, lat, maxSecs)
	return times, true
}

// walkTimesFrom prices the walks from a point on an already built graph, which
// is the half of WalkTimes that does not touch the disk. Every node within joinM
// of the point is a way onto the network, each starting at the time it takes to
// cross that gap.
func walkTimesFrom(g *Graph, idx *nodeIndex, lon, lat, maxSecs, speed float64, stops []transit.WalkStop) []transit.WalkTime {
	out := make([]transit.WalkTime, len(stops))
	for i := range out {
		out[i].Secs = -1
	}
	// Ways onto the network: the nearest nodes, each charged for the walk from
	// the point to it. A node on a scrap the streets do not reach — the deck of
	// a pier, a footway behind a gate — is not a way in, so it only counts when
	// nothing larger is in reach: joining there would answer "no stop within
	// reach" from somewhere a few steps off a whole street. The scrap can be the
	// nearest thing to the rider and the street a block off, so the count of ways
	// in is spent after the scraps are dropped, not before.
	comps := g.EnsureComponents()
	var src, all []walkSource
	for _, c := range idx.within(lon, lat, joinM, 0) {
		secs := c.dist / speed
		if secs > maxSecs {
			continue
		}
		w := walkSource{node: c.node, secs: secs, metres: c.dist}
		if comps.size[comps.id[c.node]] >= minJoinComponent {
			src = append(src, w)
		} else {
			all = append(all, w)
		}
	}
	if len(src) == 0 {
		src = all
	}
	if len(src) > joinNodes {
		src = src[:joinNodes]
	}
	if len(src) == 0 {
		return out
	}
	secs, metres := g.reachFrom(src, maxSecs)
	for i, st := range stops {
		// The stop is joined to the network at whichever node gets there
		// quickest, not merely the nearest one: a kerb beside an isolated
		// footway stub is also beside the street, and the street is the way in.
		best, bestT, bestD := -1, math.Inf(1), 0.0
		idx.cells(st.Lon, st.Lat, snapM, func(nodes []int32) {
			for _, n := range nodes {
				if math.IsInf(secs[n], 1) {
					continue
				}
				p := idx.xy[n]
				d := geo.DistanceM(st.Lon, st.Lat, p[0], p[1])
				if d > snapM {
					continue
				}
				if t := secs[n] + d/speed; t < bestT {
					best, bestT, bestD = int(n), t, d
				}
			}
		})
		if best < 0 || bestT > maxSecs {
			continue
		}
		out[i] = transit.WalkTime{Secs: bestT, Metres: metres[best] + bestD}
	}
	return out
}

// nodeIndex finds the graph node nearest a point without scanning every node,
// which matters here: one search asks about every stop around two points, and a
// walk graph of a city has hundreds of thousands of nodes.
type nodeIndex struct {
	xy   [][2]float64
	cell float64
	grid map[[2]int32][]int32
}

// nodeAt is one node found by the index, and how far the point is from it.
type nodeAt struct {
	node int
	dist float64
}

func newNodeIndex(xy [][2]float64) *nodeIndex {
	const cell = 0.0025 // about 200 m at this latitude band
	ix := &nodeIndex{xy: xy, cell: cell, grid: make(map[[2]int32][]int32, len(xy)/2+1)}
	for i := range xy {
		k := ix.key(xy[i][0], xy[i][1])
		ix.grid[k] = append(ix.grid[k], int32(i))
	}
	return ix
}

func (ix *nodeIndex) key(lon, lat float64) [2]int32 {
	return [2]int32{int32(math.Floor(lon / ix.cell)), int32(math.Floor(lat / ix.cell))}
}

// cells visits the cells that could hold a node within maxM of the point. The
// grid is in degrees, so the rings are counted separately by direction: a degree
// of latitude is 110.6 km at its shortest and a degree of longitude is that times
// cos(lat), so a longitude ring is only worth cos(lat) of a latitude ring and the
// search has to reach further in x near the poles.
func (ix *nodeIndex) cells(lon, lat, maxM float64, fn func(nodes []int32)) {
	const minMetresPerDegLat = 110574.0 // WGS84, at the equator's meridian
	ringLat := int32(math.Ceil(maxM / (ix.cell * minMetresPerDegLat)))
	if ringLat < 1 {
		ringLat = 1
	}
	cos := math.Cos(lat * math.Pi / 180)
	if cos < 1e-6 {
		cos = 1e-6
	}
	ringLon := int32(math.Ceil(maxM / (ix.cell * 111320 * cos)))
	if ringLon < 1 {
		ringLon = 1
	}
	k := ix.key(lon, lat)
	for dy := -ringLat; dy <= ringLat; dy++ {
		for dx := -ringLon; dx <= ringLon; dx++ {
			if nodes, ok := ix.grid[[2]int32{k[0] + dx, k[1] + dy}]; ok {
				fn(nodes)
			}
		}
	}
}

// within returns the nearest nodes to a point, at most limit of them, all inside
// maxM, nearest first.
func (ix *nodeIndex) within(lon, lat, maxM float64, limit int) []nodeAt {
	var out []nodeAt
	ix.cells(lon, lat, maxM, func(nodes []int32) {
		for _, n := range nodes {
			p := ix.xy[n]
			if d := geo.DistanceM(lon, lat, p[0], p[1]); d <= maxM {
				out = append(out, nodeAt{node: int(n), dist: d})
			}
		}
	})
	sortNodes(out)
	if limit > 0 && len(out) > limit {
		return out[:limit]
	}
	return out
}

// sortNodes puts the nearest node first, ties broken by index so the order is
// the same from one run to the next.
func sortNodes(s []nodeAt) {
	sort.Slice(s, func(i, j int) bool {
		if s[i].dist != s[j].dist {
			return s[i].dist < s[j].dist
		}
		return s[i].node < s[j].node
	})
}

// nearest returns the node closest to the point and the crow-flies metres to it,
// or false when nothing lies within maxM.
func (ix *nodeIndex) nearest(lon, lat, maxM float64) (int, float64, bool) {
	out := ix.within(lon, lat, maxM, 1)
	if len(out) == 0 {
		return 0, 0, false
	}
	return out[0].node, out[0].dist, true
}
