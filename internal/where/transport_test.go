package where

import (
	"math"
	"testing"
)

// A tiny network: four connectors in a line, three segments between them.
//
//	c0 --- s0 (residential) --- c1 --- s1 (footway) --- c2
//	                               \--- s2 (motorway) --- c3 (same endpoints as s1)
func testNetwork() Network {
	return Network{
		Connectors: map[string][2]float64{
			"c0": {-122.70, 45.52},
			"c1": {-122.698, 45.52},
			"c2": {-122.696, 45.52},
			"c3": {-122.696, 45.52},
		},
		Segments: []Segment{
			{ID: "s0", Class: "residential", Connects: []string{"c0", "c1"}, Name: "A St",
				Line: [][2]float64{{-122.70, 45.52}, {-122.698, 45.52}}},
			{ID: "s1", Class: "footway", Connects: []string{"c1", "c2"}, Name: "Walk",
				Line: [][2]float64{{-122.698, 45.52}, {-122.696, 45.52}}},
			{ID: "s2", Class: "motorway", Connects: []string{"c1", "c3"}, Name: "Fwy",
				Line: [][2]float64{{-122.698, 45.52}, {-122.696, 45.52}}},
		},
	}
}

func TestBuildGraphFiltersByMode(t *testing.T) {
	net := testNetwork()

	gWalk, names := BuildGraph(net, ModeWalk)
	if len(gWalk.Nodes) < 3 {
		t.Fatalf("walk graph has %d nodes", len(gWalk.Nodes))
	}
	// The motorway must not be walkable, the footway must be.
	var sawFootway, sawMotorway bool
	for _, leg := range []int{0, 1} {
		_ = leg
	}
	for i := range gWalk.adj {
		for _, e := range gWalk.adj[i] {
			switch names[e.seg] {
			case "Walk":
				sawFootway = true
			case "Fwy":
				sawMotorway = true
			}
		}
	}
	if !sawFootway || sawMotorway {
		t.Fatalf("walk graph: footway=%v motorway=%v", sawFootway, sawMotorway)
	}

	gDrive, dnames := BuildGraph(net, ModeDrive)
	var driveFootway, driveMotorway bool
	for i := range gDrive.adj {
		for _, e := range gDrive.adj[i] {
			switch dnames[e.seg] {
			case "Walk":
				driveFootway = true
			case "Fwy":
				driveMotorway = true
			}
		}
	}
	if driveFootway || !driveMotorway {
		t.Fatalf("drive graph: footway=%v motorway=%v", driveFootway, driveMotorway)
	}
}

func TestOnewayIsRespected(t *testing.T) {
	net := testNetwork()
	net.Segments[0].Oneway = true // A St, c0 -> c1 only
	g, _ := BuildGraph(net, ModeDrive)

	total := 0
	for i := range g.adj {
		total += len(g.adj[i])
	}
	if total != 3 { // one-way s0 + two-way s2 (s1 is a footway)
		t.Fatalf("drive edges = %d, want 3 (one one-way + one two-way)", total)
	}
	// Routing backwards over the one-way street must still work via another path
	// or fail: here c0 is a dead end, so c1 -> c0 has no driving route.
	from, _ := g.Nearest(-122.698, 45.52)
	to, _ := g.Nearest(-122.70, 45.52)
	if rt := g.FindRoute(from, to, ModeDrive, nil); rt.Meters != 0 {
		t.Fatalf("drove the wrong way down a one-way street: %.0f m", rt.Meters)
	}
}

func TestFindRoutePicksShorterPath(t *testing.T) {
	// Two routes between c0 and c2: a short footway and a long residential
	// detour. Walking must take the short one.
	net := Network{
		Connectors: map[string][2]float64{
			"c0": {-122.70, 45.52}, "c1": {-122.695, 45.52}, "c2": {-122.69, 45.52},
			"far": {-122.695, 45.53},
		},
		Segments: []Segment{
			{ID: "direct", Class: "footway", Connects: []string{"c0", "c2"}, Name: "Short",
				Line: [][2]float64{{-122.70, 45.52}, {-122.69, 45.52}}},
			{ID: "detour1", Class: "residential", Connects: []string{"c0", "far"}, Name: "Long A",
				Line: [][2]float64{{-122.70, 45.52}, {-122.695, 45.53}}},
			{ID: "detour2", Class: "residential", Connects: []string{"far", "c2"}, Name: "Long B",
				Line: [][2]float64{{-122.695, 45.53}, {-122.69, 45.52}}},
		},
	}
	g, names := BuildGraph(net, ModeWalk)
	from, _ := g.Nearest(-122.70, 45.52)
	to, _ := g.Nearest(-122.69, 45.52)
	rt := g.FindRoute(from, to, ModeWalk, names)
	if rt.Meters == 0 {
		t.Fatal("no route")
	}
	if rt.Meters > 800 {
		t.Fatalf("took the %.0f m detour instead of the 780 m direct path", rt.Meters)
	}
	if len(rt.Legs) == 0 || rt.Legs[0].Name != "Short" {
		t.Fatalf("legs = %+v", rt.Legs)
	}
	if math.Abs(rt.Seconds-rt.Meters/1.4) > 1 {
		t.Fatalf("time %.1f s does not match the walking speed for %.0f m", rt.Seconds, rt.Meters)
	}
}

func TestSnappingAndAdjacentLegMerging(t *testing.T) {
	net := testNetwork()
	g, names := BuildGraph(net, ModeWalk)
	node, d := g.Nearest(-122.7001, 45.5201)
	if node < 0 || d > 20 {
		t.Fatalf("snapped %.1f m away", d)
	}
	// Route c0 -> c2 over two segments with the same name: they merge into one leg.
	net.Segments[1].Name = "A St"
	g2, names2 := BuildGraph(net, ModeWalk)
	a, _ := g2.Nearest(-122.70, 45.52)
	b, _ := g2.Nearest(-122.696, 45.52)
	rt := g2.FindRoute(a, b, ModeWalk, names2)
	if len(rt.Legs) != 1 {
		t.Fatalf("adjacent same-name legs did not merge: %+v", rt.Legs)
	}
	_ = names
}
