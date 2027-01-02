package where

import (
	"fmt"
	"strings"
	"sync"

	"github.com/dop251/goja"
)

// A JavaScript cost function, run in goja (pure Go, no cgo). The script defines
// a global function `weight(t)` that returns a multiplier on an edge's travel
// time:
//
//	function weight(t) {
//	  if (t.turn_deg < -45) return 10;          // no left turns
//	  if (t.class === "footway") return 3;      // keep off sidewalks
//	  if (t.name.match(/State Street/i)) return 2;
//	  return 1;
//	}
//
// It may instead return an object carrying both numbers:
//
//	function weight(t) {
//	  if (t.name.match(/Main Street/i) && t.at && t.at.getHours() >= 16) {
//	    return {weight: 3, seconds: t.metres / 2};  // rush hour crawl
//	  }
//	  return {weight: 1};
//	}
//
// t carries metres, seconds, class, name, from/to lon-lat, the previous edge's
// class and name, turn_deg (signed, positive right), and the journey's clock:
// t.at (a Date, null without a start time), t.at_unix (epoch seconds) and
// t.elapsed (seconds since the start). Returning a weight of 0 makes an edge
// free, which is almost never what anyone means; a large one (up to 1000)
// discourages it. A positive `seconds` replaces the edge's travel time, so the
// journey's clock advances by it.
//
// Two kinds of memory, because a route is a search and a journey at once:
//
//   - `journey` is a plain object created fresh for each route. It persists
//     across every weight() call in that run: totals, caches, "have I seen this
//     street". Anything JavaScript can hold fits.
//   - `t.state` is per *path*. A* explores many partial paths, so a single
//     running total would let one branch's left turns leak into another; each
//     search node carries its own state, forked from its predecessor. Numbers
//     only, because the router stores the winning path's state as it goes.
type jsWeigher struct {
	mu       sync.Mutex
	vm       *goja.Runtime
	fn       goja.Callable
	journey  *goja.Object
	dateCtor goja.Constructor // the built-in Date, for t.at
	err      error
}

// JSProgram is a compiled weight script, ready to make one weigher per route.
type JSProgram struct {
	prog *goja.Program
}

// CompileJS parses a script once. Each route needs its own weigher, because the
// VM (and the journey state living in it) belongs to one route.
func CompileJS(source string) (*JSProgram, error) {
	if strings.TrimSpace(source) == "" {
		return nil, fmt.Errorf("where: empty weight script")
	}
	prog, err := goja.Compile("weight.js", source, false)
	if err != nil {
		return nil, fmt.Errorf("where: weight script: %w", err)
	}
	return &JSProgram{prog: prog}, nil
}

// NewWeigher builds the per-route cost function, with a fresh `journey` object.
func (p *JSProgram) NewWeigher() (CostFunc, error) {
	vm := goja.New()
	// journey is this route's own notebook: it persists across every weight()
	// call in the run, which is where totals and caches belong. Per-path memory
	// belongs in t.state instead.
	journey := vm.NewObject()
	if err := vm.Set("journey", journey); err != nil {
		return nil, err
	}
	if _, err := vm.RunProgram(p.prog); err != nil {
		return nil, fmt.Errorf("where: weight script: %w", err)
	}
	obj := vm.Get("weight")
	if obj == nil {
		return nil, fmt.Errorf("where: the script must define function weight(t)")
	}
	fn, ok := goja.AssertFunction(obj)
	if !ok {
		return nil, fmt.Errorf("where: weight is not a function")
	}
	dateCtor, ok := goja.AssertConstructor(vm.Get("Date"))
	if !ok {
		return nil, fmt.Errorf("where: the script removed the built-in Date")
	}
	w := &jsWeigher{vm: vm, fn: fn, journey: journey, dateCtor: dateCtor}
	// One warm-up call, so a broken function fails here and not mid-route.
	if _, err := w.call(Traversal{Metres: 1, Seconds: 1, Class: "residential", State: State{}}); err != nil {
		return nil, err
	}
	w.journey.Set("calls", 0) // do not count the warm-up
	return w.weight, nil
}

// NewJSCost is CompileJS + NewWeigher, for one route.
func NewJSCost(source string) (CostFunc, error) {
	p, err := CompileJS(source)
	if err != nil {
		return nil, err
	}
	return p.NewWeigher()
}

// call runs weight(t) once.
func (w *jsWeigher) call(t Traversal) (Cost, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return Cost{}, w.err
	}
	stateObj := w.vm.NewObject()
	for k, v := range t.State {
		_ = stateObj.Set(k, v)
	}
	arg := map[string]any{
		"metres": t.Metres, "seconds": t.Seconds,
		"class": t.Class, "name": t.Name,
		"from":       []float64{t.From[0], t.From[1]},
		"to":         []float64{t.To[0], t.To[1]},
		"prev_class": t.PrevClass, "prev_name": t.PrevName,
		"turn_deg": t.TurnDeg,
		"elapsed":  t.Elapsed,
		"state":    stateObj,
	}
	// t.at is a Date the script can read, or null when no start time was given.
	// A Go time.Time would arrive as an opaque object without Date's methods, so
	// build a real one from the epoch milliseconds.
	at := goja.Null()
	if !t.At.IsZero() {
		ms := float64(t.At.UnixNano()) / 1e6
		d, derr := w.dateCtor(nil, w.vm.ToValue(ms))
		if derr != nil {
			w.err = fmt.Errorf("where: weight script: %w", derr)
			return Cost{}, w.err
		}
		at = d
		arg["at_unix"] = float64(t.At.UnixNano()) / 1e9
	}
	arg["at"] = at
	v, err := w.fn(goja.Undefined(), w.vm.ToValue(arg))
	if err != nil {
		w.err = fmt.Errorf("where: weight script: %w", err)
		return Cost{}, w.err
	}
	cost, err := exportCost(v)
	if err != nil {
		w.err = fmt.Errorf("where: %w", err)
		return Cost{}, w.err
	}
	// Export whatever the script left in t.state: that becomes the path state at
	// the far end of this edge.
	next := State{}
	for _, k := range stateObj.Keys() {
		val := stateObj.Get(k)
		if num, ok := val.Export().(float64); ok {
			next[k] = num
			continue
		}
		if i, ok := val.Export().(int64); ok {
			next[k] = float64(i)
		}
	}
	cost.Next = next
	return cost, nil
}

// exportCost reads weight(t)'s return value: a bare number is the multiplier,
// an object may carry both the multiplier and a travel time.
func exportCost(v goja.Value) (Cost, error) {
	switch x := v.Export().(type) {
	case float64:
		return Cost{Weight: x}, nil
	case int64:
		return Cost{Weight: float64(x)}, nil
	case int:
		return Cost{Weight: float64(x)}, nil
	case map[string]any:
		c := Cost{Weight: 1}
		if wv, ok := x["weight"]; ok {
			f, ok := asFloat(wv)
			if !ok {
				return Cost{}, fmt.Errorf("weight script: weight %v is not a number", wv)
			}
			c.Weight = f
		}
		if sv, ok := x["seconds"]; ok {
			f, ok := asFloat(sv)
			if !ok {
				return Cost{}, fmt.Errorf("weight script: seconds %v is not a number", sv)
			}
			c.Seconds = f
		}
		return c, nil
	}
	return Cost{}, fmt.Errorf("weight returned %T, want a number or {weight, seconds}", v.Export())
}

// asFloat reads a number out of an exported JavaScript value.
func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}

func (w *jsWeigher) weight(t Traversal) Cost {
	c, err := w.call(t)
	if err != nil {
		return Cost{Weight: 1, Next: t.State}
	}
	return c
}
