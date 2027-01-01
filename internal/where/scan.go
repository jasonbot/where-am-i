package where

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/taxonomy"
	"github.com/parquet-go/parquet-go"
)

// Scan is the batch counterpart to poi_search: instead of one bounded area it
// sweeps every row group intersecting a region, keeps only the rows whose name
// matches, and caches that answer per row group so an interrupted sweep resumes
// where it stopped.
//
// The point is bytes. A query projects a dozen columns over one area and throws
// most of them away; a scan of the whole country should read three columns
// (id, name, point) once, ever, and never again.

// ScanOptions describes a sweep.
type ScanOptions struct {
	Theme, Type string   // places/place
	Rect        geo.Rect // region to sweep
	Names       []string // normalized substrings of the name
	Categories  []string // optional category filter (extra column)
	PartsDir    string   // where per-row-group results are cached
	Workers     int      // row groups in flight
	Progress    func(done, total int, matched int)
}

// Match is one row that passed the filter.
type Match struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Category string  `json:"category,omitempty"`
	Lon      float64 `json:"lon"`
	Lat      float64 `json:"lat"`
	Pattern  string  `json:"pattern"`
}

// ScanStats reports what the sweep cost.
type ScanStats struct {
	RowGroups int           `json:"row_groups"`
	Cached    int           `json:"cached"` // row groups already scanned in an earlier run
	Matches   int           `json:"matches"`
	Bytes     int64         `json:"bytes"`
	Elapsed   time.Duration `json:"elapsed"`
}

func (s ScanStats) String() string {
	return fmt.Sprintf("%d/%d row groups scanned (%d from cache), %d matches, %.1f MB, %s",
		s.RowGroups-s.Cached, s.RowGroups, s.Cached, s.Matches, float64(s.Bytes)/1e6, s.Elapsed.Round(time.Millisecond))
}

// Scan sweeps a region for places whose name matches any of the patterns.
func (s *Service) Scan(opt ScanOptions) ([]Match, ScanStats, error) {
	if opt.Theme == "" {
		opt.Theme, opt.Type = "places", "place"
	}
	if opt.Workers <= 0 {
		opt.Workers = 6
	}
	if opt.PartsDir == "" {
		opt.PartsDir = filepath.Join(s.IndexDir, "scan", opt.Theme)
	}
	if err := os.MkdirAll(opt.PartsDir, 0o755); err != nil {
		return nil, ScanStats{}, err
	}
	pats := make([]string, 0, len(opt.Names))
	for _, p := range opt.Names {
		pats = append(pats, normalizeName(p))
	}
	if len(pats) == 0 {
		return nil, ScanStats{}, fmt.Errorf("where: scan needs at least one name")
	}

	var st ScanStats
	t0 := time.Now()
	bytesBefore := s.Fetch.Stats().Bytes

	items, err := s.Cat.Items(opt.Theme, opt.Type)
	if err != nil {
		return nil, st, err
	}

	type job struct {
		d  *overture.Dataset
		rg int
		it overture.Item
	}
	var jobs []job
	for _, it := range items {
		if !it.BBox.Intersects(opt.Rect) {
			continue
		}
		at, size, err := s.Fetch.Reader(it.URL)
		if err != nil {
			return nil, st, err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return nil, st, err
		}
		for _, rg := range d.Select(opt.Rect, 0) {
			jobs = append(jobs, job{d: d, rg: rg, it: it})
		}
	}
	st.RowGroups = len(jobs)

	cols := []string{"id", "names.primary", "basic_category", "geometry"}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, opt.Workers)
	done := 0
	var firstErr error

	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(j job) {
			defer wg.Done()
			defer func() { <-sem }()
			part := filepath.Join(opt.PartsDir, fmt.Sprintf("%s-%04d.jsonl", clip(j.it.ID, 12), j.rg))
			if _, err := os.Stat(part); err == nil {
				mu.Lock()
				st.Cached++
				done++
				if opt.Progress != nil {
					opt.Progress(done, len(jobs), st.Matches)
				}
				mu.Unlock()
				return
			}
			matches, err := scanRowGroup(j.d, j.rg, opt.Rect, pats, opt.Categories, cols)
			if err == nil {
				err = writePart(part, matches)
			}
			mu.Lock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			st.Matches += len(matches)
			done++
			if opt.Progress != nil {
				opt.Progress(done, len(jobs), st.Matches)
			}
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, st, firstErr
	}

	// Read every part back, including the ones written by earlier runs.
	all, err := readParts(opt.PartsDir)
	if err != nil {
		return nil, st, err
	}
	st.Matches = len(all)
	st.Bytes = s.Fetch.Stats().Bytes - bytesBefore
	st.Elapsed = time.Since(t0)
	return all, st, nil
}

// scanRowGroup reads one row group and keeps the rows that match.
func scanRowGroup(d *overture.Dataset, rg int, rect geo.Rect, pats []string, cats []string, cols []string) ([]Match, error) {
	proj, err := d.Project(cols...)
	if err != nil {
		return nil, err
	}
	idx := map[string]int{}
	for i, p := range proj.Paths {
		idx[p] = i
	}
	var out []Match
	err = overture.Scan(d.RowGroup(rg), proj, func(v []parquet.Value) {
		lon, lat, ok := geo.ParseWKBPoint(v[idx["geometry"]].ByteArray())
		if !ok || !rect.Contains(lon, lat) {
			return
		}
		name := str(v[idx["names.primary"]])
		if name == "" {
			return
		}
		norm := normalizeName(name)
		pat, ok := matchAny(norm, pats)
		if !ok {
			return
		}
		cat := str(v[idx["basic_category"]])
		if len(cats) > 0 && !matchAnyCategory(cats, cat) {
			return
		}
		out = append(out, Match{
			ID: str(v[idx["id"]]), Name: name, Category: cat,
			Lon: lon, Lat: lat, Pattern: pat,
		})
	})
	return out, err
}

// matchAny reports which pattern matched, if any.
func matchAny(normalized string, pats []string) (string, bool) {
	for _, p := range pats {
		if p != "" && strings.Contains(normalized, p) {
			return p, true
		}
	}
	return "", false
}

// matchAnyCategory reports whether a category passes the requested filters,
// wildcards included.
func matchAnyCategory(want []string, category string) bool {
	for _, w := range want {
		if taxonomy.Match(w, category) {
			return true
		}
	}
	return false
}

func containsFold(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

// writePart caches one row group's matches; an empty file records "scanned,
// nothing found" so a later run does not rescan it.
func writePart(path string, matches []Match) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, m := range matches {
		b, err := json.Marshal(m)
		if err != nil {
			f.Close()
			return err
		}
		if _, err := w.Write(append(b, '\n')); err != nil {
			f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readParts merges every part file, deduplicating by id.
func readParts(dir string) ([]Match, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Match
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}
			var m Match
			if err := json.Unmarshal(line, &m); err != nil {
				continue
			}
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			out = append(out, m)
		}
		f.Close()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
