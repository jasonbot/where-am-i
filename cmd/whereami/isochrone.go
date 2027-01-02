package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/where"
)

func runIsochrone(args []string) error {
	fs := flag.NewFlagSet("isochrone", flag.ExitOnError)
	from := fs.String("from", "", "lat,lon of the origin")
	minutes := fs.Float64("minutes", 10, "time budget in minutes")
	mode := fs.String("mode", "walk", "walk, bike or drive")
	workers := fs.Int("workers", 8, "row groups in flight while loading")
	parts := fs.String("parts", "", "part cache (default: <cache>/transport)")
	out := fs.String("out", "", "write the GeoJSON polygon here instead of stdout")
	asJSON := fs.Bool("json", false, "print the whole result as JSON")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	if *from == "" {
		return fmt.Errorf("-from is required, as lat,lon")
	}
	lat, lon, err := parseLatLon(*from)
	if err != nil {
		return err
	}
	f := overture.NewFetcher(overture.FetchOptions{BlockSize: 1 << 20, Dir: *disk, MaxGlobal: *workers * 2})
	svc := &where.Service{Cat: newCatalog(*release), Fetch: f, IndexDir: cacheDir()}
	pd := *parts
	if pd == "" {
		pd = cacheDir() + "/transport"
	}
	iso, err := svc.ReachableArea(lon, lat, *minutes*60, where.Mode(*mode), pd, *workers)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", " ")
		return enc.Encode(iso)
	}
	fmt.Fprintf(os.Stderr, "on demand: %s\n", iso.State)
	fmt.Printf("%.0f min %s from %.5f,%.5f: %d junctions, %.2f km2 reachable\n",
		*minutes, iso.Mode, lat, lon, iso.Nodes, iso.AreaM2/1e6)
	if *out != "" {
		return os.WriteFile(*out, []byte(iso.GeoJSON), 0o644)
	}
	fmt.Println(iso.GeoJSON)
	return nil
}
