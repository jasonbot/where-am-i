package where

// A portal feed (see internal/transit/portal.go) is kept in the source tree, not
// in the catalog. These tests pin how a search treats it: it is found by its own
// bounding box and name, and it never duplicates a catalog entry.

import (
	"testing"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/transit"
)

func TestWithSyntheticSourcesFindsThePortalByPoint(t *testing.T) {
	inOakland := [2]float64{-122.27, 37.80}
	got := withSyntheticSources(nil, nil, transit.Query{Point: &inOakland})
	if len(got) != 1 || got[0].ID != "mdb-2455" {
		t.Fatalf("point search found %+v", got)
	}
	if got[0].BBox.XMin == 0 || got[0].PortalPage == "" {
		t.Fatalf("the entry lost its box or its portal: %+v", got[0])
	}

	// Portland is outside AC Transit's box, so nothing answers.
	away := [2]float64{-122.68, 45.52}
	if got := withSyntheticSources(nil, nil, transit.Query{Point: &away}); len(got) != 0 {
		t.Fatalf("a far point found %+v", got)
	}

	// A box that only overlaps the far side of the region still includes it.
	nearBox := &geo.Rect{XMin: -122.05, YMin: 37.9, XMax: -121.5, YMax: 38.5}
	if got := withSyntheticSources(nil, nil, transit.Query{BBox: nearBox}); len(got) != 1 {
		t.Fatalf("overlapping box found %+v", got)
	}
}

func TestWithSyntheticSourcesMatchesByName(t *testing.T) {
	if got := withSyntheticSources(nil, nil, transit.Query{Text: "ac transit"}); len(got) != 1 {
		t.Fatalf("name search found %+v", got)
	}
	// The provider's full legal name matches too, as it does in the catalog.
	if got := withSyntheticSources(nil, nil, transit.Query{Text: "contra costa"}); len(got) != 1 {
		t.Fatalf("provider search found %+v", got)
	}
	if got := withSyntheticSources(nil, nil, transit.Query{Text: "bart"}); len(got) != 0 {
		t.Fatalf("an unrelated name found %+v", got)
	}
}

func TestWithSyntheticSourcesNeverDuplicatesTheCatalog(t *testing.T) {
	// The catalog lists the same id, so its own entry is the answer, once.
	catalog := []transit.Source{{ID: "mdb-2455", Provider: "AC Transit"}}
	got := withSyntheticSources(catalog, catalog, transit.Query{})
	if len(got) != 1 || got[0].Provider != "AC Transit" {
		t.Fatalf("got %+v, want the catalog's own entry alone", got)
	}
}
