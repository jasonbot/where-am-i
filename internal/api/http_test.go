package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeService struct {
	lastWhoAmI       WhoAmIRequest
	lastStats        StatsRequest
	lastScan         ScanRequest
	lastTile         TileRequest
	lastWarm         WarmRequest
	lastPrune        PruneRequest
	lastIndex        IndexRequest
	lastBench        BenchRequest
	lastInfo         ThemeInfoRequest
	lastPOI          POIRequest
	lastAgencies     TransitAgenciesRequest
	lastTransitStops TransitStopsRequest
	lastDepartures   TransitDeparturesRequest
	lastRoute        TransitRouteRequest
	lastFeed         TransitFeedRequest
}

func (f *fakeService) WhoAmI(ctx context.Context, req WhoAmIRequest) (WhoAmIResult, error) {
	f.lastWhoAmI = req
	return WhoAmIResult{Label: "Somewhere", Release: "test"}, nil
}
func (f *fakeService) Reverse(ctx context.Context, req ReverseRequest) (ReverseResult, error) {
	return ReverseResult{Release: "test"}, nil
}
func (f *fakeService) Geocode(ctx context.Context, req GeocodeRequest) (GeocodeResult, error) {
	return GeocodeResult{Query: req.Query, Release: "test"}, nil
}
func (f *fakeService) POI(ctx context.Context, req POIRequest) (POIResult, error) {
	f.lastPOI = req
	return POIResult{Release: "test", Count: len(req.Categories)}, nil
}
func (f *fakeService) GeometryOp(ctx context.Context, req GeometryRequest) (GeometryResult, error) {
	return GeometryResult{Op: req.Op, AreaM2: 1}, nil
}
func (f *fakeService) PolygonStats(ctx context.Context, req StatsRequest) (StatsResult, error) {
	f.lastStats = req
	return StatsResult{Release: "test", Count: 0}, nil
}
func (f *fakeService) Route(ctx context.Context, req RouteRequest) (RouteResult, error) {
	return RouteResult{Mode: req.Mode, Meters: 1234.5, Seconds: 600, Minutes: 10, Nodes: 42, Legs: []RouteLeg{{Name: "Main St", Meters: 400, Seconds: 60}}}, nil
}
func (f *fakeService) Isochrone(ctx context.Context, req IsochroneRequest) (IsochroneResult, error) {
	return IsochroneResult{Mode: req.Mode, Seconds: 600, Minutes: 10, Nodes: 7, AreaM2: 1e6, AreaKM2: 1, Hull: true}, nil
}
func (f *fakeService) Categories(ctx context.Context, req CategoryRequest) (CategoryResult, error) {
	if req.Name == "nope" {
		return CategoryResult{}, fmt.Errorf("%w: unknown category %q", ErrNotFound, req.Name)
	}
	name := req.Name
	if name == "" {
		name = req.Query
	}
	return CategoryResult{TaxonomyVersion: "test", Count: 1, Items: []Category{{Name: name}}}, nil
}

func (f *fakeService) ScanRegion(ctx context.Context, req ScanRequest) (ScanResult, error) {
	f.lastScan = req
	return ScanResult{
		Release: "test", Theme: "places", Region: []float64{-122.7, 45.5, -122.6, 45.6},
		Names: req.Names, Total: 1, Stats: ScanStats{RowGroups: 3, Matches: 1},
		Matches: []ScanMatch{{ID: "1", Name: "Denny's", Lon: -122.65, Lat: 45.55, Pattern: "denny"}},
	}, nil
}
func (f *fakeService) ThemeInfo(ctx context.Context, req ThemeInfoRequest) (ThemeInfoResult, error) {
	f.lastInfo = req
	return ThemeInfoResult{Release: "test", Theme: "places", Type: "place",
		Parts: []ThemePart{{ID: "a", BBox: []float64{-180, -90, 180, 90}}}}, nil
}
func (f *fakeService) TileDump(ctx context.Context, req TileRequest) (TileResult, error) {
	f.lastTile = req
	return TileResult{Theme: req.Theme, SizeBytes: 1 << 20, MinZoom: 0, MaxZoom: 14,
		Bounds: []float64{-180, -90, 180, 90},
		Zooms:  []TileZoom{{Zoom: 12, X: 1, Y: 2, Bytes: 42, Layers: []TileLayer{{Name: "division", Extent: 4096, Features: 1}}}}}, nil
}
func (f *fakeService) WarmRegion(ctx context.Context, req WarmRequest) (WarmResult, error) {
	f.lastWarm = req
	return WarmResult{Region: []float64{-122.7, 45.5, -122.6, 45.6}, Divisions: 2, Places: 1, Bytes: 1024}, nil
}
func (f *fakeService) PruneCache(ctx context.Context, req PruneRequest) (PruneResult, error) {
	f.lastPrune = req
	return PruneResult{Files: 4, Removed: 2, Freed: 2048, AfterBytes: 4096, KeptRelease: "test"}, nil
}
func (f *fakeService) BuildIndex(ctx context.Context, req IndexRequest) (IndexResult, error) {
	f.lastIndex = req
	return IndexResult{Release: "test", Path: "/tmp/index", Entries: 12, Languages: []string{"en"}}, nil
}
func (f *fakeService) Bench(ctx context.Context, req BenchRequest) (BenchResult, error) {
	f.lastBench = req
	return BenchResult{Release: "test", Parts: 2, PartsUsed: 1,
		Region: []float64{-122.7, 45.5, -122.6, 45.6},
		Passes: []BenchPass{{Label: "cold", File: "a", SizeBytes: 1 << 20, Rows: 10, RowGroups: 2,
			RowGroupsUsed: 1, RowsScanned: 5, Matches: 1, TotalMS: 12.5, Gets: 2}},
		Items: []BenchItem{{Name: "Denny's", DistanceM: 120, Category: "restaurant"}}}, nil
}
func (f *fakeService) Health(ctx context.Context, req HealthRequest) (HealthResult, error) {
	return HealthResult{Status: "ok", Version: "test", Release: "test", BlockDir: "/tmp/blocks"}, nil
}

func (f *fakeService) TransitAgencies(ctx context.Context, req TransitAgenciesRequest) (TransitAgenciesResult, error) {
	f.lastAgencies = req
	if req.Query == "nope" {
		return TransitAgenciesResult{}, fmt.Errorf("%w: no transit agency matches", ErrNotFound)
	}
	return TransitAgenciesResult{
		CatalogDir: "/tmp/transit/mobility-database-catalogs", CatalogSources: 2650,
		Agencies: []TransitAgency{{ID: "mdb-29", Label: "LA Metro Bus", MDBID: 29,
			BBox: []float64{-118.9, 33.7, -117.9, 34.3}, Indexed: true, Stops: 11884, Routes: 114, Trips: 33642}},
	}, nil
}
func (f *fakeService) TransitFeed(ctx context.Context, req TransitFeedRequest) (TransitFeedResult, error) {
	f.lastFeed = req
	return TransitFeedResult{Agency: TransitAgency{ID: "mdb-29", Label: "LA Metro Bus"}, Downloaded: true, Built: true, ElapsedMS: 1200}, nil
}
func (f *fakeService) TransitStops(ctx context.Context, req TransitStopsRequest) (TransitStopsResult, error) {
	f.lastTransitStops = req
	return TransitStopsResult{
		Agency: TransitAgency{ID: "mdb-29", Label: "LA Metro Bus"}, Count: 1,
		Stops: []TransitStop{{ID: "801", Name: "Union Station", Point: Point{Lon: -118.236, Lat: 34.056},
			Lines: []TransitLine{{RouteID: "R1", ShortName: "10", Label: "10 - Downtown", Pickup: true, Dropoff: true}}}},
	}, nil
}
func (f *fakeService) TransitDepartures(ctx context.Context, req TransitDeparturesRequest) (TransitDeparturesResult, error) {
	f.lastDepartures = req
	return TransitDeparturesResult{
		Agency: TransitAgency{ID: "mdb-29", Label: "LA Metro Bus"},
		Stop:   TransitStop{ID: "801", Name: "Union Station"},
		Mode:   "departures", Count: 1,
		Events: []TransitEvent{{StopID: "801", RouteShortName: "10", Headsign: "Downtown",
			RouteTypeName: "bus", MinutesAway: 4, Pickup: true, Dropoff: false}},
	}, nil
}

func (f *fakeService) TransitRoute(ctx context.Context, req TransitRouteRequest) (TransitRouteResult, error) {
	f.lastRoute = req
	return TransitRouteResult{
		Agency: TransitAgency{ID: "mdb-29", Label: "LA Metro Bus"}, From: req.From, To: req.To,
		Found: true, Rides: 1, Minutes: 41,
		Legs: []TransitRouteLeg{{Kind: "ride", FromName: "Union Station", ToName: "7th St",
			RouteShortName: "B", RouteTypeName: "subway"}},
	}, nil
}

func TestWhoAmIHandler(t *testing.T) {
	f := &fakeService{}
	srv := httptest.NewServer(Handler(f))
	defer srv.Close()

	res, err := http.Get(srv.URL + "/v1/whoami?lat=34.0366&lon=-117.2038&near_radius_m=2500")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var out WhoAmIResult
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Label != "Somewhere" {
		t.Fatalf("label = %q", out.Label)
	}
	if f.lastWhoAmI.Point.Lat != 34.0366 || f.lastWhoAmI.Point.Lon != -117.2038 || f.lastWhoAmI.NearRadiusM != 2500 {
		t.Fatalf("request = %+v", f.lastWhoAmI)
	}

	res2, err := http.Get(srv.URL + "/v1/whoami?lat=1")
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing lon: status = %d", res2.StatusCode)
	}
}

func TestRouteAndIsochroneHandlers(t *testing.T) {
	srv := httptest.NewServer(Handler(&fakeService{}))
	defer srv.Close()

	res, err := http.Get(srv.URL + "/v1/route?from_lat=45.52&from_lon=-122.67&to_lat=45.53&to_lon=-122.68&mode=walk")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("route status = %d", res.StatusCode)
	}
	var rt RouteResult
	if err := json.NewDecoder(res.Body).Decode(&rt); err != nil {
		t.Fatal(err)
	}
	if rt.Mode != "walk" || rt.Meters != 1234.5 || len(rt.Legs) != 1 {
		t.Fatalf("route = %+v", rt)
	}

	body := strings.NewReader(`{"point":{"lon":-122.67,"lat":45.52},"minutes":10,"mode":"walk"}`)
	res2, err := http.Post(srv.URL+"/v1/isochrone", "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusOK {
		t.Fatalf("isochrone status = %d", res2.StatusCode)
	}
	var iso IsochroneResult
	if err := json.NewDecoder(res2.Body).Decode(&iso); err != nil {
		t.Fatal(err)
	}
	if iso.Mode != "walk" || iso.Nodes != 7 || iso.AreaKM2 != 1 {
		t.Fatalf("isochrone = %+v", iso)
	}
}

func TestPOIHandlerPost(t *testing.T) {
	srv := httptest.NewServer(Handler(&fakeService{}))
	defer srv.Close()

	body := `{"point":{"lat":37.7385,"lon":-122.1441},"radius_m":300,"categories":["ice_cream_shop","cafe"]}`
	res, err := http.Post(srv.URL+"/v1/poi", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out POIResult
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Count != 2 {
		t.Fatalf("count = %d", out.Count)
	}

	bad, err := http.Post(srv.URL+"/v1/poi", "application/json", strings.NewReader("{"))
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad body: status = %d", bad.StatusCode)
	}
}

func TestGeometryAndStatsHandlers(t *testing.T) {
	srv := httptest.NewServer(Handler(&fakeService{}))
	defer srv.Close()

	body := `{"op":"buffer","a":{"type":"Point","coordinates":[1,2]},"meters":100}`
	res, err := http.Post(srv.URL+"/v1/geometry", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out GeometryResult
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Op != "buffer" {
		t.Fatalf("op = %q", out.Op)
	}

	bad, err := http.Post(srv.URL+"/v1/geometry", "application/json", strings.NewReader("{"))
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad geometry body: status %d", bad.StatusCode)
	}

	res2, err := http.Post(srv.URL+"/v1/stats", "application/json", strings.NewReader(`{"radius_m":250}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusOK {
		t.Fatalf("stats status %d", res2.StatusCode)
	}
}

func TestHealthz(t *testing.T) {
	srv := httptest.NewServer(Handler(&fakeService{}))
	defer srv.Close()
	res, err := http.Get(srv.URL + "/v1/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
}

func TestCategoriesHandler(t *testing.T) {
	srv := httptest.NewServer(Handler(&fakeService{}))
	defer srv.Close()

	res, err := http.Get(srv.URL + "/v1/categories?q=dive&limit=3")
	if err != nil {
		t.Fatal(err)
	}
	var got CategoryResult
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || got.Count != 1 || got.Items[0].Name != "dive" {
		t.Fatalf("%d %+v", res.StatusCode, got)
	}

	res, err = http.Get(srv.URL + "/v1/categories/dive_bar")
	if err != nil {
		t.Fatal(err)
	}
	if got := json.NewDecoder(res.Body).Decode(&CategoryResult{}); got != nil {
		t.Fatal(got)
	}
	res.Body.Close()

	res, err = http.Get(srv.URL + "/v1/categories/nope")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown category = %d, want 404", res.StatusCode)
	}
}

func TestNewVerbHandlers(t *testing.T) {
	f := &fakeService{}
	srv := httptest.NewServer(Handler(f))
	defer srv.Close()

	// GET forms parse query parameters.
	get := func(path string) map[string]any {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status = %d", path, res.StatusCode)
		}
		var out map[string]any
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	get("/v1/scan?bbox=-122.7,45.5,-122.6,45.6&names=denny's,la%20quinta&workers=3&limit=5&categories=restaurant")
	if got, want := len(f.lastScan.BBox), 4; got != want {
		t.Fatalf("scan bbox = %v", f.lastScan.BBox)
	}
	if f.lastScan.BBox[0] != -122.7 || f.lastScan.Names[1] != "la quinta" || f.lastScan.Workers != 3 ||
		f.lastScan.Limit != 5 || f.lastScan.Categories[0] != "restaurant" {
		t.Fatalf("scan request = %+v", f.lastScan)
	}
	get("/v1/scan?lat=45.5&lon=-122.6&radius_m=2000")
	if f.lastScan.Point == nil || f.lastScan.Point.Lat != 45.5 || f.lastScan.RadiusM != 2000 {
		t.Fatalf("scan point = %+v", f.lastScan.Point)
	}

	get("/v1/info?theme=addresses&type=address")
	if f.lastInfo.Theme != "addresses" || f.lastInfo.Type != "address" {
		t.Fatalf("info request = %+v", f.lastInfo)
	}

	get("/v1/tile?lat=45.5&lon=-122.6&theme=divisions&max_zoom=11&at_lat=45.51&at_lon=-122.61&props=true")
	if f.lastTile.Theme != "divisions" || f.lastTile.MaxZoom != 11 || !f.lastTile.Props ||
		f.lastTile.At == nil || f.lastTile.At.Lat != 45.51 {
		t.Fatalf("tile request = %+v", f.lastTile)
	}

	get("/v1/bench?lat=45.5&lon=-122.6&radius_m=800&limit=3")
	if f.lastBench.Point.Lat != 45.5 || f.lastBench.RadiusM != 800 || f.lastBench.Limit != 3 {
		t.Fatalf("bench request = %+v", f.lastBench)
	}
	if res, err := http.Get(srv.URL + "/v1/bench?lat=45.5"); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("bench without lon: status = %d", res.StatusCode)
		}
	}

	if out := get("/v1/health"); out["status"] != "ok" {
		t.Fatalf("health = %v", out)
	}

	// POST forms take the request struct whole.
	post := func(path, body string, want int) {
		t.Helper()
		res, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("POST %s: status = %d", path, res.StatusCode)
		}
	}
	post("/v1/warm", `{"bbox":[-122.7,45.5,-122.6,45.6],"places":true,"max_row_groups":4}`, http.StatusOK)
	if len(f.lastWarm.BBox) != 4 || !f.lastWarm.Places || f.lastWarm.MaxRowGroups != 4 {
		t.Fatalf("warm request = %+v", f.lastWarm)
	}
	post("/v1/prune", `{"max_mb":512,"dry_run":true}`, http.StatusOK)
	if f.lastPrune.MaxMB != 512 || !f.lastPrune.DryRun {
		t.Fatalf("prune request = %+v", f.lastPrune)
	}
	post("/v1/index", `{"release":"2024-01-17","languages":["en","ml"]}`, http.StatusOK)
	if f.lastIndex.Release != "2024-01-17" || len(f.lastIndex.Languages) != 2 {
		t.Fatalf("index request = %+v", f.lastIndex)
	}
	post("/v1/scan", `{"names":["denny's"],"lat":45.5,"lon":-122.6}`, http.StatusOK)
	if f.lastScan.Point == nil || f.lastScan.Names[0] != "denny's" {
		t.Fatalf("scan POST request = %+v", f.lastScan)
	}
	post("/v1/tile", `{"lat":45.5,"lon":-122.6,"scan":10}`, http.StatusOK)
	if f.lastTile.Scan != 10 {
		t.Fatalf("tile POST request = %+v", f.lastTile)
	}
	post("/v1/warm", `{`, http.StatusBadRequest)
	post("/v1/prune", `{`, http.StatusBadRequest)
	post("/v1/index", `{`, http.StatusBadRequest)
	post("/v1/info", `{`, http.StatusBadRequest)
}

// TestQueryMethod covers the QUERY form of the endpoints that take a request
// struct: the same JSON body POST takes, over a method a cache may store. The
// GET-only endpoints keep answering 405, and QUERY stays the body form rather
// than falling back to the query parameters of the GET form.
func TestQueryMethod(t *testing.T) {
	f := &fakeService{}
	srv := httptest.NewServer(Handler(f))
	defer srv.Close()

	query := func(path, body string) (int, http.Header, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(methodQuery, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.Unmarshal(b, &out) // 405 answers with plain text
		return res.StatusCode, res.Header, out
	}
	ok := func(path, body string) map[string]any {
		t.Helper()
		code, _, out := query(path, body)
		if code != http.StatusOK {
			t.Fatalf("QUERY %s: status = %d, body = %v", path, code, out)
		}
		return out
	}

	if out := ok("/v1/poi", `{"lat":45.5,"lon":-122.6,"categories":["coffee_shop","restaurant"]}`); out["count"] != float64(2) {
		t.Fatalf("poi = %v", out)
	}
	// The flat lat/lon must reach the service, or the query sweeps around 0,0.
	if f.lastPOI.Point == nil || f.lastPOI.Point.Lat != 45.5 || f.lastPOI.Point.Lon != -122.6 {
		t.Fatalf("QUERY poi point = %+v, want 45.5,-122.6", f.lastPOI.Point)
	}
	// The nested point form the request struct documents keeps working.
	if out := ok("/v1/poi", `{"point":{"lat":45.5,"lon":-122.6},"categories":["coffee_shop"]}`); out["count"] != float64(1) {
		t.Fatalf("poi = %v", out)
	}
	if f.lastPOI.Point == nil || f.lastPOI.Point.Lat != 45.5 {
		t.Fatalf("QUERY poi nested point = %+v", f.lastPOI.Point)
	}
	if out := ok("/v1/geometry", `{"op":"buffer","a":{"type":"Point","coordinates":[-122.6,45.5]},"meters":250}`); out["op"] != "buffer" {
		t.Fatalf("geometry = %v", out)
	}
	if out := ok("/v1/route", `{"from":{"lon":-122.6,"lat":45.5},"to":{"lon":-122.5,"lat":45.6},"mode":"walk"}`); out["mode"] != "walk" {
		t.Fatalf("route = %v", out)
	}
	if out := ok("/v1/isochrone", `{"point":{"lon":-122.6,"lat":45.5},"minutes":7,"mode":"bike"}`); out["mode"] != "bike" {
		t.Fatalf("isochrone = %v", out)
	}
	ok("/v1/stats", `{"lat":45.5,"lon":-122.6,"categories":["coffee_shop"],"limit":5}`)
	if f.lastStats.Limit != 5 || f.lastStats.Categories[0] != "coffee_shop" ||
		f.lastStats.Point == nil || f.lastStats.Point.Lat != 45.5 {
		t.Fatalf("stats request = %+v", f.lastStats)
	}
	ok("/v1/info", `{"theme":"addresses","type":"address"}`)
	if f.lastInfo.Theme != "addresses" || f.lastInfo.Type != "address" {
		t.Fatalf("info request = %+v", f.lastInfo)
	}
	ok("/v1/scan", `{"names":["denny's"],"workers":3,"bbox":[-122.7,45.5,-122.6,45.6]}`)
	if f.lastScan.Workers != 3 || f.lastScan.Names[0] != "denny's" || len(f.lastScan.BBox) != 4 {
		t.Fatalf("scan request = %+v", f.lastScan)
	}
	ok("/v1/tile", `{"lat":45.5,"lon":-122.6,"scan":11}`)
	if f.lastTile.Scan != 11 || f.lastTile.Lat != 45.5 {
		t.Fatalf("tile request = %+v", f.lastTile)
	}
	ok("/v1/warm", `{"bbox":[-122.7,45.5,-122.6,45.6],"places":true,"max_row_groups":4}`)
	if len(f.lastWarm.BBox) != 4 || !f.lastWarm.Places || f.lastWarm.MaxRowGroups != 4 {
		t.Fatalf("warm request = %+v", f.lastWarm)
	}
	ok("/v1/prune", `{"max_mb":512,"dry_run":true}`)
	if f.lastPrune.MaxMB != 512 || !f.lastPrune.DryRun {
		t.Fatalf("prune request = %+v", f.lastPrune)
	}
	ok("/v1/index", `{"languages":["en","ml"]}`)
	if len(f.lastIndex.Languages) != 2 {
		t.Fatalf("index request = %+v", f.lastIndex)
	}
	ok("/v1/bench", `{"lat":45.5,"lon":-122.6,"radius_m":800,"limit":3}`)
	if f.lastBench.RadiusM != 800 || f.lastBench.Limit != 3 || f.lastBench.Point.Lat != 45.5 {
		t.Fatalf("bench request = %+v", f.lastBench)
	}

	// A malformed body is a 400 over QUERY, exactly as it is over POST.
	if code, _, _ := query("/v1/prune", "{ "); code != http.StatusBadRequest {
		t.Fatalf("QUERY with a bad body: status = %d", code)
	}
	// QUERY is the body form; it does not fall back to query parameters.
	if code, _, _ := query("/v1/route?from_lon=-122.6&from_lat=45.5&to_lon=-122.5&to_lat=45.6", ""); code != http.StatusBadRequest {
		t.Fatalf("QUERY without a body: status = %d", code)
	}

	// The GET-only endpoints are untouched: QUERY is a method mismatch there,
	// and the Allow header still names GET alone.
	for _, path := range []string{"/v1/healthz", "/v1/whoami?lat=1&lon=2", "/v1/reverse?lat=1&lon=2",
		"/v1/geocode?q=x", "/v1/categories", "/v1/categories/restaurant", "/v1/health"} {
		code, hdr, _ := query(path, "")
		if code != http.StatusMethodNotAllowed {
			t.Fatalf("QUERY %s: status = %d, want 405", path, code)
		}
		if allow := hdr.Get("Allow"); !strings.Contains(allow, http.MethodGet) {
			t.Fatalf("QUERY %s: Allow = %q, want GET", path, allow)
		}
	}
}
