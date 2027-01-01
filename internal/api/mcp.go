package api

import (
	"context"
	"fmt"
	"strings"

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
	Query  string `json:"q,omitempty" jsonschema:"term matched against category and display names, e.g. dive"`
	Parent string `json:"parent,omitempty" jsonschema:"only categories directly under this one, e.g. food_and_drink"`
	Basic  bool   `json:"basic,omitempty" jsonschema:"only basic categories, the 298 values basic_category takes"`
	Depth  int    `json:"depth,omitempty" jsonschema:"with no q or parent: 0 lists the 13 roots, n lists everything at or above depth n"`
	Limit  int    `json:"limit,omitempty" jsonschema:"default 50, max 500"`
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

// MCPServer builds the stdio MCP server over the same four operations.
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
		Description: "Run planar geometry on GeoJSON: buffer a shape by metres, intersect/union/difference two shapes, simplify, or just measure area and perimeter. Use it for 'how big is this', 'clip this to that', 'what is within 500 m of here'.",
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
		req := CategoryRequest{Query: in.Query, Parent: in.Parent, Basic: in.Basic, Depth: in.Depth, Limit: in.Limit}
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

	return s
}

func errorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
	}
}
