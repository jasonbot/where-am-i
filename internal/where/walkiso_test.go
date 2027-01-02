package where

import (
	"fmt"
	"math"
	"testing"

	"github.com/jasonbot/where-am-i/internal/transit"
)

// walkTimesOn is walkTimesFrom over a graph built for the test, indexed afresh.
func walkTimesOn(g *Graph, lon, lat, maxSecs, speed float64, stops []transit.WalkStop) []transit.WalkTime {
	return walkTimesFrom(g, newNodeIndex(g.XY), lon, lat, maxSecs, speed, stops)
}

// walkNet is a straight 200 m footway running north from c0, with a stub off it:
// enough to test the isochrone arithmetic without any data on disk.
func walkNet() Network {
	return Network{
		Connectors: map[string][2]float64{
			"c0": {-122.700, 45.5200},
			"c1": {-122.700, 45.5218}, // ~200 m north
			"c2": {-122.700, 45.5236}, // ~400 m north
			"c3": {-122.700, 45.5254}, // ~600 m north
		},
		Segments: []Segment{
			{ID: "s0", Class: "footway", Connects: []string{"c0", "c1"}, Name: "Walk",
				Line: [][2]float64{{-122.700, 45.5200}, {-122.700, 45.5218}}},
			{ID: "s1", Class: "footway", Connects: []string{"c1", "c2"}, Name: "Walk",
				Line: [][2]float64{{-122.700, 45.5218}, {-122.700, 45.5236}}},
			{ID: "s2", Class: "footway", Connects: []string{"c2", "c3"}, Name: "Walk",
				Line: [][2]float64{{-122.700, 45.5236}, {-122.700, 45.5254}}},
		},
	}
}

// TestWalkTimesOnPricesByStreets: a stop on the footway is priced by the walk
// along it, a stop short of the budget is reached, and one past it is not.
func TestWalkTimesOnPricesByStreets(t *testing.T) {
	g, _ := BuildGraph(walkNet(), ModeWalk)
	from, _ := g.Nearest(-122.700, 45.5200)
	if from < 0 {
		t.Fatal("no node at the start of the footway")
	}
	speed := 1.2 // a rider's 4.3 km/h
	stops := []transit.WalkStop{
		{Lon: -122.700, Lat: 45.5218},  // on c1, 200 m along
		{Lon: -122.6999, Lat: 45.5218}, // 8 m east of c1
		{Lon: -122.700, Lat: 45.5254},  // on c3, 600 m along
	}
	got := walkTimesOn(g, -122.700, 45.5200, 300, speed, stops)
	if got[0].Secs <= 0 || got[1].Secs <= got[0].Secs {
		t.Fatalf("stop on the footway %+v, stop off it %+v: the off-network walk should cost more", got[0], got[1])
	}
	if d := math.Abs(got[0].Metres - 200); d > 15 {
		t.Fatalf("metres to the 200 m stop = %.1f, want about 200", got[0].Metres)
	}
	if got[2].Secs >= 0 {
		t.Fatalf("the 600 m stop is reachable in %.0f s, want out of a 300 s budget", got[2].Secs)
	}
}

// TestWalkTimesFromJoinsOnEveryNearbyNode: a stop on a walkway that does not
// join the street network is still reachable when the walkway is beside the
// rider, because every node near the point is a way onto the graph.
func TestWalkTimesFromJoinsOnEveryNearbyNode(t *testing.T) {
	net := walkNet()
	// A 40 m stub of walkway 6 m north of the start, joining nothing.
	net.Connectors["x0"] = [2]float64{-122.70000, 45.52006}
	net.Connectors["x1"] = [2]float64{-122.69946, 45.52006}
	net.Segments = append(net.Segments, Segment{
		ID: "x", Class: "footway", Connects: []string{"x0", "x1"}, Name: "Plaza",
		Line: [][2]float64{net.Connectors["x0"], net.Connectors["x1"]},
	})
	g, _ := BuildGraph(net, ModeWalk)
	stops := []transit.WalkStop{{Lon: -122.69947, Lat: 45.52006}} // on the stub
	got := walkTimesOn(g, -122.70000, 45.52000, 600, walkModeMPS, stops)
	if got[0].Secs <= 0 {
		t.Fatalf("the stop at the end of the stub is unreachable: %+v", got[0])
	}
	if got[0].Metres < 40 || got[0].Metres > 60 {
		t.Fatalf("metres to the stub's end = %.0f, want about 46", got[0].Metres)
	}
}

// pierNet is a 370 m street running east with a 3x3 scrap of footway 50 m south
// of it that joins nothing: a pier deck, or the paving behind a gate. The scrap
// is nearer to the point in the test than any node on the street, and it is
// small enough that it is not a network a walk can set out from.
func pierNet() Network {
	conn := map[string][2]float64{}
	var segs []Segment
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("s%d", i)
		conn[id] = [2]float64{-122.7000 + float64(i)*0.0002, 45.52000}
		if i > 0 {
			segs = append(segs, Segment{
				ID:       fmt.Sprintf("ss%d", i),
				Class:    "footway",
				Connects: []string{fmt.Sprintf("s%d", i-1), id},
				Line:     [][2]float64{conn[fmt.Sprintf("s%d", i-1)], conn[id]},
			})
		}
	}
	for dy := 0; dy < 3; dy++ {
		for dx := 0; dx < 3; dx++ {
			id := fmt.Sprintf("d%d%d", dx, dy)
			conn[id] = [2]float64{-122.7000 + float64(dx)*0.0001, 45.51955 + float64(dy)*0.00005}
		}
	}
	for dy := 0; dy < 3; dy++ {
		for dx := 0; dx < 3; dx++ {
			here := fmt.Sprintf("d%d%d", dx, dy)
			if dx < 2 {
				next := fmt.Sprintf("d%d%d", dx+1, dy)
				segs = append(segs, Segment{ID: "dx" + here, Class: "footway",
					Connects: []string{here, next}, Line: [][2]float64{conn[here], conn[next]}})
			}
			if dy < 2 {
				next := fmt.Sprintf("d%d%d", dx, dy+1)
				segs = append(segs, Segment{ID: "dy" + here, Class: "footway",
					Connects: []string{here, next}, Line: [][2]float64{conn[here], conn[next]}})
			}
		}
	}
	return Network{Connectors: conn, Segments: segs}
}

// TestWalkTimesFromSkipsScrapsTheStreetsDoNotReach: standing on the deck of a
// pier, every node within arm's reach is on a scrap that joins nothing, and the
// street is 50 m off. Joining there and stopping answers "no stop in reach" for
// a rider who is one crossing away from the whole city, so the nearest nodes on
// a network a walk can actually set out on are the ways onto the graph.
func TestWalkTimesFromSkipsScrapsTheStreetsDoNotReach(t *testing.T) {
	g, _ := BuildGraph(pierNet(), ModeWalk)
	// The point stands on the scrap, and the eight nearest nodes are all on it.
	lon, lat := -122.70000, 45.51955
	idx := newNodeIndex(g.XY)
	comps := g.EnsureComponents()
	near := idx.within(lon, lat, joinM, joinNodes)
	if len(near) != joinNodes {
		t.Fatalf("%d nodes within %.0f m, want the scrap's %d", len(near), joinM, joinNodes)
	}
	for _, c := range near {
		if comps.size[comps.id[c.node]] >= minJoinComponent {
			t.Fatalf("node %d is %.0f m away on a component of %d: the scrap has to be nearer than the street",
				c.node, c.dist, comps.size[comps.id[c.node]])
		}
	}
	stops := []transit.WalkStop{{Lon: -122.7000 + 24*0.0002, Lat: 45.52000}} // the far end of the street
	got := walkTimesOn(g, lon, lat, 600, walkModeMPS, stops)
	if got[0].Secs <= 0 {
		t.Fatalf("the stop on the street is unreachable from the scrap: %+v", got[0])
	}
	// 50 m from the scrap up to the street, then 375 m along it, less the shortcut
	// the search may take from a way onto the graph nearer the stop.
	if got[0].Metres < 350 || got[0].Metres > 430 {
		t.Fatalf("metres to the stop = %.0f, want about 425", got[0].Metres)
	}
}

// TestWalkTimesOnKeepsThePace: a slower rider takes longer for the same walk,
// which is what the speed knob is for. The pace goes into the edges when the
// graph is built, so each pace is its own graph.
func TestWalkTimesOnKeepsThePace(t *testing.T) {
	stops := []transit.WalkStop{{Lon: -122.700, Lat: 45.5218}}
	brisk := walkTimesOn(builtWalk(t, 1.4), -122.700, 45.5200, 600, 1.4, stops)
	slow := walkTimesOn(builtWalk(t, 0.9), -122.700, 45.5200, 600, 0.9, stops)
	if brisk[0].Secs <= 0 || slow[0].Secs <= brisk[0].Secs {
		t.Fatalf("brisk %+v, slow %+v: the slower pace should take longer", brisk[0], slow[0])
	}
	if d := math.Abs(slow[0].Secs/brisk[0].Secs - 1.4/0.9); d > 0.05 {
		t.Fatalf("slow/brisk = %.3f, want about %.3f", slow[0].Secs/brisk[0].Secs, 1.4/0.9)
	}
	// The metres are the same walk whatever the pace.
	if d := math.Abs(slow[0].Metres - brisk[0].Metres); d > 0.5 {
		t.Fatalf("metres differ with the pace: %.1f and %.1f", slow[0].Metres, brisk[0].Metres)
	}
}

// builtWalk builds the test footway at a walking pace and returns its graph, with
// node 0 being the southern end.
func builtWalk(t *testing.T, speed float64) *Graph {
	t.Helper()
	r := &Router{
		opt:   RouterOptions{Mode: ModeWalk, WalkSpeed: speed},
		g:     &Graph{nodeIdx: map[string]int{}},
		segID: map[string]bool{},
	}
	r.add(walkNet())
	from, _ := r.g.Nearest(-122.700, 45.5200)
	if from < 0 {
		t.Fatal("no node at the start of the footway")
	}
	if from != 0 {
		t.Fatalf("nearest node is %d, want the southern end at 0", from)
	}
	return r.g
}

// TestRouterWalkSpeedSetsTheEdges: the router's walking edges move at the pace
// it was given, and leave the other modes alone.
func TestRouterWalkSpeedSetsTheEdges(t *testing.T) {
	net := walkNet()
	metres := polylineMeters(net.Segments[0].Line)
	r := &Router{
		opt:   RouterOptions{Mode: ModeWalk, WalkSpeed: 1.0},
		g:     &Graph{nodeIdx: map[string]int{}},
		segID: map[string]bool{},
	}
	r.add(net)
	if len(r.g.adj) == 0 || len(r.g.adj[0]) == 0 {
		t.Fatal("no edges were added")
	}
	e := r.g.adj[0][0]
	if d := math.Abs(e.secs - metres/1.0); d > 0.01 {
		t.Fatalf("edge from a 1.0 m/s walk took %.2f s, want %.2f", e.secs, metres)
	}
	// Unset, the mode's own 1.4 m/s stands.
	r2 := &Router{
		opt:   RouterOptions{Mode: ModeWalk},
		g:     &Graph{nodeIdx: map[string]int{}},
		segID: map[string]bool{},
	}
	r2.add(net)
	if d := math.Abs(r2.g.adj[0][0].secs - metres/walkModeMPS); d > 0.01 {
		t.Fatalf("default walking edge %.2f s, want %.2f", r2.g.adj[0][0].secs, metres/walkModeMPS)
	}
}

// TestNodeIndexNearest: the grid finds the node nearest a point, and says so
// when the nearest one is further than asked for.
func TestNodeIndexNearest(t *testing.T) {
	ix := newNodeIndex([][2]float64{
		{-122.700, 45.520},
		{-122.600, 45.600},
	})
	n, d, ok := ix.nearest(-122.6999, 45.5201, snapM)
	if !ok || n != 0 || d > 20 {
		t.Fatalf("nearest = %d %.1f m ok=%v, want node 0 within 20 m", n, d, ok)
	}
	if _, _, ok := ix.nearest(-120, 40, snapM); ok {
		t.Fatal("a point in the ocean found a node")
	}
}

// TestWalkIsochroneWithoutData: a service with no road data behind it says so
// rather than answering falsely, which is the cue for the crow-flies fallback.
func TestWalkIsochroneWithoutData(t *testing.T) {
	w := WalkIsochrone{Service: &Service{}}
	got, ok := w.WalkTimes(-122.7, 45.52, 600, []transit.WalkStop{{Lon: -122.7, Lat: 45.52}})
	if ok {
		t.Fatal("a service with no fetcher answered true")
	}
	if len(got) != 1 || got[0].Secs >= 0 {
		t.Fatalf("times = %+v, want one unreachable stop", got)
	}
	if _, ok := (WalkIsochrone{}).WalkTimes(-122.7, 45.52, 600, nil); ok {
		t.Fatal("an empty provider answered true")
	}
}

// TestReachableDistCarriesMetres: the time and the metres along the quickest
// path agree with each other for every pace.
func TestReachableDistCarriesMetres(t *testing.T) {
	g, _ := BuildGraph(walkNet(), ModeWalk)
	from, _ := g.Nearest(-122.700, 45.5200)
	secs, metres := g.ReachableDist(from, 600)
	if len(secs) != len(g.Nodes) || len(metres) != len(g.Nodes) {
		t.Fatalf("arrays of %d and %d for %d nodes", len(secs), len(metres), len(g.Nodes))
	}
	for i := range secs {
		if math.IsInf(secs[i], 1) {
			continue
		}
		if d := math.Abs(secs[i]*walkModeMPS - metres[i]); d > 1.0 {
			t.Fatalf("node %d: %.1f s at %.1f m/s is %.1f m, got %.1f m", i, secs[i], walkModeMPS, secs[i]*walkModeMPS, metres[i])
		}
	}
	// A budget below the first edge reaches the start and nothing else.
	tight, _ := g.ReachableDist(from, 10)
	reached := 0
	for _, s := range tight {
		if !math.IsInf(s, 1) {
			reached++
		}
	}
	if reached != 1 {
		t.Fatalf("%d nodes reachable in 10 s, want just the start", reached)
	}
}
