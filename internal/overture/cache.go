package overture

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The on-disk block cache is written by Fetcher.diskPut and never expires on its
// own: Reap is what keeps it bounded.

// urlFile marks a block directory and records which object it caches, so the
// reaper can tell which release the blocks belong to.
const urlFile = ".url"

// releaseRE finds the release segment of an Overture URL, e.g.
// .../release/2026-12-16.0/theme=places/... or .../2026-12-16.0/places.pmtiles
var releaseRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}\.\d+`)

// ReleaseOf returns the Overture release a URL belongs to, or "".
func ReleaseOf(url string) string {
	return releaseRE.FindString(url)
}

// ReapStats describes what the cache looked like and what was removed.
type ReapStats struct {
	Dirs        int   // block directories seen
	Files       int   // block files seen
	BeforeBytes int64 // bytes in the cache before eviction
	AfterBytes  int64 // bytes left
	Freed       int64 // bytes removed (or that would be, with DryRun)
	RemovedDirs int
	Removed     int
	// KeptRelease is the release whose blocks were spared.
	KeptRelease string
}

// ReapOptions says how to trim the block cache.
type ReapOptions struct {
	Dir string
	// MaxBytes is the size cap after release eviction. Zero means no cap.
	MaxBytes int64
	// KeepRelease drops every block directory belonging to another release.
	// Empty means keep them all.
	KeepRelease string
	DryRun      bool
}

// Reap trims the block cache: first every directory belonging to a release other
// than KeepRelease, then the oldest blocks until the total is under MaxBytes.
func Reap(opt ReapOptions) (ReapStats, error) {
	st := ReapStats{KeptRelease: opt.KeepRelease}
	entries, err := os.ReadDir(opt.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}

	type blockFile struct {
		path  string
		size  int64
		mtime int64
		dir   string
	}
	var files []blockFile
	dirBytes := map[string]int64{}

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		st.Dirs++
		dir := filepath.Join(opt.Dir, e.Name())
		release := releaseInDir(dir)

		if opt.KeepRelease != "" && release != "" && release != opt.KeepRelease {
			var freed int64
			var n int
			_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() || !isCacheFile(d.Name()) {
					return nil
				}
				if info, err := d.Info(); err == nil {
					freed += info.Size()
					n++
				}
				return nil
			})
			st.Freed += freed
			st.Removed += n
			st.RemovedDirs++
			if !opt.DryRun {
				if err := os.RemoveAll(dir); err != nil {
					return st, err
				}
			}
			continue
		}

		sub, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range sub {
			if f.IsDir() || !isCacheFile(f.Name()) {
				continue
			}
			info, err := f.Info()
			if err != nil {
				continue
			}
			p := filepath.Join(dir, f.Name())
			files = append(files, blockFile{path: p, size: info.Size(), mtime: info.ModTime().UnixNano(), dir: dir})
			dirBytes[dir] += info.Size()
			st.Files++
			st.BeforeBytes += info.Size()
		}
	}

	// Whatever survived the release sweep, trim by age if it is over the cap.
	remaining := st.BeforeBytes
	if opt.MaxBytes > 0 && remaining > opt.MaxBytes {
		sort.Slice(files, func(i, j int) bool { return files[i].mtime < files[j].mtime })
		for _, f := range files {
			if remaining <= opt.MaxBytes {
				break
			}
			if !opt.DryRun {
				if err := os.Remove(f.path); err != nil {
					continue
				}
			}
			remaining -= f.size
			dirBytes[f.dir] -= f.size
			st.Freed += f.size
			st.Removed++
		}
	}
	st.AfterBytes = remaining

	// Tidy up directories that are now empty.
	if !opt.DryRun {
		for dir, n := range dirBytes {
			if n == 0 {
				_ = os.RemoveAll(dir)
			}
		}
	}
	return st, nil
}

// isCacheFile reports whether a file in the cache directory counts toward the
// cap. Blocks are .bin; small side artefacts kept beside them (the place
// taxonomy) are .json, and are evicted with them so they get refetched.
func isCacheFile(name string) bool {
	return strings.HasSuffix(name, ".bin") || strings.HasSuffix(name, ".json")
}

// releaseInDir reads the URL a block directory caches and extracts its release.
func releaseInDir(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, urlFile))
	if err != nil {
		return ""
	}
	return ReleaseOf(strings.TrimSpace(string(b)))
}

// noteURL records the object a block directory holds, once.
func (f *Fetcher) noteURL(dir, url string) {
	p := filepath.Join(dir, urlFile)
	if _, err := os.Stat(p); err == nil {
		return
	}
	_ = os.WriteFile(p, []byte(url+"\n"), 0o644)
}

// String renders the stats for a CLI.
func (s ReapStats) String() string {
	verb := "freed"
	if s.Freed == 0 && s.Removed == 0 {
		return fmt.Sprintf("%d dirs, %d blocks, %.1f MB: nothing to remove", s.Dirs, s.Files, float64(s.BeforeBytes)/1e6)
	}
	return fmt.Sprintf("%d dirs, %d blocks, %.1f MB before: %s %d files in %d dirs, %.1f MB, %.1f MB left",
		s.Dirs, s.Files, float64(s.BeforeBytes)/1e6, verb, s.Removed, s.RemovedDirs,
		float64(s.Freed)/1e6, float64(s.AfterBytes)/1e6)
}
