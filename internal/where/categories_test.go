package where

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/codes"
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

// serviceWithCodes caches an airport table, so a code lookup needs no network.
func serviceWithCodes(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	c := codes.Cache{Dir: dir}
	if err := os.MkdirAll(filepath.Dir(c.File()), 0o755); err != nil {
		t.Fatal(err)
	}
	tab := `{"source":"test","airports":{"ONT":{"name":"Ontario International Airport","icao":"KONT","lat":34.056,"lon":-117.601,"type":"large_airport"}}}`
	if err := os.WriteFile(c.File(), []byte(tab), 0o644); err != nil {
		t.Fatal(err)
	}
	return &Service{TaxDir: dir}
}

func TestResolveAreaByCode(t *testing.T) {
	s := serviceWithCodes(t)
	req := api.POIRequest{Code: "ont"}
	note, err := s.resolveArea(context.Background(), &req)
	if err != nil {
		t.Fatal(err)
	}
	if req.Point == nil || req.Point.Lat != 34.056 || req.RadiusM != 5000 {
		t.Fatalf("req = %+v", req)
	}
	if !strings.Contains(note, "Ontario International Airport") {
		t.Fatalf("note = %q", note)
	}
	// A code that is not a code answers 404, not an empty search.
	req = api.POIRequest{Code: "ZZZZ"}
	if _, err := s.resolveArea(context.Background(), &req); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestResolveAreaKeepsGivenPoint(t *testing.T) {
	s := serviceWithCodes(t)
	req := api.POIRequest{Point: &api.Point{Lon: 1, Lat: 2}, Code: "ONT", Near: "Oakland"}
	note, err := s.resolveArea(context.Background(), &req)
	if err != nil || note != "" || req.Point.Lat != 2 {
		t.Fatalf("a given point must win: note=%q point=%+v err=%v", note, req.Point, err)
	}
}
