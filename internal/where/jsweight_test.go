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
		if got := fn(Traversal{TurnDeg: c.turn, State: State{}}); got.Weight != c.want {
			t.Errorf("turn %.0f weighted %v, want %v", c.turn, got.Weight, c.want)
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
		got = append(got, fn(Traversal{State: State{}}).Weight)
	}
	if got[0] != 1 || got[3] != 5 {
		t.Fatalf("journey counter did not persist: %v", got)
	}
	// A new route gets a new journey.
	fn2, err := prog.NewWeigher()
	if err != nil {
		t.Fatal(err)
	}
	if w := fn2(Traversal{State: State{}}).Weight; w != 1 {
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
	// The budget is two left turns; the third is the one that costs.
	for i := 0; i < 2; i++ {
		got := fn(Traversal{TurnDeg: -90, Name: "Left Street", State: state})
		if got.Weight != 1 {
			t.Fatalf("left turn %d weighted %v, want 1", i+1, got.Weight)
		}
		state = got.Next
	}
	third := fn(Traversal{TurnDeg: -90, Name: "Left Street", State: state})
	if third.Weight != 50 {
		t.Fatalf("third left turn weighted %v, want 50", third.Weight)
	}
	state = third.Next
	if state.Get("lefts") != 3 || state["last_turn_deg"] != -90 {
		t.Fatalf("state = %v", state)
	}
	// A right turn is free and still advances the counter's neighbour state.
	if got := fn(Traversal{TurnDeg: 90, Name: "Right Street", State: state}); got.Weight != 1 || got.Next.Get("lefts") != 3 {
		t.Fatalf("right turn: weight=%v state=%v", got.Weight, got.Next)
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
	cache := newCostCache(func(t Traversal) Cost { calls++; return Cost{Weight: 2, Next: t.State} })
	e := halfEdge{seg: 7}
	for i := 0; i < 5; i++ {
		if got := cache.weight(3, 0, e, Traversal{State: State{}}); got.weight != 2 {
			t.Fatalf("weight = %v", got.weight)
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
	neg := newCostCache(func(t Traversal) Cost { return Cost{Weight: -3, Next: t.State} })
	if got := neg.weight(0, 0, e, Traversal{State: State{}}); got.weight != 1 {
		t.Fatalf("negative weight became %v, want 1", got.weight)
	}
	big := newCostCache(func(t Traversal) Cost { return Cost{Weight: 1e9, Next: t.State} })
	if got := big.weight(0, 0, e, Traversal{State: State{}}); got.weight != 1000 {
		t.Fatalf("huge weight became %v, want 1000", got.weight)
	}
	// A negative travel time is "no override", and a missing next state falls
	// back to the arriving one.
	odd := newCostCache(func(t Traversal) Cost { return Cost{Weight: 1, Seconds: -5} })
	if got := odd.weight(0, 0, e, Traversal{State: State{"a": 1}}); got.secs != 0 || got.next.Get("a") != 1 {
		t.Fatalf("negative seconds became %v (state %v)", got.secs, got.next)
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
