package where

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// twoStreetLine is a straight walk of two segments with different names, so the
// legs stay separate and the clock can be checked step by step.
//
//	c0 --- A St --- c1 --- B St --- c2
func twoStreetLine() Network {
	return Network{
		Connectors: map[string][2]float64{
			"c0": {-122.70, 45.52},
			"c1": {-122.698, 45.52},
			"c2": {-122.696, 45.52},
		},
		Segments: []Segment{
			{ID: "s0", Class: "residential", Connects: []string{"c0", "c1"}, Name: "A St",
				Line: [][2]float64{{-122.70, 45.52}, {-122.698, 45.52}}},
			{ID: "s1", Class: "residential", Connects: []string{"c1", "c2"}, Name: "B St",
				Line: [][2]float64{{-122.698, 45.52}, {-122.696, 45.52}}},
		},
	}
}

func TestRouteClockAdvancesPerLeg(t *testing.T) {
	g, names := BuildGraph(twoStreetLine(), ModeWalk)
	from, _ := g.Nearest(-122.70, 45.52)
	to, _ := g.Nearest(-122.696, 45.52)
	start := time.Date(2026, 7, 4, 17, 30, 0, 0, time.UTC)
	rt, _ := g.FindRouteCostedAt(from, to, ModeWalk, names, nil, start)

	if rt.Start == nil || rt.Arrive == nil {
		t.Fatalf("no clock on the route: %+v", rt)
	}
	if !rt.Start.Equal(start) {
		t.Fatalf("start = %v, want %v", rt.Start, start)
	}
	want := start.Add(time.Duration(rt.Seconds * float64(time.Second)))
	if got := rt.Arrive.Sub(want); got > time.Second || got < -time.Second {
		t.Fatalf("arrive = %v, want %v (travel %.1f s)", rt.Arrive, want, rt.Seconds)
	}
	if len(rt.Legs) != 2 {
		t.Fatalf("legs = %+v", rt.Legs)
	}
	if !rt.Legs[0].Start.Equal(start) {
		t.Fatalf("first leg starts %v, want %v", rt.Legs[0].Start, start)
	}
	if !rt.Legs[1].Start.Equal(*rt.Legs[0].Arrive) {
		t.Fatalf("gap between legs: %v then %v", rt.Legs[0].Arrive, rt.Legs[1].Start)
	}
	if d := rt.Legs[1].Arrive.Sub(*rt.Legs[0].Arrive); math.Abs(d.Seconds()-rt.Legs[1].Seconds) > 1 {
		t.Fatalf("second leg takes %.1f s but its span is %v", rt.Legs[1].Seconds, d)
	}
}

func TestRouteWithoutStartHasNoClock(t *testing.T) {
	g, names := BuildGraph(twoStreetLine(), ModeWalk)
	from, _ := g.Nearest(-122.70, 45.52)
	to, _ := g.Nearest(-122.696, 45.52)
	rt := g.FindRoute(from, to, ModeWalk, names)
	if rt.Start != nil || rt.Arrive != nil || rt.Legs[0].Start != nil {
		t.Fatalf("a timeless route grew a clock: %+v", rt)
	}
}

// A cost function that gives a segment its own travel time moves the journey's
// clock, not just the search's objective.
func TestCostSecondsOverrideMovesClock(t *testing.T) {
	g, names := BuildGraph(twoStreetLine(), ModeWalk)
	from, _ := g.Nearest(-122.70, 45.52)
	to, _ := g.Nearest(-122.696, 45.52)
	start := time.Date(2026, 7, 4, 17, 30, 0, 0, time.UTC)
	cost := PlainCostSeconds(func(t Traversal) (float64, float64) {
		return 1, 600 // ten minutes for any segment, however short
	})
	rt, _ := g.FindRouteCostedAt(from, to, ModeWalk, names, cost, start)
	if math.Abs(rt.Seconds-1200) > 1 {
		t.Fatalf("travel time %.1f s, want 1200 (two 600 s edges)", rt.Seconds)
	}
	if got := rt.Arrive.Sub(start); math.Abs(got.Seconds()-1200) > 1 {
		t.Fatalf("clock advanced %v, want 20 min", got)
	}
	if math.Abs(rt.CostedSeconds-1200) > 1 {
		t.Fatalf("costed %.1f s, want 1200", rt.CostedSeconds)
	}
}

// The search charges seconds x weight, but the clock only takes the seconds.
func TestCostWeightDoesNotMoveClock(t *testing.T) {
	g, names := BuildGraph(twoStreetLine(), ModeWalk)
	from, _ := g.Nearest(-122.70, 45.52)
	to, _ := g.Nearest(-122.696, 45.52)
	cost := PlainCost(func(t Traversal) float64 { return 3 })
	rt := g.FindRoute(from, to, ModeWalk, names)
	weighted, _ := g.FindRouteCostedAt(from, to, ModeWalk, names, cost, time.Time{})
	if math.Abs(weighted.Seconds-rt.Seconds) > 1 {
		t.Fatalf("weight moved the clock: %.1f s vs %.1f s", weighted.Seconds, rt.Seconds)
	}
	if weighted.CostedSeconds < 2.5*rt.Seconds {
		t.Fatalf("costed %.1f s is not 3x %.1f s", weighted.CostedSeconds, rt.Seconds)
	}
}

// Every cost call sees the clock of the path that reaches the edge.
func TestCostSeesArrivalTime(t *testing.T) {
	g, names := BuildGraph(twoStreetLine(), ModeWalk)
	from, _ := g.Nearest(-122.70, 45.52)
	to, _ := g.Nearest(-122.696, 45.52)
	start := time.Date(2026, 7, 4, 17, 30, 0, 0, time.UTC)
	var ats []time.Time
	var elapsed []float64
	cost := PlainCost(func(t Traversal) float64 {
		ats = append(ats, t.At)
		elapsed = append(elapsed, t.Elapsed)
		return 1
	})
	g.FindRouteCostedAt(from, to, ModeWalk, names, cost, start)
	if len(ats) == 0 {
		t.Fatal("the cost function was never called")
	}
	first := -1
	for i, e := range elapsed {
		if e == 0 {
			first = i
			break
		}
	}
	if first < 0 {
		t.Fatalf("no edge was reached at elapsed 0: %v", elapsed)
	}
	if !ats[first].Equal(start) {
		t.Fatalf("first edge reached at %v, want %v", ats[first], start)
	}
	if elapsed[len(elapsed)-1] < 100 {
		t.Fatalf("later edges did not advance the clock: %v", elapsed)
	}
}

func TestJSWeightReadsClockAndReturnsSeconds(t *testing.T) {
	src := `
function weight(t) {
  if (!t.at) return 1;
  if (t.at.getUTCHours() >= 16) return {weight: 4, seconds: t.metres / 2};
  return 1;
}`
	fn, err := NewJSCost(src)
	if err != nil {
		t.Fatal(err)
	}
	rush := time.Date(2026, 7, 4, 17, 0, 0, 0, time.UTC)
	got := fn(Traversal{Metres: 100, Seconds: 20, At: rush, Elapsed: 60, State: State{}})
	if got.Weight != 4 || got.Seconds != 50 {
		t.Fatalf("rush hour cost = %+v, want weight 4, 50 s", got)
	}
	morning := time.Date(2026, 7, 5, 8, 0, 0, 0, time.UTC)
	got = fn(Traversal{Metres: 100, Seconds: 20, At: morning, State: State{}})
	if got.Weight != 1 || got.Seconds != 0 {
		t.Fatalf("morning cost = %+v, want weight 1 and no override", got)
	}
	// Without a start time t.at is null, and the script must cope.
	got = fn(Traversal{Metres: 100, Seconds: 20, State: State{}})
	if got.Weight != 1 {
		t.Fatalf("timeless cost = %+v, want weight 1", got)
	}
}

func TestJSCostRejectsBadSeconds(t *testing.T) {
	for _, src := range []string{
		`function weight(t) { return {seconds: 30} }`,             // no weight, fine: 1
		`function weight(t) { return {weight: 2} }`,               // weight only, fine
		`function weight(t) { return {weight: "fast"} }`,          // not a number
		`function weight(t) { return {weight: 1, seconds: "x"} }`, // not a number
		`function weight(t) { return true }`,                      // neither number nor object
	} {
		_, err := NewJSCost(src)
		wantErr := src == `function weight(t) { return {weight: "fast"} }` ||
			src == `function weight(t) { return {weight: 1, seconds: "x"} }` ||
			src == `function weight(t) { return true }`
		if wantErr && err == nil {
			t.Errorf("accepted %s", src)
		}
		if !wantErr && err != nil {
			t.Errorf("rejected %s: %v", src, err)
		}
	}
}

// Every shipped example must compile and survive a warm-up call.
func TestExampleWeightsCompile(t *testing.T) {
	files, err := filepath.Glob("../../examples/weights/*.js")
	if err != nil || len(files) == 0 {
		t.Fatalf("no example weights: %v", err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		fn, err := NewJSCost(string(src))
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
			continue
		}
		// With a clock and without: a rule must cope with both.
		got := fn(Traversal{Metres: 200, Seconds: 30, Class: "primary", TurnDeg: -90,
			At: time.Date(2026, 7, 4, 17, 30, 0, 0, time.UTC), State: State{}})
		if got.Weight < 0 || math.IsNaN(got.Weight) {
			t.Errorf("%s: weight %v", filepath.Base(f), got.Weight)
		}
	}
}
