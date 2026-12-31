package where

import (
	"testing"
)

const noLeftTurns = `
function weight(t) {
  if (t.turn_deg < -45) return 20;
  return 1;
}`

func TestJSCostWeightsTurns(t *testing.T) {
	fn, err := NewJSCost(noLeftTurns)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		turn float64
		want float64
	}{{-90, 20}, {90, 1}, {-10, 1}} {
		if got, _ := fn(Traversal{TurnDeg: c.turn, State: State{}}); got != c.want {
			t.Errorf("turn %.0f weighted %v, want %v", c.turn, got, c.want)
		}
	}
}

// The journey object persists across every call in one routing run, and is
// fresh for the next run.
func TestJSJourneyPersistsAcrossCalls(t *testing.T) {
	src := `
function weight(t) {
  journey.calls = (journey.calls || 0) + 1;
  if (journey.calls > 3) return 5;
  return 1;
}`
	prog, err := CompileJS(src)
	if err != nil {
		t.Fatal(err)
	}
	fn, err := prog.NewWeigher()
	if err != nil {
		t.Fatal(err)
	}
	var got []float64
	for i := 0; i < 5; i++ {
		w, _ := fn(Traversal{State: State{}})
		got = append(got, w)
	}
	if got[0] != 1 || got[3] != 5 {
		t.Fatalf("journey counter did not persist: %v", got)
	}
	// A new route gets a new journey.
	fn2, err := prog.NewWeigher()
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := fn2(Traversal{State: State{}}); w != 1 {
		t.Fatalf("a fresh run kept the old journey (weight %v)", w)
	}
}

// Path state accumulates along a route and forks rather than being shared.
func TestJSStateAccumulatesAndForks(t *testing.T) {
	src := `
function weight(t) {
  var lefts = t.state.lefts || 0;
  if (t.turn_deg < -45) lefts++;
  t.state.lefts = lefts;
  t.state.last_turn_deg = t.turn_deg;
  return (t.turn_deg < -45 && lefts > 2) ? 50 : 1;
}`
	fn, err := NewJSCost(src)
	if err != nil {
		t.Fatal(err)
	}
	state := State{}
	var weight float64
	// The budget is two left turns; the third is the one that costs.
	for i := 0; i < 2; i++ {
		if weight, state = fn(Traversal{TurnDeg: -90, Name: "Left Street", State: state}); weight != 1 {
			t.Fatalf("left turn %d weighted %v, want 1", i+1, weight)
		}
	}
	if weight, state = fn(Traversal{TurnDeg: -90, Name: "Left Street", State: state}); weight != 50 {
		t.Fatalf("third left turn weighted %v, want 50", weight)
	}
	if state.Get("lefts") != 3 || state["last_turn_deg"] != -90 {
		t.Fatalf("state = %v", state)
	}
	// A right turn is free and still advances the counter's neighbour state.
	if w, next := fn(Traversal{TurnDeg: 90, Name: "Right Street", State: state}); w != 1 || next.Get("lefts") != 3 {
		t.Fatalf("right turn: weight=%v state=%v", w, next)
	}
	// Forking: mutating a clone must not touch the original.
	clone := state.Clone()
	clone["lefts"] = 99
	if state.Get("lefts") != 3 {
		t.Fatalf("clone leaked into the original: %v", state)
	}
}

func TestJSCostRejectsBadScripts(t *testing.T) {
	for _, src := range []string{"", "var x = 1", "function weight(t) { return", "function notWeight(t) { return 1 }"} {
		if _, err := NewJSCost(src); err == nil {
			t.Errorf("accepted script %q", src)
		}
	}
	// A function that throws on the warm-up call is rejected too.
	if _, err := NewJSCost(`function weight(t) { throw new Error("no") }`); err == nil {
		t.Error("accepted a throwing script")
	}
	// Non-numeric return.
	if _, err := NewJSCost(`function weight(t) { return "fast" }`); err == nil {
		t.Error("accepted a non-numeric weight")
	}
}

func TestCostCacheCallsOncePerEdge(t *testing.T) {
	calls := 0
	cache := newCostCache(func(t Traversal) (float64, State) { calls++; return 2, t.State })
	e := halfEdge{seg: 7}
	for i := 0; i < 5; i++ {
		if got, _ := cache.weight(3, 0, e, Traversal{State: State{}}); got != 2 {
			t.Fatalf("weight = %v", got)
		}
	}
	if calls != 1 {
		t.Fatalf("script ran %d times for one edge", calls)
	}
	cache.weight(4, 0, e, Traversal{State: State{}})
	if calls != 2 {
		t.Fatalf("a different entry node should be a new call (calls=%d)", calls)
	}
	// A new state version at the same node must not reuse the old answer.
	cache.weight(3, 1, e, Traversal{State: State{}})
	if calls != 3 {
		t.Fatalf("a new state version should be a new call (calls=%d)", calls)
	}
}

func TestCostCacheSanitises(t *testing.T) {
	e := halfEdge{seg: 1}
	neg := newCostCache(func(t Traversal) (float64, State) { return -3, t.State })
	if got, _ := neg.weight(0, 0, e, Traversal{State: State{}}); got != 1 {
		t.Fatalf("negative weight became %v, want 1", got)
	}
	big := newCostCache(func(t Traversal) (float64, State) { return 1e9, t.State })
	if got, _ := big.weight(0, 0, e, Traversal{State: State{}}); got != 1000 {
		t.Fatalf("huge weight became %v, want 1000", got)
	}
}

func TestTurnDegrees(t *testing.T) {
	cases := []struct{ from, to, want float64 }{
		{0, 90, 90},   // north then east: a right turn
		{0, 270, -90}, // north then west: a left turn
		{0, 350, -10}, // slight left
		{90, 90, 0},   // straight
		{350, 10, 20}, // wraparound, a right turn
	}
	for _, c := range cases {
		if got := turnDegrees(c.from, c.to); got != c.want {
			t.Errorf("turnDegrees(%v,%v) = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}
