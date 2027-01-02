package main

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/where"
)

func runWarm(args []string) error {
	fs := flag.NewFlagSet("warm", flag.ExitOnError)
	lat := fs.Float64("lat", 0, "centre latitude (with -lon and -radius)")
	lon := fs.Float64("lon", 0, "centre longitude")
	radius := fs.Float64("radius", 5000, "radius around the centre, meters")
	bbox := fs.String("bbox", "", "minlon,minlat,maxlon,maxlat, instead of -lat/-lon/-radius")
	all := fs.Bool("all", true, "warm divisions, places and addresses (default)")
	divisions := fs.Bool("divisions", true, "warm division tiles (whoami)")
	places := fs.Bool("places", true, "warm place row groups (poi)")
	addresses := fs.Bool("addresses", true, "warm address row groups (reverse geocode)")
	maxRG := fs.Int("max-rg", 0, "row groups per file (0 = every one intersecting the region)")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "parquet fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	debug := fs.Bool("debug", false, "print one line per phase")
	_ = fs.Parse(args)
	_ = all

	var rect geo.Rect
	if *bbox != "" {
		parts := strings.Split(*bbox, ",")
		if len(parts) != 4 {
			return fmt.Errorf("-bbox needs minlon,minlat,maxlon,maxlat")
		}
		var f [4]float64
		for i, p := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil {
				return fmt.Errorf("-bbox value %q: %w", p, err)
			}
			f[i] = v
		}
		rect = geo.Rect{XMin: f[0], YMin: f[1], XMax: f[2], YMax: f[3]}
	} else {
		if *radius <= 0 {
			return fmt.Errorf("-radius must be positive")
		}
		if *radius > 200000 {
			return fmt.Errorf("-radius is capped at 200 km (that is a lot of planet)")
		}
		rect = geo.Around(*lon, *lat, *radius)
	}

	svc, f, af := newService(*release, *block, *disk, *debug)
	svc.MaxRowGroups = 0 // warm pulls everything in the region
	svc.ByteBudget = -1  // and no budget
	f.ResetStats()
	af.ResetStats()

	st, err := svc.Warm(context.Background(), where.WarmOptions{
		Rect:         rect,
		Divisions:    *divisions,
		Places:       *places,
		Addresses:    *addresses,
		MaxRowGroups: *maxRG,
	})
	if err != nil {
		return err
	}
	fmt.Printf("warmed %s\n", st.String())
	fmt.Printf("  region [%.4f,%.4f,%.4f,%.4f]\n", rect.XMin, rect.YMin, rect.XMax, rect.YMax)
	fmt.Printf("  cache %s\n", *disk)
	fmt.Printf("queries in this region now read no network; trim with `whereami prune`\n")
	return nil
}
