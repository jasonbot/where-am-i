package api

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tool inputs are flattened lon/lat pairs rather than nested objects: an LLM
// filling in a JSON schema does better with scalars.

type WhoAmIInput struct {
	Lat         float64 `json:"lat" jsonschema:"latitude of the fix"`
	Lon         float64 `json:"lon" jsonschema:"longitude of the fix"`
	NearRadiusM float64 `json:"near_radius_m,omitempty" jsonschema:"how far to look for nearby neighbourhoods, default 5000 m"`
	Lang        string  `json:"lang,omitempty" jsonschema:"preferred name languages, comma separated, e.g. ml,en"`
}

type ReverseInput struct {
	Lat     float64 `json:"lat" jsonschema:"latitude of the fix"`
	Lon     float64 `json:"lon" jsonschema:"longitude of the fix"`
	RadiusM float64 `json:"radius_m,omitempty" jsonschema:"search radius in meters, default 200, max 2000"`
	Limit   int     `json:"limit,omitempty"`
}

type GeocodeInput struct {
	Query  string   `json:"q" jsonschema:"a place name or an address, e.g. Kuthuparamba, or 599 MacArthur Blvd, San Leandro, CA"`
	Lang   string   `json:"lang,omitempty" jsonschema:"preferred name languages, comma separated, e.g. ml,en"`
	Lat    *float64 `json:"lat,omitempty" jsonschema:"focus latitude, to search addresses near a point"`
	Lon    *float64 `json:"lon,omitempty" jsonschema:"focus longitude"`
	Radius float64  `json:"radius_m,omitempty" jsonschema:"search radius around the focus, default 25000 m"`
	Limit  int      `json:"limit,omitempty"`
}

type POIInput struct {
	Lat        *float64 `json:"lat,omitempty" jsonschema:"centre latitude, with lon and radius_m"`
	Lon        *float64 `json:"lon,omitempty" jsonschema:"centre longitude"`
	RadiusM    float64  `json:"radius_m,omitempty" jsonschema:"search radius in meters, default 250, max 50000"`
	Polygon    string   `json:"polygon,omitempty" jsonschema:"GeoJSON Polygon or MultiPolygon to search instead of a radius"`
	Categories []string `json:"categories,omitempty" jsonschema:"category names such as coffee_shop or restaurant; matches the whole taxonomy hierarchy"`
	Limit      int      `json:"limit,omitempty"`
	OpenOnly   bool     `json:"open_only,omitempty"`
	Name       string   `json:"name,omitempty" jsonschema:"only places whose name contains this text, e.g. Koolfi"`
	Near       string   `json:"near,omitempty" jsonschema:"a place name to search around instead of lat/lon, e.g. Oakland or Portugal"`
	Code       string   `json:"code,omitempty" jsonschema:"an airport IATA or ICAO code to search around, e.g. ONT"`
	Detail     bool     `json:"detail,omitempty" jsonschema:"also return address, website and phone (more expensive)"`
}

type CategorySearchInput struct {
	Query   string `json:"q,omitempty" jsonschema:"term matched against category and display names, e.g. dive"`
	Parent  string `json:"parent,omitempty" jsonschema:"only categories directly under this one, e.g. food_and_drink"`
	Basic   bool   `json:"basic,omitempty" jsonschema:"only basic categories, the 298 values basic_category takes"`
	Depth   int    `json:"depth,omitempty" jsonschema:"with no q or parent: 0 lists the 13 roots, n lists everything at or above depth n"`
	Limit   int    `json:"limit,omitempty" jsonschema:"default 50, max 500"`
	Refresh bool   `json:"refresh,omitempty" jsonschema:"refetch the published taxonomy before answering"`
}

type CategoryGetInput struct {
	Name string `json:"name" jsonschema:"exact category name, e.g. dive_bar"`
}

type GeometryInput struct {
	Op   string `json:"op" jsonschema:"buffer, intersect, union: difference, simplify or measure"`
	A    string `json:"a,omitempty" jsonschema:"GeoJSON geometry, Feature or FeatureCollection"`
	ARef string `json:"a_ref,omitempty" jsonschema:"a ref from an earlier result (geo_...), instead of a"`
	B    string `json:"b,omitempty" jsonschema:"second geometry for intersect/union/difference"`
	BRef string `json:"b_ref,omitempty" jsonschema:"a ref for the second geometry"`
	// Any one of these ids can stand in for "a", with the hint point.
	DivisionID string   `json:"division_id,omitempty" jsonschema:"Overture division id from where_am_i"`
	PlaceID    string   `json:"place_id,omitempty" jsonschema:"GERS place id from poi_search"`
	Handle     string   `json:"handle,omitempty" jsonschema:"a handle from any result, e.g. ove:place:<id>;9q8xh2j — carries its own hint"`
	AddressID  string   `json:"address_id,omitempty" jsonschema:"address id from reverse_geocode"`
	HintLat    *float64 `json:"hint_lat,omitempty" jsonschema:"the feature's latitude; required with any id"`
	HintLon    *float64 `json:"hint_lon,omitempty" jsonschema:"the feature's longitude; required with any id"`
	Meters     float64  `json:"meters,omitempty" jsonschema:"buffer distance or simplify tolerance in metres"`
	ToleranceM float64  `json:"tolerance_m,omitempty" jsonschema:"max deviation from a true circle in metres; default 0.5% of the buffer distance"`
}

type StatsInput struct {
	Lat        *float64 `json:"lat,omitempty" jsonschema:"centre latitude, with lon and radius_m"`
	Lon        *float64 `json:"lon,omitempty" jsonschema:"centre longitude"`
	RadiusM    float64  `json:"radius_m,omitempty" jsonschema:"radius in meters, default 250"`
	Polygon    string   `json:"polygon,omitempty" jsonschema:"GeoJSON Polygon or MultiPolygon to count inside"`
	PolygonRef string   `json:"polygon_ref,omitempty" jsonschema:"a ref from an earlier result (geo_...), instead of polygon"`
	DivisionID string   `json:"division_id,omitempty" jsonschema:"Overture division id to count inside, with lat/lon as a hint"`
	PlaceID    string   `json:"place_id,omitempty" jsonschema:"count inside the polygon of this place's division? usually division_id is what you want"`
	Categories []string `json:"categories,omitempty" jsonschema:"optional category filter"`
	Name       string   `json:"name,omitempty" jsonschema:"optional name filter"`
	Limit      int      `json:"limit,omitempty"`
	OpenOnly   bool     `json:"open_only,omitempty"`
}

type RouteInput struct {
	FromLat float64 `json:"from_lat" jsonschema:"latitude of the start"`
	FromLon float64 `json:"from_lon" jsonschema:"longitude of the start"`
	ToLat   float64 `json:"to_lat" jsonschema:"latitude of the destination"`
	ToLon   float64 `json:"to_lon" jsonschema:"longitude of the destination"`
	Mode    string  `json:"mode,omitempty" jsonschema:"walk, bike or drive; default drive"`
	// MaxLoads bounds the widening loop; each load pulls the row groups around
	// one point.
	MaxLoads int `json:"max_loads,omitempty" jsonschema:"maximum row-group loads before giving up, default 12"`
	// Weight is a JavaScript weight(t) -> multiplier on travel time, to steer the
	// route away from something or toward it. It may return {weight, seconds}
	// instead, where seconds is how long the segment takes.
	Weight string `json:"weight,omitempty" jsonschema:"JavaScript defining weight(t) -> a multiplier on travel time, or {weight, seconds}"`
	// Start is the departure time, RFC 3339. With it, the clock advances along
	// the route and each leg carries its own start and arrive time.
	Start string `json:"start,omitempty" jsonschema:"RFC 3339 departure time, e.g. 2026-07-04T17:30:00-07:00; gives the route a clock"`
}

type IsochroneInput struct {
	Lat     float64 `json:"lat" jsonschema:"latitude of the origin"`
	Lon     float64 `json:"lon" jsonschema:"longitude of the origin"`
	Minutes float64 `json:"minutes,omitempty" jsonschema:"time budget in minutes, default 10"`
	Mode    string  `json:"mode,omitempty" jsonschema:"walk, bike or drive; default walk"`
}

type ScanInput struct {
	Lat        *float64 `json:"lat,omitempty" jsonschema:"centre latitude, with lon and radius_m"`
	Lon        *float64 `json:"lon,omitempty" jsonschema:"centre longitude"`
	RadiusM    float64  `json:"radius_m,omitempty" jsonschema:"radius around the centre, default 5000 m, capped at 200 km"`
	BBox       string   `json:"bbox,omitempty" jsonschema:"minlon,minlat,maxlon,maxlat to sweep instead of a centre"`
	Names      []string `json:"names" jsonschema:"name substrings to match, e.g. denny's or la quinta"`
	Categories []string `json:"categories,omitempty" jsonschema:"narrow matches to a category or its children"`
	Theme      string   `json:"theme,omitempty" jsonschema:"places by default"`
	Type       string   `json:"type,omitempty" jsonschema:"place by default"`
	Workers    int      `json:"workers,omitempty" jsonschema:"row groups in flight, default 6"`
	Limit      int      `json:"limit,omitempty" jsonschema:"cap the matches returned; default 200, 0 for all"`
}

type ThemeInfoInput struct {
	Theme string `json:"theme,omitempty" jsonschema:"places by default"`
	Type  string `json:"type,omitempty" jsonschema:"place by default"`
}

type TileInput struct {
	Lat     float64  `json:"lat" jsonschema:"point latitude"`
	Lon     float64  `json:"lon" jsonschema:"point longitude"`
	Theme   string   `json:"theme,omitempty" jsonschema:"divisions by default; places and addresses also exist"`
	MaxZoom int      `json:"max_zoom,omitempty" jsonschema:"stop the zoom walk here, default 13"`
	Scan    int      `json:"scan,omitempty" jsonschema:"list every non-empty tile at this zoom instead"`
	AtLat   *float64 `json:"at_lat,omitempty" jsonschema:"latitude to test polygon containment against"`
	AtLon   *float64 `json:"at_lon,omitempty" jsonschema:"longitude to test polygon containment against"`
	Props   bool     `json:"props,omitempty" jsonschema:"include the first feature's properties per layer"`
	Names   bool     `json:"names,omitempty" jsonschema:"include the feature names per layer"`
	Full    bool     `json:"full,omitempty" jsonschema:"keep property values untruncated"`
}

type WarmInput struct {
	Lat          *float64 `json:"lat,omitempty" jsonschema:"centre latitude, with lon and radius_m"`
	Lon          *float64 `json:"lon,omitempty" jsonschema:"centre longitude"`
	RadiusM      float64  `json:"radius_m,omitempty" jsonschema:"radius around the centre, default 5000 m, capped at 200 km"`
	BBox         string   `json:"bbox,omitempty" jsonschema:"minlon,minlat,maxlon,maxlat instead of a centre"`
	Divisions    bool     `json:"divisions,omitempty" jsonschema:"warm division tiles; all three false warms every layer"`
	Places       bool     `json:"places,omitempty" jsonschema:"warm place row groups"`
	Addresses    bool     `json:"addresses,omitempty" jsonschema:"warm address row groups"`
	MaxRowGroups int      `json:"max_row_groups,omitempty" jsonschema:"row groups per file; 0 takes every one intersecting the region"`
}

type PruneInput struct {
	MaxMB       int64  `json:"max_mb,omitempty" jsonschema:"keep the cache under this many MB; 0 = no size cap"`
	Release     string `json:"release,omitempty" jsonschema:"keep only this release's blocks; empty means the current release"`
	AllReleases bool   `json:"all_releases,omitempty" jsonschema:"keep every release, so only the size cap applies"`
	// DryRun is a pointer so that omitting it means "just report": an agent
	// must say dry_run:false to really delete files. The CLI and REST keep the
	// other default, where prune reaps unless -dry-run is passed.
	DryRun *bool `json:"dry_run,omitempty" jsonschema:"report what would go and remove nothing; defaults to true here, so pass false to really delete"`
}

type IndexInput struct {
	Release   string   `json:"release,omitempty" jsonschema:"pin an Overture release; empty means the current one"`
	Languages []string `json:"languages,omitempty" jsonschema:"BCP-47 tags to keep localized names for, e.g. en,ml,zh-Hans; default en"`
}

type BenchInput struct {
	Lat          float64 `json:"lat" jsonschema:"latitude of the query centre"`
	Lon          float64 `json:"lon" jsonschema:"longitude of the query centre"`
	RadiusM      float64 `json:"radius_m,omitempty" jsonschema:"radius in meters, default 500"`
	Category     string  `json:"category,omitempty" jsonschema:"category filter (basic_category or taxonomy.primary)"`
	Limit        int     `json:"limit,omitempty" jsonschema:"results to return, default 8"`
	MaxRowGroups int     `json:"max_row_groups,omitempty" jsonschema:"row groups per file, default 12"`
}

type HealthInput struct{}

// MCPServer builds the stdio MCP server over the same operations the CLI and the
// REST API expose.
// bboxText renders a four-element bounding box, or "" when the result carries
// none, so a summary line never indexes past the end.
func bboxText(b []float64) string {
	if len(b) != 4 {
		return ""
	}
	return fmt.Sprintf("[%.4f,%.4f,%.4f,%.4f]", b[0], b[1], b[2], b[3])
}

func MCPServer(svc Service) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "whereami", Version: "0.3.0"}, nil)

	mcp.AddTool(s, &mcp.Tool{
		Name:        "where_am_i",
		Description: "Report where a coordinate is: the country, region, county, city and neighbourhood it is inside, plus the nearest neighbourhoods. Use it whenever someone asks 'where am I' or what a coordinate belongs to.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in WhoAmIInput) (*mcp.CallToolResult, WhoAmIResult, error) {
		res, err := svc.WhoAmI(ctx, WhoAmIRequest{Point: Point{Lon: in.Lon, Lat: in.Lat}, NearRadiusM: in.NearRadiusM, Lang: in.Lang})
		if err != nil {
			return errorResult(err), WhoAmIResult{}, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: res.Label}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "reverse_geocode",
		Description: "Find the nearest street address to a coordinate and the administrative areas around it.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ReverseInput) (*mcp.CallToolResult, ReverseResult, error) {
		res, err := svc.Reverse(ctx, ReverseRequest{Point: Point{Lon: in.Lon, Lat: in.Lat}, RadiusM: in.RadiusM, Limit: in.Limit})
		if err != nil {
			return errorResult(err), ReverseResult{}, nil
		}
		text := "no address within the radius"
		if res.Address != nil {
			text = fmt.Sprintf("%s (%.0f m away)", res.Address.Label, res.NearestM)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "geocode",
		Description: "Resolve a place name or street address to coordinates. Place names work worldwide; street addresses need a focus point near them.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GeocodeInput) (*mcp.CallToolResult, GeocodeResult, error) {
		req := GeocodeRequest{Query: in.Query, Radius: in.Radius, Limit: in.Limit, Lang: in.Lang}
		if in.Lat != nil && in.Lon != nil {
			req.Focus = &Point{Lon: *in.Lon, Lat: *in.Lat}
		}
		res, err := svc.Geocode(ctx, req)
		if err != nil {
			return errorResult(err), GeocodeResult{}, nil
		}
		var b strings.Builder
		for _, h := range res.Hits {
			fmt.Fprintf(&b, "%s (%.5f,%.5f)\n", h.Label, h.Point.Lat, h.Point.Lon)
		}
		if b.Len() == 0 {
			b.WriteString("no match")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "poi_search",
		Description: "Search points of interest by radius around a point, inside a GeoJSON polygon, or around a named place (near) or an airport code (code) when you have no coordinates. Optional category filter matches the whole taxonomy, so 'restaurant' also finds a 'barbecue_restaurant'; any name from category_search works.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in POIInput) (*mcp.CallToolResult, POIResult, error) {
		req := POIRequest{RadiusM: in.RadiusM, Categories: in.Categories, Limit: in.Limit, OpenOnly: in.OpenOnly, Detail: in.Detail, Name: in.Name, Near: in.Near, Code: in.Code}
		if in.Lat != nil && in.Lon != nil {
			req.Point = &Point{Lon: *in.Lon, Lat: *in.Lat}
		}
		if in.Polygon != "" {
			req.Polygon = []byte(in.Polygon)
		}
		res, err := svc.POI(ctx, req)
		if err != nil {
			return errorResult(err), POIResult{}, nil
		}
		var b strings.Builder
		for _, p := range res.Items {
			fmt.Fprintf(&b, "%s — %s", p.Name, p.PrimaryCategory)
			if p.DistanceM > 0 {
				fmt.Fprintf(&b, " (%.0f m)", p.DistanceM)
			}
			b.WriteString("\n")
		}
		if res.Note != "" {
			b.WriteString(res.Note + "\n")
		}
		if len(res.Items) == 0 {
			b.WriteString("nothing found")
			if len(res.UnknownCategories) > 0 {
				fmt.Fprintf(&b, "; %q is not a category", strings.Join(res.UnknownCategories, ", "))
				for _, w := range res.UnknownCategories {
					if sug := res.DidYouMean[w]; len(sug) > 0 {
						fmt.Fprintf(&b, " — did you mean %s?", strings.Join(sug, ", "))
					}
				}
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "geometry_op",
		Description: "Geometry on GeoJSON: buffer a shape by metres (geodesically, on the WGS84 ellipsoid), intersect/union/difference two shapes, simplify, or just measure. Areas and perimeters are on the ellipsoid, not a plane, so a buffer is round at any latitude. Use it for 'how big is this', 'clip this to that', 'what is within 500 m of here'.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GeometryInput) (*mcp.CallToolResult, GeometryResult, error) {
		req := GeometryRequest{Op: in.Op, ARef: in.ARef, BRef: in.BRef, Meters: in.Meters, ToleranceM: in.ToleranceM,
			DivisionID: in.DivisionID, PlaceID: in.PlaceID, AddressID: in.AddressID, Handle: in.Handle}
		req.HintLat, req.HintLon = in.HintLat, in.HintLon
		if in.A != "" {
			req.A = []byte(in.A)
		}
		if in.B != "" {
			req.B = []byte(in.B)
		}
		res, err := svc.GeometryOp(ctx, req)
		if err != nil {
			return errorResult(err), GeometryResult{}, nil
		}
		text := fmt.Sprintf("%s: area %.0f m2 (%.4f km2), length %.0f m, %d vertices", res.Op, res.AreaM2, res.AreaM2/1e6, res.LengthM, res.Vertices)
		if res.ToleranceM > 0 {
			text += fmt.Sprintf(", within %.2f m of a true circle", res.ToleranceM)
		}
		text += "  ref " + res.Ref
		if res.Empty {
			text += " — empty result"
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "poi_stats",
		Description: "Count points of interest inside a polygon or a radius and return a histogram by category with the area and density. Use it for 'how many coffee shops are in this neighbourhood' or 'what kinds of places are within 500 m'.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in StatsInput) (*mcp.CallToolResult, StatsResult, error) {
		req := StatsRequest{RadiusM: in.RadiusM, Categories: in.Categories, Name: in.Name, Limit: in.Limit, OpenOnly: in.OpenOnly,
			PolygonRef: in.PolygonRef, DivisionID: in.DivisionID}
		if in.Lat != nil && in.Lon != nil {
			req.Point = &Point{Lon: *in.Lon, Lat: *in.Lat}
		}
		if in.Polygon != "" {
			req.Polygon = []byte(in.Polygon)
		}
		res, err := svc.PolygonStats(ctx, req)
		if err != nil {
			return errorResult(err), StatsResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d places over %.4f km2 (%.0f per km2)", res.Count, res.AreaKM2, res.DensityPerKM2)
		if len(res.ByCategory) > 0 {
			b.WriteString("\n")
			for i, c := range res.ByCategory {
				if i == 8 {
					b.WriteString("…")
					break
				}
				fmt.Fprintf(&b, "%s: %d\n", c.Category, c.Count)
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "category_search",
		Description: "List and search the Overture place categories. Any name returned is a valid 'categories' argument to poi_search, and a parent category matches everything beneath it, so 'restaurant' also finds a barbecue_restaurant.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in CategorySearchInput) (*mcp.CallToolResult, CategoryResult, error) {
		req := CategoryRequest{Query: in.Query, Parent: in.Parent, Basic: in.Basic, Depth: in.Depth, Limit: in.Limit, Refresh: in.Refresh}
		res, err := svc.Categories(ctx, req)
		if err != nil {
			return errorResult(err), CategoryResult{}, nil
		}
		var b strings.Builder
		for _, c := range res.Items {
			fmt.Fprintf(&b, "%s — %s", c.Name, c.DisplayName)
			if c.PlacesBelow > 0 {
				fmt.Fprintf(&b, " (%d places)", c.PlacesBelow)
			}
			b.WriteString("\n")
		}
		if b.Len() == 0 {
			b.WriteString("no category matches")
			if len(res.DidYouMean) > 0 {
				b.WriteString("; did you mean " + strings.Join(res.DidYouMean, ", ") + "?")
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "category_get",
		Description: "Describe one Overture place category by name: its full path from the root, whether it is a basic_category, the basic category it rolls up to, how many places it holds, and its children.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in CategoryGetInput) (*mcp.CallToolResult, CategoryResult, error) {
		res, err := svc.Categories(ctx, CategoryRequest{Name: in.Name})
		if err != nil {
			return errorResult(err), CategoryResult{}, nil
		}
		var b strings.Builder
		for _, c := range res.Items {
			fmt.Fprintf(&b, "%s (%s)\n  path: %s\n  %d places, %d at or below\n",
				c.Name, c.DisplayName, strings.Join(c.Path, " > "), c.Places, c.PlacesBelow)
			if c.BasicCategory != "" {
				fmt.Fprintf(&b, "  basic category: %s\n", c.BasicCategory)
			}
			if len(c.ChildNames) > 0 {
				fmt.Fprintf(&b, "  children: %s\n", strings.Join(c.ChildNames, ", "))
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "route",
		Description: "Plan a walk, bike or drive route between two coordinates: distance, travel time and the named legs. It loads only the road around the two ends and widens as needed, so it needs no bounding box.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in RouteInput) (*mcp.CallToolResult, RouteResult, error) {
		res, err := svc.Route(ctx, RouteRequest{
			From:     Point{Lon: in.FromLon, Lat: in.FromLat},
			To:       Point{Lon: in.ToLon, Lat: in.ToLat},
			Mode:     in.Mode,
			MaxLoads: in.MaxLoads,
			Weight:   in.Weight,
			Start:    in.Start,
		})
		if err != nil {
			return errorResult(err), RouteResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s route: %.0f m, %.1f min, %d nodes (snapped %.0f m / %.0f m from the ends)",
			res.Mode, res.Meters, res.Minutes, res.Nodes, res.SnapFromM, res.SnapToM)
		if res.Start != nil && res.Arrive != nil {
			fmt.Fprintf(&b, "\n  departs %s, arrives %s",
				res.Start.Format(time.RFC3339), res.Arrive.Format(time.RFC3339))
		}
		if res.CostedSeconds > 0 && res.Seconds > 0 && res.CostedSeconds/res.Seconds > 1.05 {
			fmt.Fprintf(&b, "\n  weighted: the search minimised %.1f min of costed time", res.CostedSeconds/60)
		}
		shown := 0
		for _, leg := range res.Legs {
			if leg.Meters < 5 {
				continue
			}
			name := leg.Name
			if name == "" {
				name = "(unnamed)"
			}
			if leg.Arrive != nil {
				fmt.Fprintf(&b, "\n  %6.0f m  %5.1f min  arrive %s  %s",
					leg.Meters, leg.Seconds/60, leg.Arrive.Format("15:04:05"), name)
			} else {
				fmt.Fprintf(&b, "\n  %6.0f m  %5.1f min  %s", leg.Meters, leg.Seconds/60, name)
			}
			if shown++; shown == 12 {
				b.WriteString("\n  …")
				break
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "isochrone",
		Description: "Everything reachable from a point within a time budget: the junction count, the reachable area and the GeoJSON polygon. Use it for 'how far can I get in 10 minutes on foot'. The polygon is the convex hull of the junctions reached, so it overestimates across a river or a bay.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in IsochroneInput) (*mcp.CallToolResult, IsochroneResult, error) {
		res, err := svc.Isochrone(ctx, IsochroneRequest{
			Point:   Point{Lon: in.Lon, Lat: in.Lat},
			Minutes: in.Minutes,
			Mode:    in.Mode,
		})
		if err != nil {
			return errorResult(err), IsochroneResult{}, nil
		}
		text := fmt.Sprintf("%.0f min %s from %.5f,%.5f: %d junctions, %.2f km2 reachable",
			res.Minutes, res.Mode, in.Lat, in.Lon, res.Nodes, res.AreaKM2)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "scan_region",
		Description: "Batch sweep a region for places whose name matches any of several patterns, e.g. every Denny's in a state. Give bbox, or lat/lon with radius_m. The sweep is resumable: row groups already scanned in this region come from cache, so re-running is cheap. A whole-country sweep can match millions, so the answer is capped (limit, default 200) and says when it truncated.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ScanInput) (*mcp.CallToolResult, ScanResult, error) {
		req := ScanRequest{
			Theme: in.Theme, Type: in.Type, Names: in.Names, Categories: in.Categories,
			RadiusM: in.RadiusM, Workers: in.Workers, Limit: in.Limit,
			BBox: splitFloats(in.BBox),
		}
		if in.Lat != nil && in.Lon != nil {
			req.Point = &Point{Lon: *in.Lon, Lat: *in.Lat}
		}
		res, err := svc.ScanRegion(ctx, req)
		if err != nil {
			return errorResult(err), ScanResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d of %d matches in %s, %d row groups scanned (%d from cache) in %d ms\n",
			len(res.Matches), res.Total, bboxText(res.Region),
			res.Stats.RowGroups, res.Stats.Cached, res.Stats.ElapsedMS)
		if res.Truncated {
			fmt.Fprintf(&b, "  truncated to the first %d; raise limit or narrow the region\n", len(res.Matches))
		}
		for _, m := range res.Matches {
			fmt.Fprintf(&b, "%s (%.5f,%.5f)", m.Name, m.Lat, m.Lon)
			if m.Category != "" {
				fmt.Fprintf(&b, " — %s", m.Category)
			}
			fmt.Fprintf(&b, "  matched %q\n", m.Pattern)
		}
		if len(res.Matches) == 0 {
			b.WriteString("nothing matched")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "theme_info",
		Description: "List the GeoParquet parts a theme and type are made of, with each part's bounding box. Use it to see how Overture splits places, addresses, divisions or the transport network, and which parts cover your region. Defaults to places/place.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ThemeInfoInput) (*mcp.CallToolResult, ThemeInfoResult, error) {
		res, err := svc.ThemeInfo(ctx, ThemeInfoRequest{Theme: in.Theme, Type: in.Type})
		if err != nil {
			return errorResult(err), ThemeInfoResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s/%s in release %s: %d parts\n", res.Theme, res.Type, res.Release, len(res.Parts))
		for _, p := range res.Parts {
			fmt.Fprintf(&b, "  %s  [%.3f,%.3f,%.3f,%.3f]\n", p.ID, p.BBox[0], p.BBox[1], p.BBox[2], p.BBox[3])
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "tile_dump",
		Description: "Show what a theme's PMTiles archive holds at a point, zoom by zoom: tile coordinates, byte size, layers and feature counts. With at_lat/at_lon it also decodes each tile's polygons and says which ones contain that point — the way to debug a whoami that came back wrong. With scan it lists every non-empty tile at one zoom instead.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in TileInput) (*mcp.CallToolResult, TileResult, error) {
		req := TileRequest{
			Lat: in.Lat, Lon: in.Lon, Theme: in.Theme, MaxZoom: in.MaxZoom, Scan: in.Scan,
			Props: in.Props, Names: in.Names, Full: in.Full,
		}
		if in.AtLat != nil && in.AtLon != nil {
			req.At = &Point{Lon: *in.AtLon, Lat: *in.AtLat}
		}
		res, err := svc.TileDump(ctx, req)
		if err != nil {
			return errorResult(err), TileResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %.1f GB, zoom %d..%d, tile type %d, compression %d, bounds %s\n",
			res.Theme, float64(res.SizeBytes)/1e9, res.MinZoom, res.MaxZoom, res.TileType,
			res.TileCompression, bboxText(res.Bounds))
		for _, srow := range res.ScanTiles {
			fmt.Fprintf(&b, "  z%d %d/%d id=%d  %s\n", srow.Zoom, srow.X, srow.Y, srow.TileID, strings.Join(srow.Names, "; "))
		}
		if len(res.ScanTiles) > 0 {
			fmt.Fprintf(&b, "  %d non-empty tiles\n", len(res.ScanTiles))
		}
		for _, z := range res.Zooms {
			fmt.Fprintf(&b, "  z%-3d %d/%d id=%-14d", z.Zoom, z.X, z.Y, z.TileID)
			switch {
			case z.Error != "":
				fmt.Fprintf(&b, "ERROR %s\n", z.Error)
			case z.Empty:
				b.WriteString("-\n")
			default:
				fmt.Fprintf(&b, "%7d bytes  %d layers\n", z.Bytes, len(z.Layers))
			}
			for _, l := range z.Layers {
				fmt.Fprintf(&b, "        layer %-18s extent %-5d features %-4d keys %d\n",
					l.Name, l.Extent, l.Features, len(l.Keys))
				if len(l.Names) > 0 {
					fmt.Fprintf(&b, "          names %v\n", l.Names)
				}
				for _, k := range sortedKeys(l.Sample) {
					fmt.Fprintf(&b, "          %-22s %s\n", k, l.Sample[k])
				}
			}
			for _, ft := range z.Features {
				mark := " "
				if ft.Contains {
					mark = "*"
				}
				fmt.Fprintf(&b, "        %s %-22s %-12s polys %d  bbox [%.4f,%.4f,%.4f,%.4f]\n",
					mark, ft.Name, ft.Subtype, ft.Polygons, ft.BBox[0], ft.BBox[1], ft.BBox[2], ft.BBox[3])
			}
			if len(z.Features) > 0 {
				n := 0
				for _, ft := range z.Features {
					if ft.Contains {
						n++
					}
				}
				fmt.Fprintf(&b, "        (%d polygons contain the at point, marked *)\n", n)
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "warm_region",
		Description: "Pull a region's division tiles and its place and address row groups into the on-disk cache, so later queries in that region read no network. Give bbox, or lat/lon with radius_m. This moves real data: a city is tens of MB, a state is GB, and radius_m is capped at 200 km. Do it before a long offline run, then trim with prune_cache.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in WarmInput) (*mcp.CallToolResult, WarmResult, error) {
		req := WarmRequest{
			BBox: splitFloats(in.BBox), RadiusM: in.RadiusM,
			Divisions: in.Divisions, Places: in.Places, Addresses: in.Addresses,
			MaxRowGroups: in.MaxRowGroups,
		}
		if in.Lat != nil && in.Lon != nil {
			req.Point = &Point{Lon: *in.Lon, Lat: *in.Lat}
		}
		res, err := svc.WarmRegion(ctx, req)
		if err != nil {
			return errorResult(err), WarmResult{}, nil
		}
		text := fmt.Sprintf("warmed %s: %d division tiles, %d place row groups, %d address row groups, %.1f MB in %d ms",
			bboxText(res.Region),
			res.Divisions, res.Places, res.Addresses, float64(res.Bytes)/1e6, res.ElapsedMS)
		if res.Note != "" {
			text += "\n" + res.Note
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "prune_cache",
		Description: "Trim the on-disk block cache: first every block belonging to another Overture release, then the oldest blocks until the cache is under max_mb. This is a dry run unless dry_run is false, so an agent has to ask for the deletion; it removes files, and a warmed region may have to be warmed again afterwards.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in PruneInput) (*mcp.CallToolResult, PruneResult, error) {
		dryRun := in.DryRun == nil || *in.DryRun
		res, err := svc.PruneCache(ctx, PruneRequest{
			MaxMB: in.MaxMB, Release: in.Release, AllReleases: in.AllReleases, DryRun: dryRun,
		})
		if err != nil {
			return errorResult(err), PruneResult{}, nil
		}
		verb := "removed"
		if res.DryRun {
			verb = "would remove"
		}
		text := fmt.Sprintf("%s %d of %d block files (%d release directories) from %d dirs: %.1f MB freed, %.1f MB left",
			verb, res.Removed, res.Files, res.RemovedDirs, res.Dirs,
			float64(res.Freed)/1e6, float64(res.AfterBytes)/1e6)
		if res.KeptRelease != "" {
			text += "\n  keeping release " + res.KeptRelease
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "build_index",
		Description: "Build the division name index that geocode reads. It is one pass over the whole divisions theme, so it takes minutes and pulls a lot of data; do it once, not per query. Languages are the BCP-47 tags to keep localized names for (default en); the index only knows the languages it was built with.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in IndexInput) (*mcp.CallToolResult, IndexResult, error) {
		res, err := svc.BuildIndex(ctx, IndexRequest{Release: in.Release, Languages: in.Languages})
		if err != nil {
			return errorResult(err), IndexResult{}, nil
		}
		text := fmt.Sprintf("indexed %d divisions from %s (languages %s) in %d ms -> %s (%.1f MB)",
			res.Entries, res.Release, strings.Join(res.Languages, ","), res.ElapsedMS,
			res.Path, float64(res.SizeBytes)/1e6)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "bench",
		Description: "Time one point-radius place query end to end, cold and then warm: bytes fetched, HTTP gets, row groups and rows scanned, milliseconds per phase. Use it to see what a query costs before asking for the real answer, or to check that a region is actually warmed.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in BenchInput) (*mcp.CallToolResult, BenchResult, error) {
		res, err := svc.Bench(ctx, BenchRequest{
			Point: Point{Lon: in.Lon, Lat: in.Lat}, RadiusM: in.RadiusM,
			Category: in.Category, Limit: in.Limit, MaxRowGroups: in.MaxRowGroups,
		})
		if err != nil {
			return errorResult(err), BenchResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "release %s, %d of %d place parts cover %s\n",
			res.Release, res.PartsUsed, res.Parts, bboxText(res.Region))
		for _, p := range res.Passes {
			fmt.Fprintf(&b, "  %-4s %s: %.1f MB, %d rows, %d/%d row groups, %d rows scanned, %d matches — open %.0f ms, read %.0f ms, total %.0f ms, %d gets, %.1f MB\n",
				p.Label, p.File, float64(p.SizeBytes)/1e6, p.Rows, p.RowGroupsUsed, p.RowGroups,
				p.RowsScanned, p.Matches, p.OpenMS, p.ReadMS, p.TotalMS, p.Gets, float64(p.Bytes)/1e6)
		}
		for _, it := range res.Items {
			fmt.Fprintf(&b, "  %6.0f m  %s", it.DistanceM, it.Name)
			if it.Category != "" {
				fmt.Fprintf(&b, " — %s", it.Category)
			}
			b.WriteString("\n")
		}
		if len(res.Items) == 0 {
			b.WriteString("nothing within the radius")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "health",
		Description: "Report the server's own state: the Overture release it tracks, the cache, block and index directories it reads and writes, whether the division name index is built and how big it is, and the per-query byte budget. Use it to check that the server is pointed at a usable cache before asking it real questions.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in HealthInput) (*mcp.CallToolResult, HealthResult, error) {
		res, err := svc.Health(ctx, HealthRequest{})
		if err != nil {
			return errorResult(err), HealthResult{}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s (version %s)\n", res.Status, res.Version)
		fmt.Fprintf(&b, "  release %s\n", res.Release)
		fmt.Fprintf(&b, "  cache %s\n", res.CacheDir)
		fmt.Fprintf(&b, "  blocks %s\n", res.BlockDir)
		if res.IndexBuilt {
			fmt.Fprintf(&b, "  index %s (%.1f MB)\n", res.IndexPath, float64(res.IndexBytes)/1e6)
		} else {
			fmt.Fprintf(&b, "  index not built (build_index); looked at %s\n", res.IndexPath)
		}
		fmt.Fprintf(&b, "  budget %d MB per query, %d row groups per file", res.ByteBudgetMB, res.MaxRowGroups)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}, res, nil
	})

	// The transit tools read the second data source: GTFS feeds from the
	// Mobility Database catalog.
	registerTransitTools(s, svc)

	return s
}

// sortedKeys keeps a property sample readable; maps would otherwise print in
// random order.
func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// splitFloats reads "minlon,minlat,maxlon,maxlat" into a slice, ignoring blanks.
func splitFloats(s string) []float64 {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []float64
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if f, err := strconv.ParseFloat(p, 64); err == nil {
			out = append(out, f)
		}
	}
	return out
}

func errorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
	}
}
