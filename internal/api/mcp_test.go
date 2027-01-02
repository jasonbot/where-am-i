package api

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connect brings up the real MCP server over an in-memory transport and hands
// back a client session, so the test exercises registration and the handlers
// rather than calling the methods behind them.
func connect(t *testing.T, svc Service) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	srv := MCPServer(svc)
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestMCPToolNames(t *testing.T) {
	cs := connect(t, &fakeService{})
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tool := range res.Tools {
		got[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("tool %s has no description", tool.Name)
		}
	}
	for _, want := range []string{
		"where_am_i", "reverse_geocode", "geocode", "poi_search", "geometry_op", "poi_stats",
		"category_search", "category_get", "route", "isochrone",
		"scan_region", "theme_info", "tile_dump", "warm_region", "prune_cache",
		"build_index", "bench", "health",
		"transit_agencies", "transit_feed", "transit_stops", "transit_departures", "transit_route",
	} {
		if !got[want] {
			t.Errorf("tool %s is not registered", want)
		}
	}
}

// call runs one tool and returns its text content.
func call(t *testing.T, cs *mcp.ClientSession, name string, args any) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("%s: tool error: %v", name, res.Content)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestMCPTransitTools(t *testing.T) {
	f := &fakeService{}
	cs := connect(t, f)

	text := call(t, cs, "transit_agencies", map[string]any{"lat": 34.05, "lon": -118.25})
	if !strings.Contains(text, "mdb-29") || !strings.Contains(text, "11884 stops") {
		t.Errorf("transit_agencies text = %q", text)
	}
	if f.lastAgencies.Point == nil || f.lastAgencies.Point.Lat != 34.05 {
		t.Errorf("agencies request = %+v", f.lastAgencies)
	}

	text = call(t, cs, "transit_feed", map[string]any{"agency": "mdb-29"})
	if !strings.Contains(text, "LA Metro Bus") || f.lastFeed.Agency != "mdb-29" {
		t.Errorf("transit_feed text = %q", text)
	}

	text = call(t, cs, "transit_stops", map[string]any{"agency": "mdb-29", "q": "Union Station"})
	if !strings.Contains(text, "801") || !strings.Contains(text, "10 - Downtown") {
		t.Errorf("transit_stops text = %q", text)
	}
	if f.lastTransitStops.Agency != "mdb-29" {
		t.Errorf("stops request = %+v", f.lastTransitStops)
	}

	text = call(t, cs, "transit_departures", map[string]any{"agency": "mdb-29", "stop_id": "801", "mode": "all"})
	if !strings.Contains(text, "Downtown") || !strings.Contains(text, "in 4 min") {
		t.Errorf("transit_departures text = %q", text)
	}
	if f.lastDepartures.Mode != "all" {
		t.Errorf("departures request = %+v", f.lastDepartures)
	}
}

func TestMCPNewTools(t *testing.T) {
	f := &fakeService{}
	cs := connect(t, f)

	text := call(t, cs, "health", map[string]any{})
	if !strings.Contains(text, "ok (version test)") || !strings.Contains(text, "blocks /tmp/blocks") {
		t.Errorf("health text = %q", text)
	}

	text = call(t, cs, "scan_region", map[string]any{
		"bbox": "-122.7,45.5,-122.6,45.6", "names": []string{"denny's"}, "limit": 5,
	})
	if f.lastScan.Limit != 5 || len(f.lastScan.BBox) != 4 || f.lastScan.Names[0] != "denny's" {
		t.Errorf("scan request = %+v", f.lastScan)
	}
	if !strings.Contains(text, "Denny's") || !strings.Contains(text, "1 of 1 matches") {
		t.Errorf("scan text = %q", text)
	}

	// lat/lon instead of bbox, the way the tools document it.
	call(t, cs, "scan_region", map[string]any{
		"lat": 45.5, "lon": -122.6, "radius_m": 1500, "names": []string{"denny's"},
	})
	if f.lastScan.Point == nil || f.lastScan.Point.Lat != 45.5 || f.lastScan.RadiusM != 1500 {
		t.Errorf("scan point = %+v", f.lastScan.Point)
	}

	call(t, cs, "theme_info", map[string]any{"theme": "addresses", "type": "address"})
	if f.lastInfo.Theme != "addresses" || f.lastInfo.Type != "address" {
		t.Errorf("theme info request = %+v", f.lastInfo)
	}

	text = call(t, cs, "tile_dump", map[string]any{
		"lat": 45.5, "lon": -122.6, "theme": "divisions", "at_lat": 45.51, "at_lon": -122.61, "names": true,
	})
	if f.lastTile.At == nil || f.lastTile.At.Lat != 45.51 || !f.lastTile.Names {
		t.Errorf("tile request = %+v", f.lastTile)
	}
	if !strings.Contains(text, "layer division") || !strings.Contains(text, "z12") {
		t.Errorf("tile text = %q", text)
	}

	text = call(t, cs, "warm_region", map[string]any{"bbox": "-122.7,45.5,-122.6,45.6", "places": true})
	if !f.lastWarm.Places || len(f.lastWarm.BBox) != 4 {
		t.Errorf("warm request = %+v", f.lastWarm)
	}
	if !strings.Contains(text, "1 place row groups") {
		t.Errorf("warm text = %q", text)
	}

	text = call(t, cs, "prune_cache", map[string]any{"max_mb": 256, "dry_run": true})
	if f.lastPrune.MaxMB != 256 || !f.lastPrune.DryRun {
		t.Errorf("prune request = %+v", f.lastPrune)
	}
	if !strings.Contains(text, "removed 2 of 4 block files") {
		t.Errorf("prune text = %q", text)
	}

	// Omitting dry_run is a dry run over MCP: an agent has to ask for the
	// deletion, unlike the CLI and REST, where prune reaps by default.
	call(t, cs, "prune_cache", map[string]any{"max_mb": 256})
	if !f.lastPrune.DryRun {
		t.Errorf("prune without dry_run = %+v, want a dry run", f.lastPrune)
	}
	call(t, cs, "prune_cache", map[string]any{"dry_run": false})
	if f.lastPrune.DryRun {
		t.Errorf("prune with dry_run:false = %+v, want a real reap", f.lastPrune)
	}

	text = call(t, cs, "build_index", map[string]any{"languages": []string{"en", "ml"}})
	if len(f.lastIndex.Languages) != 2 {
		t.Errorf("index request = %+v", f.lastIndex)
	}
	if !strings.Contains(text, "indexed 12 divisions") {
		t.Errorf("index text = %q", text)
	}

	text = call(t, cs, "bench", map[string]any{"lat": 45.5, "lon": -122.6, "radius_m": 800})
	if f.lastBench.RadiusM != 800 || f.lastBench.Point.Lat != 45.5 {
		t.Errorf("bench request = %+v", f.lastBench)
	}
	if !strings.Contains(text, "cold") {
		t.Errorf("bench text = %q", text)
	}
}

// A bad argument must come back as a tool error, not a panic or a silent zero.
func TestMCPBadArguments(t *testing.T) {
	cs := connect(t, &fakeService{})
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "scan_region", Arguments: map[string]any{"names": "denny's"},
	})
	if err == nil && !res.IsError {
		t.Fatalf("names as a string should not be accepted: %v", res)
	}
}
