package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/where"
)

// parseLangList splits a comma-separated language preference list.
func parseLangList(s string) []string {
	var out []string
	for _, p := range splitCommas(s) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func newService(release string, block int64, disk string, debug bool) (*where.Service, *overture.Fetcher, *overture.Fetcher) {
	f := overture.NewFetcher(overture.FetchOptions{BlockSize: block, Dir: disk})
	af := overture.NewFetcher(overture.FetchOptions{BlockSize: 128 << 10, Dir: disk})
	svc := &where.Service{Cat: newCatalog(release), Fetch: f, ArchiveFetch: af, IndexDir: cacheDir(), BlockDir: disk, TaxDir: disk}
	if debug {
		svc.Debug = func(format string, a ...any) { fmt.Fprintf(os.Stderr, "  · "+format+"\n", a...) }
	}
	return svc, f, af
}

func runReverse(args []string) error {
	fs := flag.NewFlagSet("reverse", flag.ExitOnError)
	lat := fs.Float64("lat", 34.0366, "latitude")
	lon := fs.Float64("lon", -117.2038, "longitude")
	radius := fs.Float64("radius", 200, "search radius in meters (max 2000)")
	limit := fs.Int("limit", 3, "addresses to consider")
	asJSON := fs.Bool("json", false, "print the api.ReverseResult as JSON")
	debug := fs.Bool("debug", false, "print one line per phase")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	svc, f, af := newService(*release, *block, *disk, *debug)
	f.ResetStats()
	af.ResetStats()
	t0 := time.Now()
	res, err := svc.Reverse(context.Background(), api.ReverseRequest{
		Point: api.Point{Lon: *lon, Lat: *lat}, RadiusM: *radius, Limit: *limit,
	})
	if err != nil {
		return err
	}
	elapsed := time.Since(t0)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	label := "(no address within the radius)"
	if res.Address != nil {
		label = res.Address.Label
	}
	fmt.Printf("%s\n", label)
	fmt.Printf("  fix %.5f,%.5f  release %s\n", *lat, *lon, res.Release)
	if res.Address != nil {
		fmt.Printf("  nearest address %.0f m\n", res.NearestM)
	}
	for _, d := range res.Divisions {
		kind := "near"
		if d.Contains {
			kind = "in  "
		}
		fmt.Printf("  %s %-13s %s\n", kind, d.Subtype, d.Name)
	}
	st := addStats(f.Stats(), af.Stats())
	fmt.Printf("  %d GET %5.2f MB %6.0f ms\n", st.Gets, float64(st.Bytes)/1e6, ms(elapsed))
	return nil
}

func runGeocode(args []string) error {
	fs := flag.NewFlagSet("geocode", flag.ExitOnError)
	q := fs.String("q", "Kuthuparamba", "what to look for")
	lat := fs.Float64("lat", 1e9, "focus latitude (optional)")
	lon := fs.Float64("lon", 1e9, "focus longitude (optional)")
	radius := fs.Float64("radius", 25000, "search radius around the focus, meters")
	limit := fs.Int("limit", 5, "results to print")
	lang := fs.String("lang", "", "preferred name languages, e.g. ml or ml,zh-Hans (place names only)")
	asJSON := fs.Bool("json", false, "print the api.GeocodeResult as JSON")
	debug := fs.Bool("debug", false, "print one line per phase")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	req := api.GeocodeRequest{Query: *q, Limit: *limit, Radius: *radius, Lang: *lang}
	if *lat < 1e8 && *lon < 1e8 {
		req.Focus = &api.Point{Lon: *lon, Lat: *lat}
	}
	svc, f, af := newService(*release, *block, *disk, *debug)
	f.ResetStats()
	af.ResetStats()
	t0 := time.Now()
	res, err := svc.Geocode(context.Background(), req)
	if err != nil {
		return err
	}
	elapsed := time.Since(t0)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	fmt.Printf("%d hits for %q:\n", len(res.Hits), res.Query)
	for _, h := range res.Hits {
		fmt.Printf("  %.2f  %-12s %-52s %.5f,%.5f\n", h.Score, h.Scope, trunc(h.Label, 52), h.Point.Lat, h.Point.Lon)
	}
	st := addStats(f.Stats(), af.Stats())
	fmt.Printf("  release %s  %d GET %5.2f MB %6.0f ms\n", res.Release, st.Gets, float64(st.Bytes)/1e6, ms(elapsed))
	if *debug {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		status, _ := os.ReadFile("/proc/self/status")
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "VmHWM") || strings.HasPrefix(line, "VmRSS") || strings.HasPrefix(line, "RssFile") || strings.HasPrefix(line, "RssAnon") {
				fmt.Fprintf(os.Stderr, "  · %s\n", line)
			}
		}
		fmt.Fprintf(os.Stderr, "  · heap alloc %.0f MB, total alloc %.0f MB, sys %.0f MB\n",
			float64(ms.HeapAlloc)/1e6, float64(ms.TotalAlloc)/1e6, float64(ms.Sys)/1e6)
	}
	return nil
}

func runIndex(args []string) error {
	fs := flag.NewFlagSet("index", flag.ExitOnError)
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	langs := fs.String("languages", "en", "comma-separated language tags to keep localized names for, e.g. en,ml,zh-Hans")
	_ = fs.Parse(args)

	svc, _, _ := newService(*release, *block, *disk, false)
	rel, err := svc.Cat.Latest()
	if err != nil {
		return err
	}
	path := where.IndexPath(cacheDir(), rel)
	t0 := time.Now()
	want := parseLangList(*langs)
	n, err := svc.BuildNameIndex(path, rel, want, func(done, total int) {
		if done%16 == 0 || done == total {
			fmt.Fprintf(os.Stderr, "  %d/%d row groups  %s\n", done, total, time.Since(t0).Round(time.Second))
		}
	})
	if err != nil {
		return err
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	fmt.Printf("indexed %d divisions from %s in %s (languages %v) -> %s (%.1f MB)\n",
		n, rel, time.Since(t0).Round(time.Second), want, path, float64(st.Size())/1e6)
	return nil
}
