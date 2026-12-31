package where

import (
	"fmt"
	"math"
)

// A pluggable traversal cost. The default is time: metres divided by the mode's
// speed. A script can multiply that per edge, which is how a user expresses
// "avoid downtown", "no left turns", "prefer protected bike lanes" or the UPS
// rule — none of which belong in the router's own code.
//
// State, and why it is per path. A* explores many partial paths at once, so a
// single running total would be wrong: the "number of left turns so far" of one
// branch must not leak into another. Each search node therefore carries its own
// State, forked from its predecessor, and a cost function returns the state its
// traversal would leave behind. A recommendation that loses (worse g) is
// discarded along with its state, so the winner's state is exactly its path's.

// State is a path-local key/value store handed to a cost function.
type State map[string]float64

// Clone forks a state, so a successor's mutations cannot reach back.
func (s State) Clone() State {
	if s == nil {
		return State{}
	}
	out := make(State, len(s)+1)
	for k, v := range s {
		out[k] = v
	}
	return out
}

// Get reads a key, defaulting to 0.
func (s State) Get(k string) float64 { return s[k] }

// Traversal is one candidate edge traversal, handed to a cost function.
type Traversal struct {
	Metres    float64    `json:"metres"`
	Seconds   float64    `json:"seconds"`
	Class     string     `json:"class"`
	Name      string     `json:"name"`
	From      [2]float64 `json:"from"` // lon, lat
	To        [2]float64 `json:"to"`
	PrevClass string     `json:"prev_class,omitempty"`
	PrevName  string     `json:"prev_name,omitempty"`
	// TurnDeg is the signed turn onto this edge in degrees, positive to the
	// right, 0 for "straight on or no previous edge".
	TurnDeg float64 `json:"turn_deg"`
	// State is the path state arriving at this edge, already forked.
	State State `json:"-"`
}

// CostFunc returns a multiplier on an edge's travel time, plus the state the
// path would carry into the edge's far end.
type CostFunc func(t Traversal) (weight float64, next State)

// PlainCost adapts a stateless function into a CostFunc.
func PlainCost(fn func(Traversal) float64) CostFunc {
	if fn == nil {
		return nil
	}
	return func(t Traversal) (float64, State) { return fn(t), t.State }
}

// costCache memoises a CostFunc per (entry node, state version, edge), because a
// script call is not free and A* relaxes the same traversal many times.
type costCache struct {
	fn    CostFunc
	seen  map[uint64]costEntry
	calls int
}

type costEntry struct {
	weight float64
	next   State
}

func newCostCache(fn CostFunc) *costCache {
	if fn == nil {
		return nil
	}
	return &costCache{fn: fn, seen: map[uint64]costEntry{}}
}

// weight evaluates one traversal, reusing the answer when the (node, version,
// edge) triple repeats.
func (c *costCache) weight(node int, version uint32, e halfEdge, t Traversal) (float64, State) {
	if c == nil {
		return 1, t.State
	}
	key := uint64(uint32(node))<<40 | uint64(version)<<16 | uint64(uint16(e.seg))
	if got, ok := c.seen[key]; ok {
		return got.weight, got.next
	}
	w, next := c.fn(t)
	c.calls++
	if math.IsNaN(w) || w < 0 {
		w = 1
	}
	if w > 1000 {
		w = 1000 // a script returning a huge number should discourage, not refuse
	}
	c.seen[key] = costEntry{weight: w, next: next}
	return w, next
}

// CheckCostFunc runs a cost function over a sample traversal and rejects the
// obvious mistakes before a route is attempted.
func CheckCostFunc(fn CostFunc) error {
	if fn == nil {
		return nil
	}
	got, _ := fn(Traversal{Metres: 100, Seconds: 20, Class: "residential", Name: "Test Street", State: State{}})
	if math.IsNaN(got) || got < 0 {
		return fmt.Errorf("where: the weight function returned %v; it must return a non-negative multiplier", got)
	}
	return nil
}
