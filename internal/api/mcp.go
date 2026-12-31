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
	Detail     bool     `json:"detail,omitempty" jsonschema:"also return address, website and phone (more expensive)"`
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
		Description: "Search points of interest by radius around a point or inside a GeoJSON polygon, optionally filtered by category (matched against the whole taxonomy, so 'restaurant' also finds a 'barbecue_restaurant').",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in POIInput) (*mcp.CallToolResult, POIResult, error) {
		req := POIRequest{RadiusM: in.RadiusM, Categories: in.Categories, Limit: in.Limit, OpenOnly: in.OpenOnly, Detail: in.Detail, Name: in.Name}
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
		if b.Len() == 0 {
			b.WriteString("nothing found")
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
