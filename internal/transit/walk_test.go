package transit

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// walkFunc is a WalkProvider made of a function, for tests that do not want a
// street network behind them.
type walkFunc func(lon, lat float64, maxSecs float64, stops []WalkStop) ([]WalkTime, bool)

func (f walkFunc) WalkTimes(lon, lat float64, maxSecs float64, stops []WalkStop) ([]WalkTime, bool) {
	return f(lon, lat, maxSecs, stops)
}

// nearA1 prices the walk to A1 (the origin's stop) at 300 s and the walk to A5
// (the destination's) at 120 s, and leaves every other stop out of reach. What
// it was asked about is recorded when seen is not nil.
func nearA1(seen *[]WalkStop) walkFunc {
	return pricedStops(seen, map[string]WalkTime{
		"-118.3000,34.0500": {Secs: 300, Metres: 350},
		"-118.2600,34.0500": {Secs: 120, Metres: 150},
	})
}

// pricedStops prices the walks to the named stops, keyed "lon,lat", and reports
// every other stop unreachable.
func pricedStops(seen *[]WalkStop, prices map[string]WalkTime) walkFunc {
	return func(lon, lat, maxSecs float64, stops []WalkStop) ([]WalkTime, bool) {
		if seen != nil {
			*seen = append(*seen, stops...)
		}
		out := make([]WalkTime, len(stops))
		for i, s := range stops {
			out[i].Secs = -1
			if w, ok := prices[fmt.Sprintf("%.4f,%.4f", s.Lon, s.Lat)]; ok {
				out[i] = w
			}
		}
		return out, true
	}
}

// TestPlanWalkIsochroneFindsAStopCrowFliesMisses: 380 m west of A1 is outside a
// 300 m crow-flies access range, but the walk provider reaches the stop inside
// the ten-minute isochrone, so the journey is found and the walk on it is the
// one the provider priced rather than the straight-line estimate.
func TestPlanWalkIsochroneFindsAStopCrowFliesMisses(t *testing.T) {
	f := routeFixture(t)
	var seen []WalkStop
	q := RouteQuery{
		From:         [2]float64{-118.3040, 34.0500}, // 380 m from A1
		To:           [2]float64{-118.2600, 34.0500},
		Start:        at(t, "2026-03-02T07:30:00-08:00"),
		MaxTransfers: 2,
		AccessM:      300,
		Walk:         nearA1(&seen),
	}
	j, err := f.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	if !j.Found || j.Rides != 1 {
		t.Fatalf("isochrone access: found %v rides %d (%s)", j.Found, j.Rides, j.Note)
	}
	// The 08:00 bus reaches A5 at 08:20 and the provider's two minutes on foot
	// finish the journey at 08:22.
	if got := j.Arrive.Format("15:04"); got != "08:22" {
		t.Fatalf("arrive %s, want 08:22, the 08:00 bus plus the walk", got)
	}
	if j.AccessSource != WalkSourceGraph {
		t.Fatalf("access source = %q, want %q", j.AccessSource, WalkSourceGraph)
	}
	if j.EgressSource != WalkSourceGraph {
		t.Fatalf("egress source = %q, want %q", j.EgressSource, WalkSourceGraph)
	}
	// The walk to the stop is the provider's 300 s over 350 m, not 380 m at the
	// assumed pace, which would be about 425 s.
	if got := j.Legs[0].Seconds; got != 300 {
		t.Fatalf("access leg = %d s, want the provider's 300", got)
	}
	if got := j.Legs[0].Metres; got != 350 {
		t.Fatalf("access leg = %.0f m, want the provider's 350", got)
	}
	// The candidates are the stops the isochrone could possibly reach, so the
	// one it priced must be among them.
	if len(seen) == 0 {
		t.Fatal("the walk provider was asked about no stops")
	}

	// The control: the same query without a provider keeps to 300 m as the crow
	// flies and finds no stop at all.
	q.Walk = nil
	none, err := f.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	if none.Found || len(none.Legs) != 0 {
		t.Fatalf("without the isochrone: found %v with %d legs, want no route", none.Found, len(none.Legs))
	}
}

// TestPlanWalkIsochroneFallsBackToCrowFlies: a provider that reaches no stop
// leaves the search its crow-flies range, so an answer that always worked still
// works — and the journey says it was measured that way.
func TestPlanWalkIsochroneFallsBackToCrowFlies(t *testing.T) {
	f := routeFixture(t)
	nothing := walkFunc(func(lon, lat, maxSecs float64, stops []WalkStop) ([]WalkTime, bool) {
		out := make([]WalkTime, len(stops))
		for i := range out {
			out[i].Secs = -1
		}
		return out, true
	})
	for name, provider := range map[string]WalkProvider{
		"reaches nothing": nothing,
		"cannot answer": walkFunc(func(lon, lat, maxSecs float64, stops []WalkStop) ([]WalkTime, bool) {
			return make([]WalkTime, len(stops)), false
		}),
	} {
		q := RouteQuery{
			From:         [2]float64{-118.3040, 34.0500}, // 380 m from A1
			To:           [2]float64{-118.2600, 34.0500},
			Start:        at(t, "2026-03-02T07:30:00-08:00"),
			MaxTransfers: 2,
			Walk:         provider,
		}
		j, err := f.Plan(q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !j.Found {
			t.Fatalf("%s: no journey (%s)", name, j.Note)
		}
		if j.AccessSource != WalkSourceCrow {
			t.Fatalf("%s: access source = %q, want %q", name, j.AccessSource, WalkSourceCrow)
		}
	}
}

// TestPlanWalkIsochroneBudgetIsRespected: a stop the provider reaches only past
// the access isochrone is not a stop the journey boards at.
func TestPlanWalkIsochroneBudgetIsRespected(t *testing.T) {
	f := routeFixture(t)
	far := walkFunc(func(lon, lat, maxSecs float64, stops []WalkStop) ([]WalkTime, bool) {
		out := make([]WalkTime, len(stops))
		for i, s := range stops {
			out[i].Secs = -1
			if math.Abs(s.Lon+118.3000) < 1e-4 && math.Abs(s.Lat-34.0500) < 1e-4 {
				out[i] = WalkTime{Secs: maxSecs + 60, Metres: 350}
			}
		}
		return out, true
	})
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3125, 34.0500},
		To:           [2]float64{-118.2600, 34.0500},
		Start:        at(t, "2026-03-02T07:30:00-08:00"),
		MaxTransfers: 2,
		AccessM:      800,
		Walk:         far,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing the isochrone reached, and nothing inside 800 m as the crow
	// flies, so there is no journey — and it says so rather than boarding at a
	// stop 11 minutes away.
	if j.Found || len(j.Legs) != 0 {
		t.Fatalf("found %v with %d legs, want no route", j.Found, len(j.Legs))
	}
	if !strings.Contains(j.Note, "no route") && !strings.Contains(j.Note, "access walk") {
		t.Fatalf("note %q should say why there is no journey", j.Note)
	}
}

// TestPlanWithoutWalkProviderIsUnchanged: no provider is the crow-flies search
// the planner has always done.
func TestPlanWithoutWalkProviderIsUnchanged(t *testing.T) {
	f := routeFixture(t)
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2800, 34.0500},
		Start:        at(t, "2026-03-02T07:55:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !j.Found || j.Rides != 1 {
		t.Fatalf("journey = found %v rides %d", j.Found, j.Rides)
	}
	if j.AccessSource != WalkSourceCrow || j.EgressSource != WalkSourceCrow {
		t.Fatalf("sources = %q, %q, want crow-flies", j.AccessSource, j.EgressSource)
	}
}
