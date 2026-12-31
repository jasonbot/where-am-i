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
	if got := fn(Traversal{TurnDeg: -90}); got != 20 {
		t.Fatalf("left turn weighted %v, want 20", got)
	}
	if got := fn(Traversal{TurnDeg: 90}); got != 1 {
		t.Fatalf("right turn weighted %v, want 1", got)
	}
	if got := fn(Traversal{TurnDeg: -10}); got != 1 {
		t.Fatalf("slight left weighted %v, want 1", got)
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

func TestCostCacheCallsOncePerPair(t *testing.T) {
	calls := 0
	cache := newCostCache(func(Traversal) float64 { calls++; return 2 })
	for i := 0; i < 5; i++ {
		if got := cache.weight(3, 7, Traversal{}); got != 2 {
			t.Fatalf("weight = %v", got)
		}
	}
	if calls != 1 {
		t.Fatalf("script ran %d times for one edge pair", calls)
	}
	if cache.weight(4, 7, Traversal{}) != 2 || calls != 2 {
		t.Fatalf("a different previous edge should be a new call (calls=%d)", calls)
	}
}

func TestCostCacheSanitises(t *testing.T) {
	neg := newCostCache(func(Traversal) float64 { return -3 })
	if got := neg.weight(0, 1, Traversal{}); got != 1 {
		t.Fatalf("negative weight became %v, want 1", got)
	}
	big := newCostCache(func(Traversal) float64 { return 1e9 })
	if got := big.weight(0, 1, Traversal{}); got != 1000 {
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
