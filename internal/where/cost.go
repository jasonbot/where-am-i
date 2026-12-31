package where

import (
	"fmt"
	"math"
)

// A pluggable traversal cost. The default is time: metres divided by the mode's
// speed. A script can multiply that per edge, which is how a user expresses
// "avoid downtown", "no left turns", "prefer protected bike lanes" or the UPS
// rule — none of which belong in the router's own code.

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
}

// CostFunc returns a multiplier on an edge's travel time.
type CostFunc func(Traversal) float64

// costCache memoises a CostFunc per (previous edge, edge) pair, because A*
// relaxes the same traversal many times and a script call is not free.
type costCache struct {
	fn    CostFunc
	seen  map[uint64]float64
	calls int
}

func newCostCache(fn CostFunc) *costCache {
	if fn == nil {
		return nil
	}
	return &costCache{fn: fn, seen: map[uint64]float64{}}
}

func (c *costCache) weight(prevSeg, seg int, t Traversal) float64 {
	if c == nil {
		return 1
	}
	key := uint64(uint32(prevSeg+1))<<32 | uint64(uint32(seg+1))
	if w, ok := c.seen[key]; ok {
		return w
	}
	w := c.fn(t)
	c.calls++
	if math.IsNaN(w) || w < 0 {
		w = 1
	}
	if w > 1000 {
		w = 1000 // a script returning a huge number should slow, not refuse
	}
	c.seen[key] = w
	return w
}

// CheckCostFunc runs a cost function over a sample traversal and rejects the
// obvious mistakes before a route is attempted.
func CheckCostFunc(fn CostFunc) error {
	if fn == nil {
		return nil
	}
	got := fn(Traversal{Metres: 100, Seconds: 20, Class: "residential", Name: "Test Street"})
	if math.IsNaN(got) || got < 0 {
		return fmt.Errorf("where: the weight function returned %v; it must return a non-negative multiplier", got)
	}
	return nil
}
