package where

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/taxonomy"
)

// taxFixture is a two-root slice of the published taxonomy.
const taxFixture = `{"version":"2026-10-21.0","stats":{"categories":6},
 "tree":[{"name":"food_and_drink","displayName":"Food and Drink","isBasic":true,"totalCount":900,
  "children":[
   {"name":"bar","displayName":"Bar","isBasic":true,"totalCount":400,
    "children":[{"name":"dive_bar","displayName":"Dive Bar","basicCategory":"bar","count":7,"totalCount":7}]},
   {"name":"restaurant","displayName":"Restaurant","isBasic":true,"totalCount":500,
    "children":[{"name":"barbecue_restaurant","displayName":"Barbecue Restaurant","basicCategory":"restaurant","count":3,"totalCount":3}]}
  ]},
  {"name":"lodging","displayName":"Lodging","isBasic":true,"totalCount":100}]}`

// serviceWithTaxonomy returns a service whose taxonomy is already cached on
// disk, so nothing here touches the network.
func serviceWithTaxonomy(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	c := taxonomy.Cache{Dir: dir, URL: taxonomy.DefaultURL}
	if err := os.MkdirAll(filepath.Dir(c.File()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.File(), []byte(taxFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Service{TaxDir: dir}
}

func TestCategoriesSearch(t *testing.T) {
	s := serviceWithTaxonomy(t)
	res, err := s.Categories(context.Background(), api.CategoryRequest{Query: "dive"})
	if err != nil {
		t.Fatal(err)
	}
	if res.TaxonomyVersion != "2026-10-21.0" || res.Count != 1 || res.Items[0].Name != "dive_bar" {
		t.Fatalf("res = %+v", res)
	}
	if got := res.Items[0].Search.Categories; len(got) != 1 || got[0] != "dive_bar" {
		t.Fatalf("search hint = %v", got)
	}
}

func TestCategoriesGet(t *testing.T) {
	s := serviceWithTaxonomy(t)
	res, err := s.Categories(context.Background(), api.CategoryRequest{Name: "bar"})
	if err != nil {
		t.Fatal(err)
	}
	n := res.Items[0]
	if n.BasicCategory != "" || !n.IsBasic || n.Children != 1 || n.ChildNames[0] != "dive_bar" {
		t.Fatalf("node = %+v", n)
	}
	if strings.Join(n.Path, " > ") != "food_and_drink > bar" {
		t.Fatalf("path = %v", n.Path)
	}
}

func TestCategoriesUnknown(t *testing.T) {
	s := serviceWithTaxonomy(t)
	_, err := s.Categories(context.Background(), api.CategoryRequest{Name: "divebr"})
	if err == nil || !strings.Contains(err.Error(), "dive_bar") {
		t.Fatalf("err = %v, want a suggestion", err)
	}
	if !strings.Contains(err.Error(), "unknown category") {
		t.Fatalf("err = %v", err)
	}
}

func TestCategoryHint(t *testing.T) {
	s := serviceWithTaxonomy(t)
	unknown, suggest := s.categoryHint(context.Background(), []string{"dive_bar", "divebr", "bar*"})
	if len(unknown) != 1 || unknown[0] != "divebr" {
		t.Fatalf("unknown = %v (a wildcard is a pattern, not a typo)", unknown)
	}
	if got := suggest["divebr"]; len(got) == 0 || got[0] != "dive_bar" {
		t.Fatalf("suggest = %v", suggest)
	}
}
