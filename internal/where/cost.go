package where

import (
	"fmt"
	"math"
	"time"
)

// A pluggable traversal cost. The default is time: metres divided by the mode's
// speed. A script can multiply that per edge, which is how a user expresses
// "avoid downtown", "no left turns", "prefer protected bike lanes" or the UPS
// rule — none of which belong in the router's own code. It can also replace the
// edge's travel time outright, which is how a rule says "this stretch takes me
// three minutes at 5 pm" and so pushes the journey's clock along with it.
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
	// At is the wall clock at which the journey reaches this edge, and Elapsed
	// the seconds since the journey started. Both are zero when the caller gave
	// no start time, so a time-aware rule should guard on At being set.
	At      time.Time `json:"at,omitempty"`
	Elapsed float64   `json:"elapsed"`
	// State is the path state arriving at this edge, already forked.
	State State `json:"-"`
}

// Cost is what a cost function returns for one traversal.
//
// Weight multiplies the edge's travel time to give the cost the search
// minimises; 1 leaves it alone, 2 makes the edge twice as unattractive. Seconds,
// when positive, replaces the edge's own travel time: the journey's clock
// advances by that much, and the cost becomes Seconds x Weight. That is the
// "this segment will take me 90 seconds right now" case.
type Cost struct {
	Weight  float64 `json:"weight"`
	Seconds float64 `json:"seconds,omitempty"`
	// Next is the path state to carry into the edge's far end.
	Next State `json:"-"`
}

// travel splits a cost into the seconds the journey clock advances and the
// costed seconds the search charges, given the edge's default travel time.
func (c Cost) travel(def float64) (seconds, costed float64) {
	seconds = def
	if c.Seconds > 0 {
		seconds = c.Seconds
	}
	return seconds, seconds * c.weight()
}

// weight normalises the multiplier: a script returning a negative or NaN weight
// means "no opinion", and a huge one should discourage rather than refuse.
func (c Cost) weight() float64 {
	w := c.Weight
	if math.IsNaN(w) || w < 0 {
		return 1
	}
	if w > 1000 {
		return 1000
	}
	return w
}

// CostFunc returns what one edge traversal costs, plus the state the path would
// carry into the edge's far end.
type CostFunc func(t Traversal) Cost

// PlainCost adapts a stateless multiplier into a CostFunc.
func PlainCost(fn func(Traversal) float64) CostFunc {
	if fn == nil {
		return nil
	}
	return func(t Traversal) Cost {
		return Cost{Weight: fn(t), Next: t.State}
	}
}

// PlainCostSeconds adapts a stateless function that returns both a multiplier
// and a travel time in seconds (0 for "use the edge's own").
func PlainCostSeconds(fn func(Traversal) (weight, seconds float64)) CostFunc {
	if fn == nil {
		return nil
	}
	return func(t Traversal) Cost {
		w, secs := fn(t)
		return Cost{Weight: w, Seconds: secs, Next: t.State}
	}
}

// costCache memoises a CostFunc per (entry node, state version, edge), because a
// script call is not free and A* relaxes the same traversal many times. The
// version bumps whenever a node's best path changes, so a cached answer is never
// reused with a different path state or a different clock.
type costCache struct {
	fn    CostFunc
	seen  map[uint64]costEntry
	calls int
}

type costEntry struct {
	weight float64
	secs   float64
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
func (c *costCache) weight(node int, version uint32, e halfEdge, t Traversal) costEntry {
	if c == nil {
		return costEntry{weight: 1}
	}
	key := uint64(uint32(node))<<40 | uint64(version)<<16 | uint64(uint16(e.seg))
	if got, ok := c.seen[key]; ok {
		return got
	}
	got := c.fn(t)
	entry := costEntry{weight: got.weight(), secs: got.Seconds, next: got.Next}
	if entry.secs < 0 || math.IsNaN(entry.secs) {
		entry.secs = 0
	}
	if entry.next == nil {
		entry.next = t.State
	}
	c.calls++
	c.seen[key] = entry
	return entry
}

// CheckCostFunc runs a cost function over a sample traversal and rejects the
// obvious mistakes before a route is attempted.
func CheckCostFunc(fn CostFunc) error {
	if fn == nil {
		return nil
	}
	got := fn(Traversal{Metres: 100, Seconds: 20, Class: "residential", Name: "Test Street", State: State{}})
	if math.IsNaN(got.Weight) || got.Weight < 0 {
		return fmt.Errorf("where: the weight function returned %v; it must return a non-negative multiplier", got.Weight)
	}
	if math.IsNaN(got.Seconds) || got.Seconds < 0 {
		return fmt.Errorf("where: the weight function returned a travel time of %v seconds; it must not be negative", got.Seconds)
	}
	return nil
}
