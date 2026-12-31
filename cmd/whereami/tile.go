package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/jscheier/where-am-i/internal/mvt"
	"github.com/jscheier/where-am-i/internal/overture"
	"github.com/jscheier/where-am-i/internal/pmtiles"
	"github.com/jscheier/where-am-i/internal/where"
)

// runTile dumps what a theme's PMTiles archive holds for one point, zoom by
// zoom. It is how you find out what a tile really contains.
func runTile(args []string) error {
	fs := flag.NewFlagSet("tile", flag.ExitOnError)
	lat := fs.Float64("lat", 45.5231, "point latitude")
	lon := fs.Float64("lon", -122.6765, "point longitude")
	theme := fs.String("theme", "divisions", "theme")
	props := fs.Bool("props", false, "print the property keys of the first feature per layer")
	names := fs.Bool("names", false, "print every feature name in each layer")
	maxZoom := fs.Int("maxz", 13, "highest zoom to dump")
	full := fs.Bool("full", false, "do not truncate property values")
	scan := fs.Int("scan", 0, "dump every tile id at this zoom, with its first feature names")
	atPoint := fs.String("at", "", "lat,lon to test containment on the dumped tile")
	release := fs.String("release", "", "pin an Overture release")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	f := overture.NewFetcher(overture.FetchOptions{BlockSize: 64 << 10, Dir: *disk})
	cat := newCatalog(*release)
	url, err := cat.ThemeArchive(*theme)
	if err != nil {
		return err
	}
	fmt.Printf("%s\n", url)
	at, size, err := f.Reader(url)
	if err != nil {
		return err
	}
	a, err := pmtiles.Open(at, size)
	if err != nil {
		return err
	}
	fmt.Printf("size %.1f GB  zoom %d..%d  tile type %d  compression %d  bounds %s\n",
		float64(size)/1e9, a.H.MinZoom, a.H.MaxZoom, a.H.TileType, a.H.TileCompression,
		fmtRectTile(a.H.MinLon, a.H.MinLat, a.H.MaxLon, a.H.MaxLat))

	if *scan > 0 {
		z := uint32(*scan)
		n := uint32(1) << z
		for x := uint32(0); x < n; x++ {
			for y := uint32(0); y < n; y++ {
				raw, err := a.Tile(z, x, y)
				if err != nil || raw == nil {
					continue
				}
				layers, _ := mvt.Unmarshal(raw)
				first := ""
				seen := 0
				for _, l := range layers {
					for _, f := range l.Features {
						if v, ok := l.Prop(f, "@name"); ok && seen < 2 {
							first += v + "; "
							seen++
						}
					}
				}
				fmt.Printf("z%d %d/%d id=%d  %s\n", z, x, y, pmtiles.TileID(z, x, y), first)
			}
		}
		return nil
	}

	for z := uint32(a.H.MinZoom); z <= uint32(a.H.MaxZoom) && int(z) <= *maxZoom; z++ {
		x, y := pmtiles.ZXYFor(*lon, *lat, z)
		loc := fmt.Sprintf("z%d %d/%d", z, x, y)
		a.Debug = func(format string, args ...any) {
			if os.Getenv("WHEREAMI_DEBUG") != "" {
				fmt.Fprintf(os.Stderr, "      "+format+"\n", args...)
			}
		}
		raw, err := a.Tile(z, x, y)
		if err != nil {
			fmt.Printf("%-18s ERROR %v\n", loc, err)
			continue
		}
		if raw == nil {
			fmt.Printf("%-18s -\n", loc)
			continue
		}
		layers, err := mvt.Unmarshal(raw)
		if err != nil {
			fmt.Printf("%-18s %8d bytes  decode error: %v\n", loc, len(raw), err)
			continue
		}
		fmt.Printf("%-18s %8d bytes  %d layers\n", loc, len(raw), len(layers))
		for _, l := range layers {
			fmt.Printf("      layer %-18s extent %-5d features %-4d keys %d\n", l.Name, l.Extent, len(l.Features), len(l.Keys))
			if *atPoint != "" {
				var alat, alon float64
				fmt.Sscanf(*atPoint, "%f,%f", &alat, &alon)
				z, x, y := z, x, y
				feats, err := where.DecodeTilePolygons(raw, z, x, y)
				if err != nil {
					return err
				}
				var inside []string
				for i, f := range feats {
					b := f.Shape[0].BBox()
					if i < 6 {
						fmt.Printf("        feat %-22s %-12s bbox [%.4f,%.4f,%.4f,%.4f] polys %d\n",
							f.Name, f.Props["subtype"], b.XMin, b.YMin, b.XMax, b.YMax, len(f.Shape))
					}
					if f.Shape.Contains(alon, alat) {
						inside = append(inside, f.Name+" ("+f.Props["subtype"]+")")
					}
				}
				fmt.Printf("        contains(%.5f,%.5f) %d polygons: %v\n", alat, alon, len(inside), inside)
			}
			if *names {
				var ns []string
				for _, f := range l.Features {
					v, _ := l.Prop(f, "@name")
					if v == "" {
						v, _ = l.Prop(f, "name")
					}
					ns = append(ns, v)
				}
				if len(ns) > 12 {
					ns = append(ns[:12], "…")
				}
				fmt.Printf("        names %v\n", ns)
			}
			if *props && len(l.Features) > 0 {
				f0 := l.Features[0]
				for i := 0; i+1 < len(f0.Tags); i += 2 {
					if int(f0.Tags[i]) < len(l.Keys) {
						kp := l.Keys[f0.Tags[i]]
						vs := ""
						if len(l.Keys) > 0 && int(f0.Tags[i+1]) < len(l.Values) {
							v := l.Values[f0.Tags[i+1]]
							vs = v.S
							if v.Kind != 's' {
								vs = fmt.Sprint(v.I, v.F, v.B)
							}
						}
						if len(vs) > 60 && !*full {
							vs = vs[:60] + "…"
						}
						fmt.Printf("        %-22s %s\n", kp, vs)
					}
				}
			}
		}
	}
	return nil
}

func fmtRectTile(a, b, c, d float64) string {
	return fmt.Sprintf("[%.3f,%.3f,%.3f,%.3f]", a, b, c, d)
}

func init() { _ = os.Stdout }
