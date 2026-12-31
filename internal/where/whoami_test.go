package where

import (
	"testing"

	"github.com/jscheier/where-am-i/internal/api"
)

func TestAssemblePutsContainmentFirstAndLabelsFinest(t *testing.T) {
	pts := []div{
		{subtype: "neighborhood", name: "Chinatown", distance: 274.7},
		{subtype: "locality", name: "Portland", distance: 364.6},
		{subtype: "microhood", name: "Ankeny Square", distance: 179.5},
	}
	contained := []div{
		{subtype: "country", name: "United States", in: true},
		{subtype: "region", name: "Oregon", in: true},
		{subtype: "locality", name: "Portland", in: true},
		{subtype: "macrohood", name: "Old Town", in: true},
	}
	res := assemble(pts, contained, 5000, nil)

	if res.Country != "United States" {
		t.Fatalf("country = %q", res.Country)
	}
	// Country first, and the contained locality beats the 365 m point.
	var order []string
	for _, d := range res.Divisions {
		order = append(order, d.Subtype)
	}
	want := []string{"country", "region", "locality", "macrohood", "neighborhood", "microhood"}
	if len(order) != len(want) {
		t.Fatalf("chain = %v", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("chain = %v, want %v", order, want)
		}
	}
	if !res.Divisions[2].Contains || res.Divisions[2].DistanceM != 0 {
		t.Fatalf("contained locality = %+v", res.Divisions[2])
	}
	if res.Divisions[4].Contains {
		t.Fatal("Chinatown was reported as containing the fix")
	}
	// The label names only what the fix is inside, finest first.
	if want := "Old Town, Portland, Oregon, United States"; res.Label != want {
		t.Fatalf("label = %q, want %q", res.Label, want)
	}
	// Nearby is the near half of the chain: Chinatown and Ankeny Square. Portland
	// and Old Town are contained, so they are not "nearby".
	if len(res.Nearby) != 2 {
		t.Fatalf("nearby = %d (%+v)", len(res.Nearby), res.Nearby)
	}
	if res.Nearby[0].Name != "Ankeny Square" {
		t.Fatalf("nearby[0] = %+v", res.Nearby[0])
	}
}

func TestAssembleWithoutPolygons(t *testing.T) {
	pts := []div{
		{subtype: "locality", name: "Portland", distance: 364.6},
		{subtype: "neighborhood", name: "Chinatown", distance: 274.7},
	}
	res := assemble(pts, nil, 5000, nil)
	if res.Label != "Chinatown, Portland" {
		t.Fatalf("label = %q", res.Label)
	}
	var _ = api.Division{}
}
