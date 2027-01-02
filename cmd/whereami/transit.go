package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/transit"
	"github.com/jasonbot/where-am-i/internal/where"
)

// runTransit is the CLI side of the transit verbs: agencies, feed, stops and
// departures, reading GTFS feeds found through the Mobility Database catalog.
func runTransit(args []string) error {
	if len(args) == 0 {
		transitUsage()
		return fmt.Errorf("transit: a subcommand is required")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "agencies", "agency":
		return runTransitAgencies(rest)
	case "feed":
		return runTransitFeed(rest)
	case "stops", "stop":
		return runTransitStops(rest)
	case "departures", "departure":
		return runTransitDepartures(rest)
	case "route", "journey", "plan":
		return runTransitRoute(rest)
	case "-h", "--help", "help":
		transitUsage()
		return nil
	}
	transitUsage()
	return fmt.Errorf("transit: unknown subcommand %q", sub)
}

func transitUsage() {
	fmt.Fprint(os.Stderr, `whereami transit <subcommand> [flags]

subcommands:
  agencies  transit authorities covering a point or an area, or matching a name
  feed      download one authority's GTFS feed and build its index
  stops     search one authority's stops by name, point or box
  departures  scheduled arrivals and departures at one stop
  route       a door-to-door journey: vehicles, the walks between them, times

The feed catalog is MobilityData/mobility-database-catalogs, downloaded as a
source archive on first use under $WHEREAMI_CACHE/transit (no git needed) and
rechecked when it is a month old or -refresh is given. One authority's feed is
downloaded and indexed the first time it is queried.

examples:
  whereami transit agencies -lat 34.05 -lon -118.25
  whereami transit agencies -q 'LA Metro'
  whereami transit stops -agency mdb-29 -q 'Union Station' -limit 5
  whereami transit departures -agency mdb-29 -stop 801 -at 2026-03-02T07:50:00-08:00
  whereami transit route -agency mdb-29 \
      -from 34.0522,-118.2437 -to 34.0195,-118.4912 -start 2026-03-02T08:00:00-08:00
`)
}

func runTransitRoute(args []string) error {
	fs := flag.NewFlagSet("transit route", flag.ExitOnError)
	agency := fs.String("agency", "", "agency id or name; several may be given, comma separated (mdb-29 is LA Metro Bus, mdb-30 LA Metro Rail). Empty searches every feed covering both ends")
	from := fs.String("from", "", "lat,lon of the origin")
	to := fs.String("to", "", "lat,lon of the destination")
	startStr := fs.String("start", "", "RFC3339 instant to leave, e.g. 2026-03-02T08:00:00-08:00 (default: now)")
	maxTransfers := fs.Int("max-transfers", 2, "vehicle changes allowed (0 is a single vehicle)")
	accessM := fs.Float64("access-m", transit.DefaultAccessM, "crow-flies walking range at each end, the fallback for the walking isochrone")
	accessMin := fs.Float64("access-minutes", 10, "minutes walked to the first stop and from the last, measured on streets; 0 means 10, a negative value keeps to -access-m")
	walkKMH := fs.Float64("walk-kmh", 3.2, "walking pace assumed")
	windowMin := fs.Float64("window-minutes", 240, "how far ahead to search")
	noGraph := fs.Bool("no-walk-graph", false, "measure the walking legs as straight lines instead of on streets")
	refresh := fs.Bool("refresh", false, "download and re-index the feed first")
	asJSON := fs.Bool("json", false, "print the journey as JSON")
	debug := fs.Bool("debug", false, "print one line per phase")
	_ = fs.Parse(args)

	if *from == "" || *to == "" {
		return fmt.Errorf("-from and -to are required, each as lat,lon")
	}
	fromLat, fromLon, err := parseLatLon(*from)
	if err != nil {
		return err
	}
	toLat, toLon, err := parseLatLon(*to)
	if err != nil {
		return err
	}
	graph := !*noGraph
	res, err := transitService(*debug).TransitRoute(context.Background(), api.TransitRouteRequest{
		Agency:        *agency,
		From:          api.Point{Lon: fromLon, Lat: fromLat},
		To:            api.Point{Lon: toLon, Lat: toLat},
		Start:         *startStr,
		MaxTransfers:  maxTransfers,
		AccessM:       *accessM,
		AccessMinutes: *accessMin,
		WalkKMH:       *walkKMH,
		WindowMinutes: *windowMin,
		WalkGraph:     &graph,
		Refresh:       *refresh,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
		if !res.Found || len(res.Legs) == 0 {
			return errNoRoute
		}
		return nil
	}
	// No itinerary is not an itinerary: a walk too long to be one, or a
	// schedule that does not answer, gets a line and a non-zero exit rather
	// than a route the rider would be wrong to trust.
	if !res.Found || len(res.Legs) == 0 {
		note := res.Note
		if note == "" {
			note = "no itinerary on these feeds"
		}
		fmt.Printf("no route: %s\n", note)
		return errNoRoute
	}
	// Name the operators the itinerary rides, not every feed that was searched.
	var labels []string
	seen := map[string]bool{}
	for _, leg := range res.Legs {
		if leg.Kind != "ride" || leg.AgencyLabel == "" || seen[leg.AgencyLabel] {
			continue
		}
		seen[leg.AgencyLabel] = true
		labels = append(labels, leg.AgencyLabel)
	}
	if len(labels) == 0 {
		for _, a := range res.Agencies {
			labels = append(labels, a.Label)
		}
	}
	if len(labels) == 0 {
		labels = []string{res.Agency.Label}
	}
	fmt.Printf("%s: %s -> %s\n", strings.Join(labels, " + "),
		res.Depart.Format("Mon 2006-01-02 15:04"), res.Arrive.Format("15:04"))
	fmt.Printf("  %d min, %d %s, %d %s, %.0f m on foot\n",
		res.Minutes, res.Rides, plural(res.Rides, "ride", "rides"),
		res.Transfers, plural(res.Transfers, "transfer", "transfers"), res.WalkMetres)
	for _, leg := range res.Legs {
		switch leg.Kind {
		case "walk":
			fmt.Printf("  %s  walk %-28s -> %-28s %3d min %6.0f m\n",
				leg.Start.Format("15:04"), trunc(leg.FromName, 28), trunc(leg.ToName, 28), leg.Minutes, leg.Metres)
		default:
			short := leg.RouteShortName
			if short == "" {
				short = leg.RouteLongName
			}
			fmt.Printf("  %s  %-12s %-28s -> %-28s %3d min %2d stops %s %s\n",
				leg.Start.Format("15:04"), trunc(short, 12),
				trunc(leg.FromName+" ("+leg.FromStopID+")", 28),
				trunc(leg.ToName+" ("+leg.ToStopID+")", 28),
				leg.Minutes, leg.Stops, leg.RouteTypeName, leg.Headsign)
		}
	}
	if res.Note != "" {
		fmt.Println(res.Note)
	}
	return nil
}

// errNoRoute ends a route search that found nothing, quietly: the reason has
// already been printed, and main only needs the exit status.
var errNoRoute = errors.New("no route")

// plural picks the singular or plural noun for a count.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// transitService is a Service with the transit cache configured: most of these
// verbs never touch Overture. Route does, to measure the walking legs on the
// street network, so the fetcher is there for it — a crow-flies walk at each end
// of an itinerary is the one number a rider would notice being wrong.
func transitService(debug bool) *where.Service {
	f := overture.NewFetcher(overture.FetchOptions{BlockSize: 1 << 20, Dir: cacheDir() + "/blocks"})
	svc := &where.Service{Cat: newCatalog(""), Fetch: f, IndexDir: cacheDir(), BlockDir: cacheDir() + "/blocks", TransitDir: cacheDir() + "/transit"}
	if debug {
		svc.Debug = func(format string, a ...any) { fmt.Fprintf(os.Stderr, "  · "+format+"\n", a...) }
	}
	return svc
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func runTransitAgencies(args []string) error {
	fs := flag.NewFlagSet("transit agencies", flag.ExitOnError)
	lat := fs.Float64("lat", 0, "latitude to find the authorities covering it")
	lon := fs.Float64("lon", 0, "longitude to find the authorities covering it")
	bbox := fs.String("bbox", "", "minlon,minlat,maxlon,maxlat of an area")
	q := fs.String("q", "", "name to match, e.g. LA Metro, BART, AC Transit, PATH, MTA subway")
	deprecated := fs.Bool("deprecated", false, "keep feeds the catalog marks deprecated")
	limit := fs.Int("limit", 0, "cap the results (default 10 for a place, 25 for a name)")
	refresh := fs.Bool("refresh", false, "ask GitHub for a newer feed catalog first")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	debug := fs.Bool("debug", false, "print one line per phase")
	_ = fs.Parse(args)

	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	req := api.TransitAgenciesRequest{
		Query: *q, Limit: *limit, IncludeDeprecated: *deprecated, Refresh: *refresh,
	}
	if set["lat"] || set["lon"] {
		if !set["lat"] || !set["lon"] {
			return fmt.Errorf("transit agencies: pass both -lat and -lon")
		}
		req.Point = &api.Point{Lon: *lon, Lat: *lat}
	}
	if *bbox != "" {
		req.BBox = splitFloats(*bbox)
		if len(req.BBox) != 4 {
			return fmt.Errorf("transit agencies: -bbox wants minlon,minlat,maxlon,maxlat")
		}
	}
	res, err := transitService(*debug).TransitAgencies(context.Background(), req)
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
		return nil
	}
	fmt.Printf("%d of %d catalog feeds match  (catalog %s)\n", len(res.Agencies), res.CatalogSources, res.CatalogDir)
	for _, a := range res.Agencies {
		fmt.Printf("  %-10s %s", a.ID, a.Label)
		if a.Municipality != "" {
			fmt.Printf("  %s, %s", a.Municipality, a.Subdivision)
		}
		fmt.Println()
		fmt.Printf("             box %.4f,%.4f..%.4f,%.4f  %s\n", a.BBox[0], a.BBox[1], a.BBox[2], a.BBox[3], a.Status)
		if a.Indexed {
			fmt.Printf("             indexed  %d stops  %d routes  %d trips  service %s..%s  %s\n",
				a.Stops, a.Routes, a.Trips, a.ServiceStart, a.ServiceEnd, a.Timezone)
		} else if a.Cached {
			fmt.Printf("             cached, not indexed yet\n")
		} else {
			fmt.Printf("             not cached: `whereami transit feed -agency %s` fetches it\n", a.ID)
		}
		if a.NeedsKey {
			fmt.Printf("             needs an API key: %s\n", a.AuthInfo)
		}
		if a.PortalPage != "" {
			fmt.Printf("             own portal: %s\n", a.PortalPage)
		}
	}
	if res.Note != "" {
		fmt.Println(res.Note)
	}
	return nil
}

func runTransitFeed(args []string) error {
	fs := flag.NewFlagSet("transit feed", flag.ExitOnError)
	agency := fs.String("agency", "", "agency id (mdb-29) or a name (LA Metro)")
	refresh := fs.Bool("refresh", false, "download the feed again")
	rebuild := fs.Bool("rebuild", false, "re-index the cached zip")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	debug := fs.Bool("debug", false, "print one line per phase")
	_ = fs.Parse(args)
	res, err := transitService(*debug).TransitFeed(context.Background(), api.TransitFeedRequest{
		Agency: *agency, Refresh: *refresh, Rebuild: *rebuild,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
		return nil
	}
	fmt.Printf("%s (%s)\n", res.Agency.Label, res.Agency.ID)
	fmt.Printf("  feed %s\n", res.Agency.FeedURL)
	if res.Agency.FeedNote != "" {
		fmt.Printf("  note %s\n", res.Agency.FeedNote)
	}
	if res.Agency.FeedBytes > 0 {
		fmt.Printf("  zip  %.1f MB  downloaded %s\n", float64(res.Agency.FeedBytes)/1e6, res.Agency.DownloadedAt)
	}
	fmt.Printf("  index %d stops  %d routes  %d trips  service %s..%s  %s\n",
		res.Agency.Stops, res.Agency.Routes, res.Agency.Trips,
		res.Agency.ServiceStart, res.Agency.ServiceEnd, res.Agency.Timezone)
	fmt.Printf("  %s  (%d ms)\n", res.Agency.FeedDir, res.ElapsedMS)
	if res.Note != "" {
		fmt.Println(res.Note)
	}
	return nil
}

func runTransitStops(args []string) error {
	fs := flag.NewFlagSet("transit stops", flag.ExitOnError)
	agency := fs.String("agency", "", "agency id (mdb-29) or a name (LA Metro)")
	q := fs.String("q", "", "stop name, code or id text")
	lat := fs.Float64("lat", 0, "latitude to search around")
	lon := fs.Float64("lon", 0, "longitude to search around")
	radius := fs.Float64("radius", 500, "radius around the point, meters")
	bbox := fs.String("bbox", "", "minlon,minlat,maxlon,maxlat")
	limit := fs.Int("limit", 20, "results to print")
	lines := fs.Bool("lines", true, "list the routes serving each stop")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	debug := fs.Bool("debug", false, "print one line per phase")
	_ = fs.Parse(args)

	req := api.TransitStopsRequest{Agency: *agency, Query: *q, Limit: *limit, RadiusM: *radius, WithLines: lines}
	if *lat != 0 || *lon != 0 {
		req.Point = &api.Point{Lon: *lon, Lat: *lat}
	}
	if *bbox != "" {
		req.BBox = splitFloats(*bbox)
		if len(req.BBox) != 4 {
			return fmt.Errorf("transit stops: -bbox wants minlon,minlat,maxlon,maxlat")
		}
	}
	res, err := transitService(*debug).TransitStops(context.Background(), req)
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
		return nil
	}
	fmt.Printf("%d stops in %s (%s)\n", res.Count, res.Agency.Label, res.Agency.ID)
	for _, st := range res.Stops {
		fmt.Printf("  %-16s %-38s", st.ID, trunc(st.Name, 38))
		if st.Code != "" {
			fmt.Printf(" [%s]", st.Code)
		}
		if st.DistanceM > 0 {
			fmt.Printf(" %6.0f m", st.DistanceM)
		}
		fmt.Println()
		for _, l := range st.Lines {
			note := ""
			switch {
			case l.Pickup && !l.Dropoff:
				note = "  (pick up only)"
			case !l.Pickup && l.Dropoff:
				note = "  (drop off only)"
			}
			fmt.Printf("        %-10s %-30s %s%s\n", trunc(l.ShortName, 10), trunc(l.Label, 30), l.TypeName, note)
		}
	}
	if res.Note != "" {
		fmt.Println(res.Note)
	}
	return nil
}

func runTransitDepartures(args []string) error {
	fs := flag.NewFlagSet("transit departures", flag.ExitOnError)
	agency := fs.String("agency", "", "agency id (mdb-29) or a name (LA Metro)")
	stop := fs.String("stop", "", "stop id from `whereami transit stops`")
	at := fs.String("at", "", "RFC3339 instant to look from, e.g. 2026-03-02T07:50:00-08:00 (default: now)")
	minutes := fs.Float64("minutes", 90, "how far ahead to look")
	limit := fs.Int("limit", 20, "events to print")
	mode := fs.String("mode", "departures", "departures, arrivals or all")
	route := fs.String("route", "", "only one line's calls: route id, short name or long name")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	debug := fs.Bool("debug", false, "print one line per phase")
	_ = fs.Parse(args)
	res, err := transitService(*debug).TransitDepartures(context.Background(), api.TransitDeparturesRequest{
		Agency: *agency, StopID: *stop, At: *at, Minutes: *minutes, Limit: *limit, Mode: *mode,
		Route: *route,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(res)
		return nil
	}
	fmt.Printf("%s (%s) at %s, %s: %d %s\n", res.Stop.Name, res.Stop.ID,
		res.At.Format("Mon 2006-01-02 15:04"), spanText(res.At, res.Until),
		res.Count, res.Mode)
	for _, e := range res.Events {
		when := e.Departure
		if !e.Pickup {
			when = e.Arrival
		}
		note := ""
		switch {
		case e.Pickup && !e.Dropoff:
			note = "  (pick up only)"
		case !e.Pickup && e.Dropoff:
			note = "  (drop off only)"
		}
		short, dest := e.RouteShortName, e.Headsign
		if short == "" {
			short = e.RouteLongName
		}
		if dest == "" {
			dest = e.RouteLongName
		}
		fmt.Printf("  %s  %-8s %-26s %-9s %3d min%s\n", when.Format("15:04"),
			trunc(short, 8), trunc(dest, 26), e.RouteTypeName, e.MinutesAway, note)
	}
	if res.Note != "" {
		fmt.Println(res.Note)
	}
	return nil
}

// spanText renders "from to", with the date on the end when it is another day.
func spanText(from, to time.Time) string {
	if from.Format("2006-01-02") == to.Format("2006-01-02") {
		return from.Format("15:04") + "-" + to.Format("15:04")
	}
	return from.Format("15:04") + " to " + to.Format("Mon 15:04")
}

func splitFloats(s string) []float64 {
	var out []float64
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var f float64
		if _, err := fmt.Sscanf(p, "%f", &f); err == nil {
			out = append(out, f)
		}
	}
	return out
}
