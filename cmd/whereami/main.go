// Command whereami answers where you are, from Overture Maps data.
//
// Usage:
//
//	whereami bench -lat 45.5231 -lon -122.6765 -radius 500
//	whereami info  -theme places -type place
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/where"
	"github.com/parquet-go/parquet-go"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "bench":
		err = runBench(os.Args[2:])
	case "info":
		err = runInfo(os.Args[2:])
	case "serve":
		err = runServe(os.Args[2:])
	case "mcp":
		err = runMCP(os.Args[2:])
	case "reverse":
		err = runReverse(os.Args[2:])
	case "geocode":
		err = runGeocode(os.Args[2:])
	case "index":
		err = runIndex(os.Args[2:])
	case "warm":
		err = runWarm(os.Args[2:])
	case "prune":
		err = runPrune(os.Args[2:])
	case "isochrone":
		err = runIsochrone(os.Args[2:])
	case "route":
		err = runRoute(os.Args[2:])
	case "scan":
		err = runScan(os.Args[2:])
	case "analyze":
		err = runAnalyze(os.Args[2:])
	case "stats":
		err = runStats(os.Args[2:])
	case "poi":
		err = runPOI(os.Args[2:])
	case "categories":
		err = runCategories(os.Args[2:])
	case "tile":
		err = runTile(os.Args[2:])
	case "whoami":
		err = runWhoAmI(os.Args[2:])
	case "transit":
		err = runTransit(os.Args[2:])
	case "version":
		fmt.Println("whereami dev")
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "whereami: unknown command %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		if errors.Is(err, errNoRoute) {
			// The search printed why it has no route; the status is the answer.
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "whereami: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `whereami <command> [flags]

commands:
  whoami   report the administrative chain around a fix
  poi      search places by radius or polygon, filtered by category
  categories  list, search and describe the place categories -category accepts
  transit  transit agencies, stops and scheduled departures from GTFS feeds
  analyze  geometry ops on GeoJSON: buffer, intersect, union, difference, measure
  stats    count places inside an area, by category, with density
  scan     batch sweep of a region for places by name, resumable per row group
  route    walk, bike or drive between two points over Overture's network
  isochrone  everything reachable from a point within a time budget
  reverse  nearest addresses plus the admin chain for a fix
  geocode  resolve a place name or address
  index    build the division name index (one pass over the divisions theme)
  warm     pull a region's tiles and row groups so it works offline
  prune    trim the block cache: other releases, then oldest blocks over the cap
  serve    REST server on /v1: whoami, reverse, geocode, poi, categories,
           geometry, stats, route, isochrone, scan, tile, info, warm, prune,
           index, bench, health, and transit/agencies, transit/stops,
           transit/departures, transit/feed - each GET, POST or QUERY as it
           allows
  mcp      MCP over stdio: one tool per verb above - where_am_i,
           reverse_geocode, geocode, poi_search, category_search,
           category_get, geometry_op, poi_stats, route, isochrone,
           scan_region, tile_dump, theme_info, warm_region, prune_cache,
           build_index, bench, health, transit_agencies, transit_stops,
           transit_departures, transit_feed
  bench    time one point-radius POI query end to end (cold, then warm)
  info     list parquet parts for a theme/type and their extents
  tile     dump a theme's PMTiles tile for a point, zoom by zoom
  version  print the version
`)
}

// cacheDir is $WHEREAMI_CACHE, else the platform's cache directory:
// $XDG_CACHE_HOME (or ~/.cache) on Linux, ~/Library/Caches on macOS,
// %LocalAppData% on Windows.
func cacheDir() string {
	if d := os.Getenv("WHEREAMI_CACHE"); d != "" {
		return d
	}
	if d, err := os.UserCacheDir(); err == nil && d != "" {
		return filepath.Join(d, "whereami")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "whereami")
}

// catalogOverride and tilesOverride are -catalog and -tiles, set by
// addCatalogFlags. They have to be read back here rather than threaded through
// every command, because they all build their catalog through newCatalog.
var (
	catalogOverride string
	tilesOverride   string
)

// addCatalogFlags registers -catalog and -tiles on a command's flag set.
func addCatalogFlags(fs *flag.FlagSet) {
	fs.StringVar(&catalogOverride, "catalog", "",
		"STAC catalog base URL, or a comma-separated list of them tried in order (default\n"+
			"$WHEREAMI_CATALOG, else "+overture.DefaultBase+" then "+overture.MirrorCatalog+")")
	fs.StringVar(&tilesOverride, "tiles", "",
		"PMTiles archive base, archives at <base>/tiles/<release>/<theme>.pmtiles\n"+
			"(default $WHEREAMI_TILES, else "+overture.DefaultTilesBase+")")
}

// catalogBases splits -catalog / $WHEREAMI_CATALOG into the base and its
// mirrors, defaulting to the STAC host and then the extras mirror: the STAC host
// answers 410 to every release-scoped document while the mirror serves them all,
// so a host move or a withdrawn document is a flag or an environment change, not
// a rebuild.
func catalogBases() (base string, mirrors []string) {
	v := catalogOverride
	if v == "" {
		v = os.Getenv("WHEREAMI_CATALOG")
	}
	var bases []string
	for _, b := range strings.Split(v, ",") {
		if b = strings.TrimSpace(b); b != "" {
			bases = append(bases, strings.TrimSuffix(b, "/"))
		}
	}
	if len(bases) == 0 {
		return overture.DefaultBase, []string{overture.MirrorCatalog}
	}
	return bases[0], bases[1:]
}

// tilesBase picks the PMTiles host: the flag, then the environment, then the
// extras bucket the archives moved to.
func tilesBase() string {
	if tilesOverride != "" {
		return tilesOverride
	}
	return os.Getenv("WHEREAMI_TILES")
}

func newCatalog(release string) *overture.Catalog {
	base, mirrors := catalogBases()
	return &overture.Catalog{
		Release:  release,
		Base:     base,
		Mirrors:  mirrors,
		Tiles:    tilesBase(),
		CacheDir: cacheDir() + "/catalog",
	}
}

type place struct {
	ID       string
	Name     string
	Category string
	Primary  string
	Lon, Lat float64
	DistM    float64
}

func runBench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	lat := fs.Float64("lat", 45.5231, "point latitude")
	lon := fs.Float64("lon", -122.6765, "point longitude")
	radius := fs.Float64("radius", 500, "radius in meters")
	category := fs.String("category", "", "category filter (basic_category or taxonomy.primary)")
	limit := fs.Int("limit", 8, "results to print")
	maxRG := fs.Int("max-rg", 12, "row groups per file, 0 = unlimited")
	release := fs.String("release", "", "pin an Overture release (default: latest)")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "fetch block size in bytes")
	diskCache := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory (empty: memory only)")
	_ = fs.Parse(args)

	f := overture.NewFetcher(overture.FetchOptions{BlockSize: *block, Dir: *diskCache})
	if *diskCache != "" {
		fmt.Printf("block cache %s\n", *diskCache)
	}
	cat := newCatalog(*release)
	rel, err := cat.Latest()
	if err != nil {
		return err
	}
	cat.Release = rel
	fmt.Printf("release %s\n", rel)

	items, err := cat.Items("places", "place")
	if err != nil {
		return err
	}
	rect := geo.Around(*lon, *lat, *radius)
	fmt.Printf("query %.5f,%.5f r=%.0fm -> bbox %s\n", *lat, *lon, *radius, fmtRect(rect))

	var files []overture.Item
	for _, it := range items {
		if it.BBox.Intersects(rect) {
			files = append(files, it)
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("no place file covers that point")
	}
	fmt.Printf("parts intersecting: %d of %d\n\n", len(files), len(items))

	var found []place
	var rgUsed, rgTotal int
	var rowsScanned int64
	all := files
	if len(all) > 1 {
		all = all[:1] // one part is enough for the spike
	}

	for pass := 1; pass <= 2; pass++ {
		f.ResetStats()
		t0 := time.Now()
		found = found[:0]
		rgUsed, rgTotal, rowsScanned = 0, 0, 0

		for _, it := range all {
			tOpen := time.Now()
			f.ResetStats()
			at, size, err := f.Reader(it.URL)
			if err != nil {
				return err
			}
			d, err := overture.OpenDataset(at, size, it)
			if err != nil {
				return err
			}
			openMS := time.Since(tOpen)
			openStats := f.Stats()

			f.ResetStats()
			tRead := time.Now()
			rgTotal += len(d.RGs)
			sel := d.Select(rect, *maxRG)
			rgUsed += len(sel)
			if len(sel) == 0 {
				return fmt.Errorf("no row group covers the query in %s", it.ID)
			}
			proj, err := d.Project("id", "names.primary", "basic_category", "taxonomy.primary", "geometry", "bbox.xmin", "bbox.ymin", "bbox.xmax", "bbox.ymax")
			if err != nil {
				return err
			}
			idx := map[string]int{}
			for i, p := range proj.Paths {
				idx[p] = i
			}
			for _, i := range sel {
				rg := d.RowGroup(i)
				err := overture.Scan(rg, proj, func(v []parquet.Value) {
					rowsScanned++
					plon, plat, ok := geo.ParseWKBPoint(v[idx["geometry"]].ByteArray())
					if !ok {
						return
					}
					if !rect.Contains(plon, plat) {
						return
					}
					dist := geo.DistanceM(*lon, *lat, plon, plat)
					if dist > *radius {
						return
					}
					p := place{
						ID:       v[idx["id"]].String(),
						Name:     v[idx["names.primary"]].String(),
						Category: v[idx["basic_category"]].String(),
						Primary:  v[idx["taxonomy.primary"]].String(),
						Lon:      plon, Lat: plat, DistM: dist,
					}
					if *category != "" && !strings.EqualFold(p.Category, *category) && !strings.EqualFold(p.Primary, *category) {
						return
					}
					found = append(found, p)
				})
				if err != nil {
					return err
				}
			}
			readMS := time.Since(tRead)
			readStats := f.Stats()

			label := "cold"
			if pass == 2 {
				label = "warm"
			}
			fmt.Printf("%-4s file %s\n", label, shortID(it.ID))
			fmt.Printf("     size %6.1f MB  rows %d  rowgroups %d\n", float64(size)/1e6, d.NumRows(), len(d.RGs))
			fmt.Printf("     footer %7.0f ms  %2d GET %6.2f MB\n", ms(openMS), openStats.Gets, float64(openStats.Bytes)/1e6)
			fmt.Printf("     read   %7.0f ms  %2d GET %6.2f MB   (%d rows scanned, %d rowgroups)\n", ms(readMS), readStats.Gets, float64(readStats.Bytes)/1e6, rowsScanned, len(sel))
		}
		fmt.Printf("     total  %7.0f ms  matched %d\n\n", ms(time.Since(t0)), len(found))
	}

	sort.Slice(found, func(i, j int) bool { return found[i].DistM < found[j].DistM })
	fmt.Printf("%d POIs within %.0f m", len(found), *radius)
	if *category != "" {
		fmt.Printf(" matching %q", *category)
	}
	fmt.Println(":")
	if len(found) > *limit {
		found = found[:*limit]
	}
	for _, p := range found {
		fmt.Printf("  %5.0f m  %-34s %-18s %s (%.5f,%.5f)\n", p.DistM, trunc(p.Name, 34), trunc(p.Primary, 18), trunc(p.ID, 14), p.Lat, p.Lon)
	}
	return nil
}

func runWhoAmI(args []string) error {
	fs := flag.NewFlagSet("whoami", flag.ExitOnError)
	lat := fs.Float64("lat", 45.5231, "point latitude")
	lon := fs.Float64("lon", -122.6765, "point longitude")
	near := fs.Float64("near", 5000, "how far to look for nearby places, meters")
	lang := fs.String("lang", "", "preferred name languages, e.g. ml or ml,en (Overture uses BCP-47 tags)")
	debug := fs.Bool("debug", false, "print one line per phase")
	release := fs.String("release", "", "pin an Overture release (default: latest)")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	f := overture.NewFetcher(overture.FetchOptions{BlockSize: *block, Dir: *disk})
	af := overture.NewFetcher(overture.FetchOptions{BlockSize: 128 << 10, Dir: *disk})
	cat := newCatalog(*release)
	svc := &where.Service{Cat: cat, Fetch: f, ArchiveFetch: af}
	if *debug {
		svc.Debug = func(format string, a ...any) { fmt.Fprintf(os.Stderr, "  · "+format+"\n", a...) }
	}

	f.ResetStats()
	af.ResetStats()
	t0 := time.Now()
	res, err := svc.WhoAmI(context.Background(), api.WhoAmIRequest{
		Point: api.Point{Lon: *lon, Lat: *lat}, NearRadiusM: *near, Lang: *lang,
	})
	if err != nil {
		return err
	}
	elapsed := time.Since(t0)
	st := addStats(f.Stats(), af.Stats())

	fmt.Printf("%s\n", res.Label)
	fmt.Printf("  fix %.5f,%.5f  release %s", *lat, *lon, res.Release)
	if res.Lang != "" {
		fmt.Printf("  lang %s", res.Lang)
	}
	fmt.Println()
	for _, d := range res.Divisions {
		kind := "near"
		if d.Contains {
			kind = "in  "
		}
		lang := d.NameLang
		if lang != "" {
			lang = "[" + lang + "]"
		}
		fmt.Printf("  %s %-13s %-38s %7.1f m  %s\n", kind, d.Subtype, trunc(d.Name, 38), d.DistanceM, lang)
	}
	fmt.Printf("  %d GET %5.2f MB %6.0f ms\n", st.Gets, float64(st.Bytes)/1e6, ms(elapsed))
	return nil
}

func runInfo(args []string) error {
	fs := flag.NewFlagSet("info", flag.ExitOnError)
	theme := fs.String("theme", "places", "theme")
	typ := fs.String("type", "place", "type")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	_ = fs.Parse(args)
	cat := newCatalog(*release)
	rel, err := cat.Latest()
	if err != nil {
		return err
	}
	items, err := cat.Items(*theme, *typ)
	if err != nil {
		return err
	}
	fmt.Printf("release %s  %s/%s  %d parts\n", rel, *theme, *typ, len(items))
	for _, it := range items {
		fmt.Printf("  %-14s %s\n", shortID(it.ID), fmtRect(it.BBox))
	}
	return nil
}

func ms(d time.Duration) float64 { return float64(d) / 1e6 }

// addStats sums two fetchers' counters, since a query may use both the parquet
// and the PMTiles fetcher.
func addStats(a, b overture.Stats) overture.Stats {
	return overture.Stats{
		Gets: a.Gets + b.Gets, Bytes: a.Bytes + b.Bytes,
		MemHits: a.MemHits + b.MemHits, DiskHits: a.DiskHits + b.DiskHits,
		BlockSize: a.BlockSize,
	}
}

func shortID(id string) string {
	if len(id) > 13 {
		return id[:13]
	}
	return id
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}

func fmtRect(r geo.Rect) string {
	return fmt.Sprintf("[%.3f,%.3f,%.3f,%.3f]", r.XMin, r.YMin, r.XMax, r.YMax)
}
