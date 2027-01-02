package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/where"
)

func runRoute(args []string) error {
	fs := flag.NewFlagSet("route", flag.ExitOnError)
	from := fs.String("from", "", "lat,lon of the start")
	to := fs.String("to", "", "lat,lon of the destination")
	mode := fs.String("mode", "drive", "walk, bike or drive")
	bbox := fs.String("bbox", "", "area to extract (default: the two points padded by -pad)")
	pad := fs.Float64("pad", 0.05, "degrees of padding around the points when -bbox is omitted")
	workers := fs.Int("workers", 8, "row groups in flight while extracting")
	parts := fs.String("parts", "", "part cache (default: <cache>/transport)")
	onDemand := fs.Bool("on-demand", true, "pull only the row groups the search needs (default); -bbox extracts an area up front instead")
	loads := fs.Int("loads", 12, "on-demand: maximum row-group loads before giving up")
	weight := fs.String("weight", "", "JavaScript file (or inline source) defining weight(t) -> multiplier on travel time, or {weight, seconds}")
	startStr := fs.String("start", "", "departure time, RFC 3339 (e.g. 2026-07-04T17:30:00-07:00) or \"now\"; updates the clock along the route")
	asJSON := fs.Bool("json", false, "print the route as JSON")
	debug := fs.Bool("debug", false, "print extraction detail")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	_ = fs.Parse(args)

	if *from == "" || *to == "" {
		return fmt.Errorf("-from and -to are required, as lat,lon")
	}
	fromLat, fromLon, err := parseLatLon(*from)
	if err != nil {
		return err
	}
	toLat, toLon, err := parseLatLon(*to)
	if err != nil {
		return err
	}

	var start time.Time
	if *startStr != "" {
		if strings.EqualFold(*startStr, "now") {
			start = time.Now()
		} else if start, err = time.Parse(time.RFC3339, *startStr); err != nil {
			return fmt.Errorf("-start %q is not an RFC 3339 time, e.g. 2026-07-04T17:30:00-07:00", *startStr)
		}
	}

	var rect geo.Rect
	if *bbox != "" {
		if rect, err = parseBBox(*bbox); err != nil {
			return err
		}
	}

	f := overture.NewFetcher(overture.FetchOptions{BlockSize: 1 << 20, Dir: *disk, MaxGlobal: *workers * 2})
	svc := &where.Service{Cat: newCatalog(*release), Fetch: f, IndexDir: cacheDir()}
	if *debug {
		svc.Debug = func(format string, a ...any) { fmt.Fprintf(os.Stderr, "  · "+format+"\n", a...) }
	}
	pd := *parts
	if pd == "" {
		pd = cacheDir() + "/transport"
	}

	// A weight script is compiled once and instantiated per route: the goja VM
	// and the journey object belong to a single routing run.
	var prog *where.JSProgram
	var cost where.CostFunc
	if *weight != "" {
		src := *weight
		if b, err := os.ReadFile(*weight); err == nil {
			src = string(b)
		}
		if prog, err = where.CompileJS(src); err != nil {
			return err
		}
		if cost, err = prog.NewWeigher(); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "using a JavaScript weight function")
	}

	var rt where.Route
	if *bbox == "" && *onDemand {
		// Best effort: pull the row groups around both ends, then widen around
		// whichever node came closest to the destination until a path exists.
		r := svc.NewRouter(where.RouterOptions{Mode: where.Mode(*mode), PartsDir: pd, Workers: *workers, MaxLoads: *loads, Cost: cost, Start: start})
		if rt, err = r.Route(fromLon, fromLat, toLon, toLat); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "on demand: %s\n", r.Stats)
		if len(r.Stats.Widened) > 0 {
			fmt.Fprintf(os.Stderr, "  widened at %v\n", r.Stats.Widened)
		}
	} else {
		rect = geo.Rect{
			XMin: minF(fromLon, toLon) - *pad, XMax: maxF(fromLon, toLon) + *pad,
			YMin: minF(fromLat, toLat) - *pad, YMax: maxF(fromLat, toLat) + *pad,
		}
		if *bbox != "" {
			if rect, err = parseBBox(*bbox); err != nil {
				return err
			}
		}
		net, err := svc.ExtractNetwork(rect, pd, *workers)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s: %d segments, %d connectors, %s\n",
			rect2str(rect), len(net.Segments), len(net.Connectors), net.Stats)
		g, names := where.BuildGraph(net, where.Mode(*mode))
		if len(g.Nodes) == 0 {
			return fmt.Errorf("no %s network in that area", *mode)
		}
		fromNode, fromSnap := g.Nearest(fromLon, fromLat)
		toNode, toSnap := g.Nearest(toLon, toLat)
		rt, _ = g.FindRouteCostedAt(fromNode, toNode, where.Mode(*mode), names, cost, start)
		rt.SnapFrom, rt.SnapTo = fromSnap, toSnap
		if rt.Meters == 0 {
			return fmt.Errorf("no route found (snapped %.0f m and %.0f m from the ends)", fromSnap, toSnap)
		}
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", " ")
		return enc.Encode(rt)
	}
	fmt.Printf("%s route: %.0f m, %.1f min, %d nodes (snapped %.0f m / %.0f m)\n",
		rt.Mode, rt.Meters, rt.Seconds/60, rt.Nodes, rt.SnapFrom, rt.SnapTo)
	if rt.Start != nil && rt.Arrive != nil {
		fmt.Printf("  departs %s, arrives %s\n",
			rt.Start.Format("2006-01-02 15:04:05 MST"), rt.Arrive.Format("2006-01-02 15:04:05 MST"))
	}
	if rt.CostedSeconds > 0 && rt.Seconds > 0 && rt.CostedSeconds/rt.Seconds > 1.05 {
		fmt.Printf("  weighted: the search minimised %.1f min of costed time\n", rt.CostedSeconds/60)
	}
	shown := 0
	for _, leg := range rt.Legs {
		if leg.Meters < 5 {
			continue
		}
		name := leg.Name
		if name == "" {
			name = "(unnamed)"
		}
		if leg.Arrive != nil {
			fmt.Printf("  %6.0f m  %5.1f min  arrive %s  %s\n",
				leg.Meters, leg.Seconds/60, leg.Arrive.Format("15:04:05"), name)
		} else {
			fmt.Printf("  %6.0f m  %5.1f min  %s\n", leg.Meters, leg.Seconds/60, name)
		}
		if shown++; shown == 12 {
			fmt.Println("  …")
			break
		}
	}
	return nil
}

func parseLatLon(s string) (lat, lon float64, err error) {
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("%q must be lat,lon", s)
	}
	if lat, err = strconv.ParseFloat(strings.TrimSpace(parts[0]), 64); err != nil {
		return 0, 0, err
	}
	if lon, err = strconv.ParseFloat(strings.TrimSpace(parts[1]), 64); err != nil {
		return 0, 0, err
	}
	return lat, lon, nil
}

func rect2str(r geo.Rect) string {
	return fmt.Sprintf("[%.3f,%.3f,%.3f,%.3f]", r.XMin, r.YMin, r.XMax, r.YMax)
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
