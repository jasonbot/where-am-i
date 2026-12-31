package overture

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// buildCache lays out a block cache the way Fetcher.diskPut does.
func buildCache(t *testing.T, dir string, blocks map[string]struct {
	url   string
	files int
	size  int64
	mtime time.Time
}) {
	t.Helper()
	for name, b := range blocks {
		d := filepath.Join(dir, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if b.url != "" {
			if err := os.WriteFile(filepath.Join(d, urlFile), []byte(b.url+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < b.files; i++ {
			p := filepath.Join(d, fmt.Sprintf("%08x.bin", i))
			if err := os.WriteFile(p, make([]byte, b.size), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, b.mtime, b.mtime); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestReleaseOf(t *testing.T) {
	cases := map[string]string{
		"https://overturemaps-us-west-2.s3.us-west-2.amazonaws.com/release/2026-12-16.0/theme=places/type=place/part-0.parquet": "2026-12-16.0",
		"https://tiles.overturemaps.org/2026-12-16.0/divisions.pmtiles":                                                         "2026-12-16.0",
		"https://example.com/whatever": "",
	}
	for url, want := range cases {
		if got := ReleaseOf(url); got != want {
			t.Errorf("ReleaseOf(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestReapDropsOtherReleases(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	buildCache(t, dir, map[string]struct {
		url   string
		files int
		size  int64
		mtime time.Time
	}{
		"aaa-1048576": {url: "https://x/release/2026-12-16.0/theme=places/type=place/p.parquet", files: 2, size: 1024, mtime: now},
		"bbb-131072":  {url: "https://tiles.overturemaps.org/2026-12-16.0/divisions.pmtiles", files: 1, size: 512, mtime: now},
		"ccc-1048576": {url: "https://x/release/2026-11-18.0/theme=places/type=place/p.parquet", files: 3, size: 2048, mtime: now},
		"ddd-1048576": {files: 1, size: 256, mtime: now}, // legacy, no .url
	})

	st, err := Reap(ReapOptions{Dir: dir, KeepRelease: "2026-12-16.0", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if st.RemovedDirs != 1 {
		t.Fatalf("would remove %d dirs, want 1: %+v", st.RemovedDirs, st)
	}
	if st.Removed != 3 {
		t.Fatalf("would remove %d files, want 3: %+v", st.Removed, st)
	}
	if st.Freed != 3*2048 {
		t.Fatalf("would free %d bytes, want %d", st.Freed, 3*2048)
	}

	st, err = Reap(ReapOptions{Dir: dir, KeepRelease: "2026-12-16.0"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ccc-1048576")); !os.IsNotExist(err) {
		t.Fatal("the old release's directory survived")
	}
	for _, keep := range []string{"aaa-1048576", "bbb-131072", "ddd-1048576"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Fatalf("%s was removed: %v", keep, err)
		}
	}
}

func TestReapTrimsOldestOverCap(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	mid := time.Now().Add(-1 * time.Hour)
	now := time.Now()
	buildCache(t, dir, map[string]struct {
		url   string
		files int
		size  int64
		mtime time.Time
	}{
		"old-1048576": {url: "https://x/release/2026-12-16.0/a", files: 4, size: 1000, mtime: old}, // 4000
		"mid-1048576": {url: "https://x/release/2026-12-16.0/b", files: 4, size: 1000, mtime: mid}, // 4000
		"new-1048576": {url: "https://x/release/2026-12-16.0/c", files: 4, size: 1000, mtime: now}, // 4000
	})

	// Cap at 6000: the two files older than everything else go first? No: every
	// file in "old" predates "mid", so "old" is emptied (4 files, 4000 bytes)
	// before anything from "mid" is touched. That leaves 8000, so two more files
	// from "mid" go.
	st, err := Reap(ReapOptions{Dir: dir, MaxBytes: 6000})
	if err != nil {
		t.Fatal(err)
	}
	if st.BeforeBytes != 12000 || st.AfterBytes > 6000 {
		t.Fatalf("before=%d after=%d", st.BeforeBytes, st.AfterBytes)
	}
	if st.AfterBytes != 6000 {
		t.Fatalf("left %d bytes, want exactly 6000", st.AfterBytes)
	}
	if _, err := os.Stat(filepath.Join(dir, "old-1048576")); !os.IsNotExist(err) {
		t.Fatal("the emptied directory was left behind")
	}
	if _, err := os.Stat(filepath.Join(dir, "new-1048576")); err != nil {
		t.Fatalf("newest blocks were removed: %v", err)
	}
}

func TestReapMissingDirIsNotAnError(t *testing.T) {
	if _, err := Reap(ReapOptions{Dir: filepath.Join(t.TempDir(), "nope")}); err != nil {
		t.Fatal(err)
	}
}
