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
type jsWeigher struct {
	mu  sync.Mutex
	vm  *goja.Runtime
	fn  goja.Callable
	err error
}

// NewJSCost compiles a script and returns a CostFunc backed by it.
func NewJSCost(source string) (CostFunc, error) {
	if strings.TrimSpace(source) == "" {
		return nil, fmt.Errorf("where: empty weight script")
	}
	vm := goja.New()
	// A runaway script should not hang the router.
	if _, err := vm.RunString(source); err != nil {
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
	w := &jsWeigher{vm: vm, fn: fn}
	// One warm-up call, so a broken function fails here and not mid-route.
	if _, err := w.call(Traversal{Metres: 1, Seconds: 1, Class: "residential"}); err != nil {
		return nil, err
	}
	return w.weight, nil
}

// call runs weight(t) once.
func (w *jsWeigher) call(t Traversal) (float64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	arg := map[string]any{
		"metres": t.Metres, "seconds": t.Seconds,
		"class": t.Class, "name": t.Name,
		"from":       []float64{t.From[0], t.From[1]},
		"to":         []float64{t.To[0], t.To[1]},
		"prev_class": t.PrevClass, "prev_name": t.PrevName,
		"turn_deg": t.TurnDeg,
	}
	v, err := w.fn(goja.Undefined(), w.vm.ToValue(arg))
	if err != nil {
		w.err = fmt.Errorf("where: weight script: %w", err)
		return 0, w.err
	}
	f, ok := v.Export().(float64)
	if !ok {
		if i, isInt := v.Export().(int64); isInt {
			return float64(i), nil
		}
		return 0, fmt.Errorf("where: weight returned %T, want a number", v.Export())
	}
	return f, nil
}

func (w *jsWeigher) weight(t Traversal) float64 {
	v, err := w.call(t)
	if err != nil {
		return 1
	}
	return v
}
