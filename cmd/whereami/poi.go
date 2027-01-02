package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/where"
)

func runPOI(args []string) error {
	fs := flag.NewFlagSet("poi", flag.ExitOnError)
	lat := fs.Float64("lat", 45.5231, "centre latitude")
	lon := fs.Float64("lon", -122.6765, "centre longitude")
	radius := fs.Float64("radius", 300, "radius in meters (ignored with -polygon)")
	polyFile := fs.String("polygon", "", "GeoJSON Polygon or MultiPolygon file to search instead of a radius")
	categories := fs.String("category", "", "comma-separated categories, e.g. restaurant,cafe")
	name := fs.String("name", "", "only places whose name contains this text")
	near := fs.String("near", "", "a place name to search around instead of -lat/-lon, e.g. Oakland")
	code := fs.String("code", "", "an airport IATA or ICAO code to search around, e.g. ONT")
	limit := fs.Int("limit", 10, "results to print")
	openOnly := fs.Bool("open", false, "only places whose operating_status is open")
	minConf := fs.Float64("min-conf", 0, "minimum confidence")
	maxRG := fs.Int("max-rg", 8, "row groups per file, 0 = unlimited")
	budget := fs.Int64("budget", 32, "megabytes this query may fetch")
	asJSON := fs.Bool("json", false, "print the api.POIResult as JSON")
	detail := fs.Bool("detail", false, "also return address, website and phone (more bytes)")
	debug := fs.Bool("debug", false, "print one line per phase")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	req := api.POIRequest{
		Point:         &api.Point{Lon: *lon, Lat: *lat},
		RadiusM:       *radius,
		Limit:         *limit,
		OpenOnly:      *openOnly,
		MinConfidence: *minConf,
		Detail:        *detail,
		Name:          *name,
		Near:          *near,
		Code:          *code,
	}
	if *near != "" || *code != "" {
		req.Point = nil
	}
	if *categories != "" {
		req.Categories = splitCommas(*categories)
	}
	if *polyFile != "" {
		b, err := os.ReadFile(*polyFile)
		if err != nil {
			return err
		}
		req.Polygon = b
		req.Point = nil
	}

	f := overture.NewFetcher(overture.FetchOptions{BlockSize: *block, Dir: *disk})
	svc := &where.Service{Cat: newCatalog(*release), Fetch: f, MaxRowGroups: *maxRG, ByteBudget: *budget << 20,
		IndexDir: cacheDir(), TaxDir: *disk}
	if *debug {
		svc.Debug = func(format string, a ...any) { fmt.Fprintf(os.Stderr, "  · "+format+"\n", a...) }
	}

	f.ResetStats()
	t0 := time.Now()
	res, err := svc.POI(context.Background(), req)
	if err != nil {
		return err
	}
	elapsed := time.Since(t0)
	st := f.Stats()

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}

	fmt.Printf("%d places", res.Count)
	switch {
	case len(req.Polygon) > 0:
		fmt.Printf(" inside the polygon")
	case req.Near != "":
		fmt.Printf(" near %s", req.Near)
	case req.Code != "":
		fmt.Printf(" near %s", strings.ToUpper(req.Code))
	default:
		fmt.Printf(" within %.0f m of %.5f,%.5f", req.RadiusM, req.Point.Lat, req.Point.Lon)
	}
	if len(req.Categories) > 0 {
		fmt.Printf(" matching %v", req.Categories)
	}
	if req.Name != "" {
		fmt.Printf(" named like %q", req.Name)
	}
	fmt.Println(":")
	if res.Note != "" {
		fmt.Printf("  %s\n", res.Note)
	}
	for _, p := range res.Items {
		dist := fmt.Sprintf("%7.0f m", p.DistanceM)
		if len(req.Polygon) > 0 {
			dist = "       "
		}
		fmt.Printf("  %s  %-32s %-20s %s\n", dist, trunc(p.Name, 32), trunc(p.PrimaryCategory, 20), p.Address)
	}
	if res.Truncated {
		fmt.Println("  (row-group budget hit: not every part was searched)")
	}
	fmt.Printf("  release %s  %d GET %5.2f MB %6.0f ms\n", res.Release, st.Gets, float64(st.Bytes)/1e6, ms(elapsed))
	return nil
}

func splitCommas(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			continue
		}
		if r != ' ' && r != '\t' {
			cur += string(r)
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
