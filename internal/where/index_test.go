package where

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonbot/where-am-i/internal/overture"
)

func TestIndexRoundTripAndLookup(t *testing.T) {
	entries := []indexEntry{
		{norm: "kuthuparamba", name: "Kuthuparamba", subtype: "locality", country: "IN", id: "a", lon: 75.56, lat: 11.83},
		{norm: "kuthuparamba north", name: "Kuthuparamba North", subtype: "locality", country: "IN", id: "b", lon: 75.57, lat: 11.84},
		{norm: "kerala", name: "Kerala", subtype: "region", country: "IN", id: "c", lon: 76.0, lat: 10.0},
		{norm: "san leandro", name: "San Leandro", subtype: "locality", country: "US", id: "d", lon: -122.15, lat: 37.72},
	}
	path := filepath.Join(t.TempDir(), "divisions-test.idx")
	if err := writeIndex(path, "test-1.0", entries); err != nil {
		t.Fatal(err)
	}
	idx, err := LoadNameIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Len() != 4 || idx.Release() != "test-1.0" {
		t.Fatalf("len %d release %q", idx.Len(), idx.Release())
	}

	hits := idx.Lookup("Kuthuparamba", 5)
	if len(hits) != 2 {
		t.Fatalf("hits = %d", len(hits))
	}
	if idx.Name(hits[0]) != "Kuthuparamba" {
		t.Fatalf("exact match not first: %+v", idx.Name(hits[0]))
	}
	if hits[0].lon != 75.56 || hits[0].lat != 11.83 {
		t.Fatalf("coordinates lost: %+v", hits[0])
	}
	if idx.Release() != "test-1.0" || idx.Subtype(hits[0]) != "locality" || idx.Country(hits[0]) != "IN" {
		t.Fatalf("record fields lost: release=%q subtype=%q country=%q", idx.Release(), idx.Subtype(hits[0]), idx.Country(hits[0]))
	}

	if got := idx.Lookup("kuthuparamba", 1); len(got) != 1 || idx.ID(got[0]) != "a" {
		t.Fatalf("limit not honoured: %+v", got)
	}
	if got := idx.Lookup("leandro", 5); len(got) != 1 || idx.ID(got[0]) != "d" {
		t.Fatalf("substring lookup = %+v", idx.ID(got[0]))
	}
	if got := idx.Lookup("nowhere", 5); len(got) != 0 {
		t.Fatalf("matched something that is not there: %d", len(got))
	}
	if got := idx.Lookup("  ", 5); len(got) != 0 {
		t.Fatalf("blank query returned %d", len(got))
	}
}

func TestLoadNameIndexRejectsJunk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.idx")
	if err := writeFile(path, []byte("not an index")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNameIndex(path); err == nil {
		t.Fatal("loaded a file that is not an index")
	}
}

func TestTrigramLookups(t *testing.T) {
	entries := []indexEntry{
		{norm: "koothuparamba", name: "Koothuparamba", subtype: "locality", country: "IN", id: "a",
			lon: 75.56, lat: 11.83, loc: map[string]string{"ml": "കൂത്തുപറമ്പ്"}},
		{norm: "kannur", name: "Kannur", subtype: "county", country: "IN", id: "b", lon: 75.37, lat: 11.87},
		{norm: "san leandro", name: "San Leandro", subtype: "locality", country: "US", id: "c", lon: -122.15, lat: 37.72},
		{norm: "redlands", name: "Redlands", subtype: "locality", country: "US", id: "d", lon: -117.18, lat: 34.05},
	}
	path := filepath.Join(t.TempDir(), "tri.idx")
	if err := writeIndex(path, "test", entries); err != nil {
		t.Fatal(err)
	}
	idx, err := LoadNameIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	if idx.triCount == 0 {
		t.Fatal("no trigram table was written")
	}

	// Substring in the primary name.
	if got := idx.Lookup("leandro", 5); len(got) != 1 || idx.ID(got[0]) != "c" {
		t.Fatalf("substring = %v", got)
	}
	// Substring that only exists in a localized name.
	if got := idx.Lookup("കൂത്തു", 5); len(got) != 1 || idx.ID(got[0]) != "a" {
		t.Fatalf("localized substring = %v", got)
	}
	// The whole localized name.
	if got := idx.Lookup("കൂത്തുപറമ്പ്", 5); len(got) != 1 || idx.ID(got[0]) != "a" {
		t.Fatalf("localized exact = %v", got)
	}
	// Spelling correction still works, now through the trigram table.
	if got := idx.Lookup("kuthuparamba", 5); len(got) != 1 || idx.ID(got[0]) != "a" {
		t.Fatalf("fuzzy = %v", got)
	}
	// A trigram nobody has means no match, without scanning.
	if got := idx.Lookup("zzzz", 5); len(got) != 0 {
		t.Fatalf("no-match returned %v", got)
	}
	// Localized name for a language that was stored.
	var r rec
	for i := 0; i < idx.Len(); i++ {
		if idx.ID(idx.at(i)) == "a" {
			r = idx.at(i)
			break
		}
	}
	if idx.ID(r) != "a" {
		t.Fatal("record a is missing")
	}
	if name, lang := idx.Localized(r, parseLanguages("ml")); name != "കൂത്തുപറമ്പ്" || lang != "ml" {
		t.Fatalf("Localized = %q/%q", name, lang)
	}
	if name, lang := idx.Localized(r, parseLanguages("zh-Hans")); name != "" || lang != "" {
		t.Fatalf("Localized(zh) = %q/%q, want empty", name, lang)
	}
}

// TestIndexRanksByPopulation proves same-named divisions come back biggest
// first, which is what makes "Oakland" find Oakland, California.
func TestIndexRanksByPopulation(t *testing.T) {
	entries := []indexEntry{
		{norm: "oakland", name: "Oakland", subtype: "locality", country: "US", id: "ia", lon: -95.0, lat: 41.0, population: 1500},
		{norm: "oakland", name: "Oakland", subtype: "county", country: "US", id: "pa", lon: -79.8, lat: 40.4, population: 400},
		{norm: "oakland", name: "Oakland", subtype: "locality", country: "US", id: "ca", lon: -122.27, lat: 37.80, population: 440646},
	}
	path := filepath.Join(t.TempDir(), "pop.idx")
	if err := writeIndex(path, "test-1.0", entries); err != nil {
		t.Fatal(err)
	}
	idx, err := LoadNameIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	hits := idx.Lookup("Oakland", 3)
	if len(hits) != 3 {
		t.Fatalf("hits = %d", len(hits))
	}
	if idx.ID(hits[0]) != "ca" || idx.Population(hits[0]) != 440646 {
		t.Fatalf("first hit = %s (population %d), want the California one", idx.ID(hits[0]), idx.Population(hits[0]))
	}
	if idx.ID(hits[1]) != "ia" {
		t.Fatalf("second hit = %s, want the 1500-person one ahead of the 400-person county", idx.ID(hits[1]))
	}
}

// A release the catalogue is not reading must be refused rather than indexed
// under a name it does not belong to: the index would hold one release's
// divisions and claim another.
func TestBuildNameIndexRefusesAnotherRelease(t *testing.T) {
	s := &Service{Cat: &overture.Catalog{Release: "2026-01-01.0"}}
	path := filepath.Join(t.TempDir(), "divisions-1999-01-01.0.idx")
	_, err := s.BuildNameIndex(path, "1999-01-01.0", []string{"en"}, nil)
	if err == nil {
		t.Fatal("indexing another release was allowed")
	}
	if !strings.Contains(err.Error(), "2026-01-01.0") {
		t.Fatalf("error does not name the release actually read: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("a refused index left %s behind", path)
	}
}
