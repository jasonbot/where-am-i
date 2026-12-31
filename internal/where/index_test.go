package where

import (
	"path/filepath"
	"testing"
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
