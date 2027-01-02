package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/where"
)

func runAnalyze(args []string) error {
	fs := flag.NewFlagSet("analyze", flag.ExitOnError)
	op := fs.String("op", "measure", "buffer | intersect | union | difference | simplify | measure")
	a := fs.String("a", "", "GeoJSON file (or - for stdin) for the first geometry")
	b := fs.String("b", "", "GeoJSON file for the second geometry")
	aRef := fs.String("a-ref", "", "reference to an earlier geometry (geo_...) instead of -a")
	bRef := fs.String("b-ref", "", "reference to an earlier geometry instead of -b")
	division := fs.String("division", "", "Overture division id to use as A (needs -lat/-lon as a hint)")
	place := fs.String("place", "", "GERS place id to use as A (needs -lat/-lon as a hint)")
	address := fs.String("address", "", "address id to use as A (needs -lat/-lon as a hint)")
	handle := fs.String("handle", "", "an overture:<kind>:<id>;<geohash> handle, hint included")
	meters := fs.Float64("meters", 0, "buffer distance or simplify tolerance, in meters")
	tolerance := fs.Float64("tolerance", 0, "max deviation of a buffer from a true circle, meters (default 0.5% of the distance)")
	lat := fs.Float64("lat", 0, "shortcut: build A from a point + -buffer")
	lon := fs.Float64("lon", 0, "shortcut longitude")
	buffer := fs.Float64("buffer", 0, "shortcut: buffer this many meters around -lat/-lon")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	var aRaw []byte
	switch {
	case *a == "-":
		b, err := readAll(os.Stdin)
		if err != nil {
			return err
		}
		aRaw = b
	case *a != "":
		b, err := os.ReadFile(*a)
		if err != nil {
			return err
		}
		aRaw = b
	case *aRef != "" || *division != "" || *place != "" || *address != "" || *handle != "":
		// geometry comes from the ref or the division id
	case *buffer > 0:
		aRaw = []byte(fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, *lon, *lat))
		if *op == "measure" || *op == "area" {
			*op = "buffer"
			*meters = *buffer
		}
		// buffer is also the distance for the op itself
		if *meters == 0 {
			*meters = *buffer
		}
	default:
		return fmt.Errorf("give -a file.geojson, or -lat/-lon with -buffer")
	}
	req := api.GeometryRequest{Op: *op, A: aRaw, Meters: *meters, ToleranceM: *tolerance, ARef: *aRef, BRef: *bRef,
		DivisionID: *division, PlaceID: *place, AddressID: *address, Handle: *handle}
	if *division != "" || *place != "" || *address != "" {
		latv, lonv := *lat, *lon
		req.HintLat, req.HintLon = &latv, &lonv
	}
	if *b != "" {
		bb, err := os.ReadFile(*b)
		if err != nil {
			return err
		}
		req.B = bb
	}
	svc, _, _ := newService(*release, 1<<20, *disk, false)

	// "-buffer 800 -op intersect" means "intersect the 800 m circle with B", so
	// the circle is built first and becomes A.
	geodesicOp := strings.Contains(*op, "geodesic") || strings.Contains(*op, "sphere")
	if *buffer > 0 && *op != "buffer" && !geodesicOp {
		c, err := svc.GeometryOp(context.Background(), api.GeometryRequest{Op: "buffer", A: aRaw, Meters: *buffer, ToleranceM: *tolerance})
		if err != nil {
			return err
		}
		req.A = []byte(c.GeoJSON)
	}
	res, err := svc.GeometryOp(context.Background(), req)
	if err != nil {
		return err
	}
	fmt.Printf("%s: %.0f m2 (%.4f km2)  %.0f m perimeter/length  %d vertices", res.Op, res.AreaM2, res.AreaM2/1e6, res.LengthM, res.Vertices)
	if res.Geodesic {
		fmt.Printf("  [on the sphere: %.0f m2, %.4f km2]", res.AreaOnSphereM2, res.AreaOnSphereM2/1e6)
	}
	if res.ToleranceM > 0 {
		fmt.Printf("  within %.2f m of a true circle", res.ToleranceM)
	}
	fmt.Printf("  source %s  ref %s\n", res.Source, res.Ref)
	if res.Empty {
		fmt.Println("  (empty result)")
		return nil
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, []byte(res.GeoJSON), "", " "); err == nil {
		os.Stdout.Write(pretty.Bytes())
	} else {
		fmt.Println(res.GeoJSON)
	}
	fmt.Println()
	return nil
}

func runStats(args []string) error {
	fs := flag.NewFlagSet("stats", flag.ExitOnError)
	lat := fs.Float64("lat", 0, "centre latitude (with -lon and -radius)")
	lon := fs.Float64("lon", 0, "centre longitude")
	radius := fs.Float64("radius", 300, "radius in meters")
	polyFile := fs.String("polygon", "", "GeoJSON Polygon/MultiPolygon to count inside, instead of a radius")
	polyRef := fs.String("polygon-ref", "", "reference to an earlier geometry (geo_...) to count inside")
	division := fs.String("division", "", "Overture division id to count inside (needs -lat/-lon as a hint)")
	categories := fs.String("category", "", "comma-separated categories to count")
	name := fs.String("name", "", "only places whose name contains this text")
	limit := fs.Int("limit", 500, "how many features to read")
	openOnly := fs.Bool("open", false, "only operating places")
	maxRG := fs.Int("max-rg", 8, "row groups per file")
	budget := fs.Int64("budget", 32, "megabytes this query may fetch")
	asJSON := fs.Bool("json", false, "print the api.StatsResult as JSON")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	svc, f, _ := newService(*release, 1<<20, *disk, false)
	svc.MaxRowGroups = *maxRG
	svc.ByteBudget = *budget << 20
	req := api.StatsRequest{
		Point:    &api.Point{Lon: *lon, Lat: *lat},
		RadiusM:  *radius,
		Limit:    *limit,
		OpenOnly: *openOnly,
		Name:     *name,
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
	}
	req.PolygonRef = *polyRef
	req.DivisionID = *division
	if req.Polygon != nil || req.PolygonRef != "" || req.DivisionID != "" {
		// the point stays as the hint for a division lookup
	}
	f.ResetStats()
	res, err := svc.PolygonStats(context.Background(), req)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	fmt.Printf("%d places over %.4f km2 (%.0f per km2)\n", res.Count, res.AreaKM2, res.DensityPerKM2)
	for i, c := range res.ByCategory {
		if i == 12 {
			fmt.Println("  …")
			break
		}
		fmt.Printf("  %-28s %d\n", c.Category, c.Count)
	}
	st := f.Stats()
	fmt.Printf("  release %s  %d GET %5.2f MB\n", res.Release, st.Gets, float64(st.Bytes)/1e6)
	return nil
}

func readAll(r interface{ Read([]byte) (int, error) }) ([]byte, error) {
	var buf []byte
	tmp := make([]byte, 4096)
	for {
		n, err := r.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			if err.Error() == "EOF" {
				return buf, nil
			}
			return buf, err
		}
	}
}

var _ = where.DefaultByteBudget
