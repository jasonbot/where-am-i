package taxonomy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonbot/where-am-i/internal/overture"
)

// fixture is a slice of the published taxonomy: two roots, a basic interior
// node, and leaves that are not basic.
const fixture = `{
 "version": "2026-10-21.0",
 "stats": {"categories": 6, "basicCategories": 4, "rootGroups": 2, "maxDepth": 3, "totalPlaces": 1000},
 "tree": [
  {"name":"food_and_drink","displayName":"Food and Drink","isBasic":true,"count":10,"totalCount":900,
   "children":[
    {"name":"bar","displayName":"Bar","isBasic":true,"totalCount":400,
     "children":[
      {"name":"dive_bar","displayName":"Dive Bar","basicCategory":"bar","count":7,"totalCount":7}
     ]},
    {"name":"restaurant","displayName":"Restaurant","isBasic":true,"count":100,"totalCount":500,
     "children":[
      {"name":"barbecue_restaurant","displayName":"Barbecue Restaurant","basicCategory":"restaurant","count":3,"totalCount":3}
     ]}
   ]},
  {"name":"lodging","displayName":"Lodging","isBasic":true,"count":50,"totalCount":100}
 ]}`

func mustParse(t *testing.T) *Index {
	t.Helper()
	idx, err := Parse([]byte(fixture))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return idx
}

func TestParseTree(t *testing.T) {
	idx := mustParse(t)
	if idx.Len() != 6 {
		t.Fatalf("len = %d, want 6", idx.Len())
	}
	if got := idx.Roots(); len(got) != 2 || got[0] != "food_and_drink" {
		t.Fatalf("roots = %v", got)
	}
	n := idx.Get("barbecue_restaurant")
	if n == nil {
		t.Fatal("barbecue_restaurant not found")
	}
	if want := []string{"food_and_drink", "restaurant", "barbecue_restaurant"}; len(n.Path) != 3 || n.Path[2] != want[2] {
		t.Fatalf("path = %v, want %v", n.Path, want)
	}
	if n.Depth != 2 || n.IsBasic || n.Basic != "restaurant" {
		t.Fatalf("node = %+v", n)
	}
	if bar := idx.Get("Bar"); bar == nil || !bar.IsBasic {
		t.Fatal("Get should fold case")
	}
	if idx.Get("dive_bar") == nil || idx.Get("dive bar") == nil {
		t.Fatal("Get should fold separators")
	}
	if idx.Get("bbq") != nil {
		t.Fatal("bbq is not a category")
	}
}

func TestParseRejectsBadStats(t *testing.T) {
	bad := `{"stats":{"categories":99},"tree":[{"name":"a"}]}`
	if _, err := Parse([]byte(bad)); err == nil {
		t.Fatal("want an error when the stats and the tree disagree")
	}
	if _, err := Parse([]byte(`{}`)); err == nil {
		t.Fatal("want an error on an empty document")
	}
}

func TestSearchTiers(t *testing.T) {
	idx := mustParse(t)
	got, err := idx.Search(SearchOpts{Query: "dive"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "dive_bar" {
		t.Fatalf("dive = %v", names(got))
	}
	// An exact name beats a substring: "bar" is a category, dive_bar is not it.
	got, _ = idx.Search(SearchOpts{Query: "bar"})
	if got[0].Name != "bar" {
		t.Fatalf("bar ranked %v", names(got))
	}
	// Display names are searchable too.
	got, _ = idx.Search(SearchOpts{Query: "barbecue"})
	if len(got) != 1 || got[0].Name != "barbecue_restaurant" {
		t.Fatalf("barbecue = %v", names(got))
	}
}

func TestSearchWildcard(t *testing.T) {
	idx := mustParse(t)
	for _, term := range []string{"dive*", "*bar", "*_restaurant", "*e_b*"} {
		got, err := idx.Search(SearchOpts{Query: term})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Fatalf("%q matched nothing", term)
		}
	}
	// Anchoring: "bar*" cannot match dive_bar, which does not start with bar.
	got, _ := idx.Search(SearchOpts{Query: "bar*"})
	for _, n := range got {
		if n.Name == "dive_bar" {
			t.Fatal("bar* should be anchored at the start")
		}
	}
}

func TestMatch(t *testing.T) {
	cases := []struct {
		term, name string
		want       bool
	}{
		{"dive_bar", "dive_bar", true},
		{"Dive Bar", "dive_bar", true},
		{"dive", "dive_bar", false}, // no wildcard, no substring
		{"dive*", "dive_bar", true},
		{"*bar", "dive_bar", true},
		{"bar*", "dive_bar", false},
		{"d*b*r", "dive_bar", true},
		{"d*zzz*bar", "dive_bar", false},
		{"", "dive_bar", false},
	}
	for _, c := range cases {
		if got := Match(c.term, c.name); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.term, c.name, got, c.want)
		}
	}
}

func TestSearchBrowse(t *testing.T) {
	idx := mustParse(t)
	// No query, no parent: the roots.
	got, _ := idx.Search(SearchOpts{})
	if len(got) != 2 {
		t.Fatalf("roots = %v", names(got))
	}
	// Children of a node.
	got, _ = idx.Search(SearchOpts{Parent: "food_and_drink"})
	if len(got) != 2 {
		t.Fatalf("children = %v", names(got))
	}
	// Basic only.
	got, _ = idx.Search(SearchOpts{Parent: "food_and_drink", Basic: true})
	if len(got) != 2 || !got[0].IsBasic {
		t.Fatalf("basic = %v", names(got))
	}
	if _, err := idx.Search(SearchOpts{Parent: "nope"}); err == nil {
		t.Fatal("unknown parent should error")
	}
}

func TestSuggest(t *testing.T) {
	idx := mustParse(t)
	got := idx.Suggest("divebr", 3)
	if len(got) == 0 || got[0] != "dive_bar" {
		t.Fatalf("suggest divebr = %v", got)
	}
	if got := idx.Suggest("zzzzzz", 3); len(got) != 0 {
		t.Fatalf("suggest zzzzzz = %v", got)
	}
}

func TestMissing(t *testing.T) {
	idx := mustParse(t)
	got := idx.Missing([]string{"dive_bar", "divebr", " Bar ", "bbq"})
	if len(got) != 2 || got[0] != "divebr" || got[1] != "bbq" {
		t.Fatalf("missing = %v", got)
	}
}

// TestCacheStoresThenReuses proves the fetch lands on disk, survives the server
// going away, and that a cached file is what get read.
func TestCacheStoresThenReuses(t *testing.T) {
	var served bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served = true
		_, _ = w.Write([]byte(fixture))
	}))
	dir := t.TempDir()
	c := Cache{Dir: dir, URL: srv.URL + "/2026-10-21.0/taxonomy.json"}

	idx, err := c.Load(context.Background())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !served || idx.Len() != 6 {
		t.Fatalf("first Load did not fetch (%v, %d)", served, idx.Len())
	}
	if _, err := os.Stat(c.File()); err != nil {
		t.Fatalf("taxonomy not written to disk: %v", err)
	}
	if filepath.Base(c.File()) != "taxonomy-2026-10-21.0.json" {
		t.Fatalf("cache file = %s", c.File())
	}

	srv.Close()
	served = false
	idx2, err := c.Load(context.Background())
	if err != nil {
		t.Fatalf("Load after the server closed: %v", err)
	}
	if served || idx2.Len() != 6 {
		t.Fatal("the second Load should have been served from disk")
	}
}

// TestReapEvictsCachedTaxonomy proves the file sits inside the block cache, so
// prune trims it and the next run refetches it.
func TestReapEvictsCachedTaxonomy(t *testing.T) {
	dir := t.TempDir()
	c := Cache{Dir: dir, URL: "https://example.com/2026-10-21.0/taxonomy.json"}
	if err := writeFile(c.File(), []byte(fixture)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.File()); err != nil {
		t.Fatal("file should exist before reaping")
	}

	st, err := overture.Reap(overture.ReapOptions{Dir: dir, MaxBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 1 || st.Removed != 1 {
		t.Fatalf("reap = %+v, want one file removed", st)
	}
	if _, err := os.Stat(c.File()); !os.IsNotExist(err) {
		t.Fatalf("taxonomy survived the reap: %v", err)
	}
}

func names(ns []*Node) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.Name
	}
	return out
}
