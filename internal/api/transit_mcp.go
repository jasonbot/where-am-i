package api

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Transit tool inputs are flattened the way the rest of the tools are: scalars
// an LLM can fill, and a bbox as "minlon,minlat,maxlon,maxlat".

type TransitAgenciesInput struct {
	Lat               *float64 `json:"lat,omitempty" jsonschema:"latitude to find the authorities covering it"`
	Lon               *float64 `json:"lon,omitempty" jsonschema:"longitude to find the authorities covering it"`
	BBox              string   `json:"bbox,omitempty" jsonschema:"minlon,minlat,maxlon,maxlat to find the authorities covering an area"`
	Query             string   `json:"q,omitempty" jsonschema:"name to match instead of a place, e.g. LA Metro, BART, AC Transit, PATH, MTA subway"`
	IncludeDeprecated bool     `json:"include_deprecated,omitempty" jsonschema:"keep feeds the catalog marks deprecated"`
	Limit             int      `json:"limit,omitempty" jsonschema:"default 10 for a place, 25 for a name"`
	Refresh           bool     `json:"refresh,omitempty" jsonschema:"fetch the feed catalog again before answering"`
}

type TransitFeedInput struct {
	Agency  string `json:"agency" jsonschema:"agency id from transit_agencies, e.g. mdb-29, or a name such as LA Metro"`
	Refresh bool   `json:"refresh,omitempty" jsonschema:"download the feed again"`
	Rebuild bool   `json:"rebuild,omitempty" jsonschema:"re-index the cached zip"`
}

type TransitStopsInput struct {
	Agency    string   `json:"agency" jsonschema:"agency id from transit_agencies, e.g. mdb-29, or a name such as LA Metro"`
	Query     string   `json:"q,omitempty" jsonschema:"stop name, stop code or stop id text"`
	Lat       *float64 `json:"lat,omitempty" jsonschema:"latitude to search around"`
	Lon       *float64 `json:"lon,omitempty" jsonschema:"longitude to search around"`
	RadiusM   float64  `json:"radius_m,omitempty" jsonschema:"radius around the point, default 500 m"`
	BBox      string   `json:"bbox,omitempty" jsonschema:"minlon,minlat,maxlon,maxlat"`
	Limit     int      `json:"limit,omitempty" jsonschema:"default 20, max 200"`
	WithLines *bool    `json:"with_lines,omitempty" jsonschema:"include the routes at each stop, default true"`
}

type TransitDeparturesInput struct {
	Agency  string  `json:"agency" jsonschema:"agency id from transit_agencies, e.g. mdb-29, or a name such as LA Metro"`
	StopID  string  `json:"stop_id" jsonschema:"stop id from transit_stops"`
	At      string  `json:"at,omitempty" jsonschema:"RFC3339 instant to look from, e.g. 2026-03-02T07:50:00-08:00; empty means now"`
	Minutes float64 `json:"minutes,omitempty" jsonschema:"how far ahead to look, default 90, max 1440"`
	Limit   int     `json:"limit,omitempty" jsonschema:"default 20, max 200"`
	Mode    string  `json:"mode,omitempty" jsonschema:"departures (boards here, default), arrivals (sets down here) or all"`
	Route   string  `json:"route,omitempty" jsonschema:"only this line's calls: route id, short name such as 38, or long name"`
}

type TransitRouteInput struct {
	Agency        string  `json:"agency,omitempty" jsonschema:"agency id from transit_agencies, e.g. mdb-29, or a name such as LA Metro, or a comma-separated list; empty searches every feed covering both ends"`
	FromLat       float64 `json:"from_lat" jsonschema:"latitude of the origin"`
	FromLon       float64 `json:"from_lon" jsonschema:"longitude of the origin"`
	ToLat         float64 `json:"to_lat" jsonschema:"latitude of the destination"`
	ToLon         float64 `json:"to_lon" jsonschema:"longitude of the destination"`
	Start         string  `json:"start,omitempty" jsonschema:"RFC3339 departure instant, e.g. 2026-03-02T08:00:00-08:00; empty means now"`
	MaxTransfers  *int    `json:"max_transfers,omitempty" jsonschema:"vehicle changes allowed, default 2, 0 for a single vehicle"`
	AccessM       float64 `json:"access_m,omitempty" jsonschema:"crow-flies walking range at each end, default 1600 m; the fallback for the walking isochrone"`
	AccessMinutes float64 `json:"access_minutes,omitempty" jsonschema:"minutes walked to the first stop and from the last, default 10, measured on streets"`
	WalkKMH       float64 `json:"walk_kmh,omitempty" jsonschema:"walking pace assumed, default 3.2 km/h"`
	WindowMinutes float64 `json:"window_minutes,omitempty" jsonschema:"how far ahead to search, default 240 minutes"`
	WalkGraph     *bool   `json:"walk_graph,omitempty" jsonschema:"walk the legs on streets (default true) rather than crow-flies"`
	Refresh       bool    `json:"refresh,omitempty" jsonschema:"download and re-index the feed first"`
}

// registerTransitTools adds the transit tools to the MCP server.
func registerTransitTools(s *mcp.Server, svc Service) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "transit_agencies",
		Description: "Find the transit authorities whose GTFS coverage covers a place, or whose name matches. " +
			"This is the entry point for transit: it returns an agency id such as mdb-29 (LA Metro), mdb-53 (BART), " +
			"mdb-516 (NYC Subway), each with its coverage box and whether its feed is already cached and indexed. " +
			"The feed catalog is a source archive of MobilityData/mobility-database-catalogs, downloaded on first use.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TransitAgenciesInput) (*mcp.CallToolResult, TransitAgenciesResult, error) {
		req := TransitAgenciesRequest{
			Query: in.Query, Limit: in.Limit,
			IncludeDeprecated: in.IncludeDeprecated, Refresh: in.Refresh,
			BBox: splitFloats(in.BBox),
		}
		if in.Lat != nil && in.Lon != nil {
			req.Point = &Point{Lon: *in.Lon, Lat: *in.Lat}
		}
		res, err := svc.TransitAgencies(ctx, req)
		if err != nil {
			return errorResult(err), TransitAgenciesResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d of %d catalog feeds match\n", len(res.Agencies), res.CatalogSources)
		for _, a := range res.Agencies {
			fmt.Fprintf(&b, "  %s  %s", a.ID, a.Label)
			if a.Municipality != "" {
				fmt.Fprintf(&b, " (%s, %s)", a.Municipality, a.Subdivision)
			}
			b.WriteString("\n")
			if a.Indexed {
				fmt.Fprintf(&b, "    indexed: %d stops, %d routes, %d trips, service %s..%s\n",
					a.Stops, a.Routes, a.Trips, a.ServiceStart, a.ServiceEnd)
			} else if a.Cached {
				b.WriteString("    feed cached, not indexed yet\n")
			} else {
				b.WriteString("    not cached; transit_stops or transit_feed fetches it\n")
			}
			if a.NeedsKey {
				fmt.Fprintf(&b, "    needs an API key: %s\n", a.AuthInfo)
			}
		}
		if res.Note != "" {
			b.WriteString(res.Note)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "transit_feed",
		Description: "Download one authority's GTFS feed and build its stop and schedule index, ahead of a search. " +
			"transit_stops and transit_departures do this on first use anyway; call it when you want the download " +
			"and the index build to happen deliberately (a big feed takes seconds to a minute).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TransitFeedInput) (*mcp.CallToolResult, TransitFeedResult, error) {
		res, err := svc.TransitFeed(ctx, TransitFeedRequest{Agency: in.Agency, Refresh: in.Refresh, Rebuild: in.Rebuild})
		if err != nil {
			return errorResult(err), TransitFeedResult{}, nil
		}
		text := fmt.Sprintf("%s: %d stops, %d routes, %d trips, service %s..%s, in %d ms",
			res.Agency.Label, res.Agency.Stops, res.Agency.Routes, res.Agency.Trips,
			res.Agency.ServiceStart, res.Agency.ServiceEnd, res.ElapsedMS)
		if res.Note != "" {
			text += "\n" + res.Note
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "transit_stops",
		Description: "Search one transit authority's stops by name, by point and radius, or by bounding box. " +
			"Each stop carries its id, which transit_departures takes, and the lines serving it with their " +
			"pickup/dropoff rule at that stop. The first call on an authority downloads and indexes its feed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TransitStopsInput) (*mcp.CallToolResult, TransitStopsResult, error) {
		req := TransitStopsRequest{
			Agency: in.Agency, Query: in.Query, RadiusM: in.RadiusM,
			Limit: in.Limit, WithLines: in.WithLines, BBox: splitFloats(in.BBox),
		}
		if in.Lat != nil && in.Lon != nil {
			req.Point = &Point{Lon: *in.Lon, Lat: *in.Lat}
		}
		res, err := svc.TransitStops(ctx, req)
		if err != nil {
			return errorResult(err), TransitStopsResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d stops in %s\n", res.Count, res.Agency.Label)
		for _, st := range res.Stops {
			fmt.Fprintf(&b, "  %s  %s", st.ID, st.Name)
			if st.Code != "" {
				fmt.Fprintf(&b, " [%s]", st.Code)
			}
			if st.DistanceM > 0 {
				fmt.Fprintf(&b, "  %.0f m", st.DistanceM)
			}
			b.WriteString("\n")
			if len(st.Lines) > 0 {
				var names []string
				for _, l := range st.Lines {
					n := l.Label
					switch {
					case l.Pickup && !l.Dropoff:
						n += " (pick up only)"
					case !l.Pickup && l.Dropoff:
						n += " (drop off only)"
					}
					names = append(names, n)
				}
				fmt.Fprintf(&b, "    %s\n", strings.Join(names, ", "))
			}
		}
		if res.Note != "" {
			b.WriteString(res.Note)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "transit_departures",
		Description: "List the scheduled calls at one stop from a moment on: departures that pick up there (the " +
			"default), arrivals that set down there (mode=arrivals), or both. Each event says whether boarding and " +
			"alighting are allowed, because many stops are pick-up-only or drop-off-only. Times are the feed's own; " +
			"this is the published schedule, not live vehicle positions.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TransitDeparturesInput) (*mcp.CallToolResult, TransitDeparturesResult, error) {
		res, err := svc.TransitDepartures(ctx, TransitDeparturesRequest{
			Agency: in.Agency, StopID: in.StopID, At: in.At,
			Minutes: in.Minutes, Limit: in.Limit, Mode: in.Mode, Route: in.Route,
		})
		if err != nil {
			return errorResult(err), TransitDeparturesResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s at %s, %s-%s: %d %s\n",
			res.Stop.Name, res.Stop.ID,
			res.At.Format("Mon 2006-01-02 15:04"), res.Until.Format("15:04"),
			res.Count, res.Mode)
		for _, e := range res.Events {
			when := e.Departure
			if !e.Pickup {
				when = e.Arrival
			}
			flags := ""
			switch {
			case e.Pickup && !e.Dropoff:
				flags = " (pick up only)"
			case !e.Pickup && e.Dropoff:
				flags = " (drop off only)"
			}
			short, dest := e.RouteShortName, e.Headsign
			if short == "" {
				short = e.RouteLongName
			}
			if dest == "" {
				dest = e.RouteLongName
			}
			fmt.Fprintf(&b, "  %s  %-8s %-24s %s%s  in %d min\n",
				when.Format("15:04"), short, dest, e.RouteTypeName, flags, e.MinutesAway)
		}
		if res.Note != "" {
			b.WriteString(res.Note)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "transit_route",
		Description: "Plan a door-to-door journey on one authority's published schedule: leave a moment, catch " +
			"the quickest combination of vehicles, walking between stops where that helps. Returns the legs in " +
			"order, each with its own start and arrive time, the line and headsign for a ride, and the walk for a " +
			"transfer; the total, the walk metres and how many changes it takes. It answers with the walk alone " +
			"(rides=0) when waiting does not pay. This is the schedule, not live vehicle positions, so a delay in " +
			"the street is not in it. The stops it can board at are the ones within a ten-minute walk of each end, " +
			"measured on streets (access_minutes); when the streets reach none it falls back to a crow-flies " +
			"access_m range, and access_walk says which it used. One feed per request: statewide and cross-border " +
			"trips need one call per authority.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TransitRouteInput) (*mcp.CallToolResult, TransitRouteResult, error) {
		req := TransitRouteRequest{
			Agency:        in.Agency,
			Agencies:      splitList(in.Agency),
			From:          Point{Lon: in.FromLon, Lat: in.FromLat},
			To:            Point{Lon: in.ToLon, Lat: in.ToLat},
			Start:         in.Start,
			MaxTransfers:  in.MaxTransfers,
			AccessM:       in.AccessM,
			AccessMinutes: in.AccessMinutes,
			WalkKMH:       in.WalkKMH,
			WalkGraph:     in.WalkGraph,
			WindowMinutes: in.WindowMinutes,
			Refresh:       in.Refresh,
		}
		res, err := svc.TransitRoute(ctx, req)
		if err != nil {
			return errorResult(err), TransitRouteResult{}, nil
		}
		var b strings.Builder
		// Name the operators ridden, not every feed the search looked at.
		var labels []string
		seen := map[string]bool{}
		for _, leg := range res.Legs {
			if leg.Kind == "ride" && leg.AgencyLabel != "" && !seen[leg.AgencyLabel] {
				seen[leg.AgencyLabel] = true
				labels = append(labels, leg.AgencyLabel)
			}
		}
		if len(labels) == 0 {
			for _, a := range res.Agencies {
				labels = append(labels, a.Label)
			}
		}
		who := strings.Join(labels, " + ")
		if who == "" {
			who = res.Agency.Label
		}
		fmt.Fprintf(&b, "%s: %.5f,%.5f -> %.5f,%.5f, %s to %s (%d min, %d %s, %d %s, %.0f m on foot)\n",
			who, res.From.Lat, res.From.Lon, res.To.Lat, res.To.Lon,
			res.Depart.Format("Mon 15:04"), res.Arrive.Format("15:04"),
			res.Minutes, res.Rides, plural(res.Rides, "ride", "rides"),
			res.Transfers, plural(res.Transfers, "transfer", "transfers"), res.WalkMetres)
		for _, leg := range res.Legs {
			switch leg.Kind {
			case "walk":
				fmt.Fprintf(&b, "  %s  walk %-20s -> %-20s %d min, %.0f m\n",
					leg.Start.Format("15:04"), leg.FromName, leg.ToName, leg.Minutes, leg.Metres)
			default:
				line := leg.RouteShortName
				if line == "" {
					line = leg.RouteLongName
				}
				fmt.Fprintf(&b, "  %s  %-10s %-20s -> %-20s %d min (%d stops, %s)\n",
					leg.Start.Format("15:04"), line, leg.FromName+" ("+leg.FromStopID+")",
					leg.ToName+" ("+leg.ToStopID+")", leg.Minutes, leg.Stops, leg.RouteTypeName)
			}
		}
		if res.Note != "" {
			b.WriteString(res.Note + "\n")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})
}

// plural picks the singular or plural noun for a count.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
