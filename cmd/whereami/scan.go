package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/where"
)

func runScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	bbox := fs.String("bbox", "", "minlon,minlat,maxlon,maxlat to sweep")
	name := fs.String("name", "", "comma-separated name substrings, e.g. \"denny's,dennys,la quinta\"")
	category := fs.String("category", "", "comma-separated category filter (optional)")
	workers := fs.Int("workers", 6, "row groups in flight")
	parts := fs.String("parts", cacheDir()+"/scan/places", "per-row-group result cache; delete to rescan")
	out := fs.String("out", "", "write matches to this JSON file (default stdout)")
	debug := fs.Bool("debug", false, "print a line per row group")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	if *bbox == "" || *name == "" {
		return fmt.Errorf("-bbox and -name are required")
	}
	rect, err := parseBBox(*bbox)
	if err != nil {
		return err
	}

	f := overture.NewFetcher(overture.FetchOptions{BlockSize: 1 << 20, Dir: *disk, MaxGlobal: *workers * 2})
	svc := &where.Service{Cat: newCatalog(*release), Fetch: f, IndexDir: cacheDir()}

	matches, st, err := svc.Scan(where.ScanOptions{
		Rect:       rect,
		Names:      splitPatterns(*name),
		Categories: splitPatterns(*category),
		PartsDir:   *parts,
		Workers:    *workers,
		Progress: func(done, total, matched int) {
			if *debug && (done%16 == 0 || done == total) {
				fmt.Fprintf(os.Stderr, "  %d/%d row groups, %d matches\n", done, total, matched)
			}
		},
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "%s\n", st)

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", " ")
	payload := struct {
		Region  []float64       `json:"region"`
		Names   []string        `json:"names"`
		Stats   where.ScanStats `json:"stats"`
		Matches []where.Match   `json:"matches"`
	}{Region: []float64{rect.XMin, rect.YMin, rect.XMax, rect.YMax}, Names: splitPatterns(*name), Stats: st, Matches: matches}

	if *out != "" {
		b, err := json.MarshalIndent(payload, "", " ")
		if err != nil {
			return err
		}
		return os.WriteFile(*out, b, 0o644)
	}
	return enc.Encode(payload)
}

// splitPatterns splits a comma-separated list but keeps the spaces inside an
// entry: "denny's, la quinta" is two patterns, not three ("la" alone matches
// far too much).
func splitPatterns(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseBBox reads "minlon,minlat,maxlon,maxlat".
func parseBBox(s string) (geo.Rect, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return geo.Rect{}, fmt.Errorf("-bbox needs minlon,minlat,maxlon,maxlat")
	}
	var v [4]float64
	for i, p := range parts {
		x, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return geo.Rect{}, fmt.Errorf("-bbox value %q: %w", p, err)
		}
		v[i] = x
	}
	return geo.Rect{XMin: v[0], YMin: v[1], XMax: v[2], YMax: v[3]}, nil
}
