package where

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMatchAny(t *testing.T) {
	pats := []string{"denny's", "dennys", "la quinta"}
	cases := map[string]string{
		"denny's restaurant":     "denny's",
		"dennys restaurant":      "dennys",
		"la quinta inn & suites": "la quinta",
		"big denny's tiki bar":   "denny's", // matched here, filtered by category later
		"denny r martin pc":      "",        // a law office, no match
		"laquinta inn":           "",        // no space: not the chain's name
		"holiday inn":            "",
	}
	for name, want := range cases {
		got, ok := matchAny(normalizeName(name), pats)
		if ok != (want != "") || got != want {
			t.Errorf("matchAny(%q) = %q,%v want %q", name, got, ok, want)
		}
	}
	if _, ok := matchAny("", pats); ok {
		t.Error("empty name matched")
	}
	if _, ok := matchAny("denny's", nil); ok {
		t.Error("no patterns matched something")
	}
}

func TestPartsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	// Two row groups: one with matches, one scanned and empty.
	if err := writePart(filepath.Join(dir, "a-0000.jsonl"), []Match{
		{ID: "1", Name: "Denny's", Lon: -97.4, Lat: 35.4, Pattern: "denny's"},
		{ID: "2", Name: "La Quinta Inn", Lon: -97.5, Lat: 35.5, Pattern: "la quinta"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writePart(filepath.Join(dir, "a-0001.jsonl"), nil); err != nil {
		t.Fatal(err)
	}
	// A duplicate id in a second part must not appear twice.
	if err := writePart(filepath.Join(dir, "b-0000.jsonl"), []Match{
		{ID: "1", Name: "Denny's", Lon: -97.4, Lat: 35.4, Pattern: "denny's"},
		{ID: "3", Name: "Dennys", Lon: -96.0, Lat: 32.0, Pattern: "dennys"},
	}); err != nil {
		t.Fatal(err)
	}

	got, err := readParts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("merged %d matches, want 3 (deduplicated)", len(got))
	}
	ids := map[string]bool{}
	for _, m := range got {
		ids[m.ID] = true
	}
	if !ids["1"] || !ids["2"] || !ids["3"] {
		t.Fatalf("ids = %v", ids)
	}
	// Sorted by name, so the merge is deterministic.
	for i := 1; i < len(got); i++ {
		if got[i-1].Name > got[i].Name {
			t.Fatalf("not sorted: %q then %q", got[i-1].Name, got[i].Name)
		}
	}

	// An empty part file exists, which is what tells the next run to skip the
	// row group rather than rescan it.
	info, err := os.Stat(filepath.Join(dir, "a-0001.jsonl"))
	if err != nil || info.Size() != 0 {
		t.Fatalf("empty part: %v %d", err, info.Size())
	}
}
