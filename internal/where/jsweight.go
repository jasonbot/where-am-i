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
// t carries metres, seconds, class, name, from/to lon-lat, the previous edge's
// class and name, and turn_deg (signed, positive right). Returning 0 makes an
// edge free, which is almost never what anyone means; returning a large number
// (up to 1000) discourages it.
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
	mu      sync.Mutex
	vm      *goja.Runtime
	fn      goja.Callable
	journey *goja.Object
	err     error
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
	w := &jsWeigher{vm: vm, fn: fn, journey: journey}
	// One warm-up call, so a broken function fails here and not mid-route.
	if _, _, err := w.call(Traversal{Metres: 1, Seconds: 1, Class: "residential", State: State{}}); err != nil {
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
func (w *jsWeigher) call(t Traversal) (float64, State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, nil, w.err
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
		"state":    stateObj,
	}
	v, err := w.fn(goja.Undefined(), w.vm.ToValue(arg))
	if err != nil {
		w.err = fmt.Errorf("where: weight script: %w", err)
		return 0, nil, w.err
	}
	f, ok := v.Export().(float64)
	if !ok {
		if i, isInt := v.Export().(int64); isInt {
			f = float64(i)
		} else {
			w.err = fmt.Errorf("where: weight returned %T, want a number", v.Export())
			return 0, nil, w.err
		}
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
	return f, next, nil
}

func (w *jsWeigher) weight(t Traversal) (float64, State) {
	v, next, err := w.call(t)
	if err != nil {
		return 1, t.State
	}
	return v, next
}
