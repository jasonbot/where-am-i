package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeService struct{ lastWhoAmI WhoAmIRequest }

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
	return POIResult{Release: "test", Count: len(req.Categories)}, nil
}
func (f *fakeService) GeometryOp(ctx context.Context, req GeometryRequest) (GeometryResult, error) {
	return GeometryResult{Op: req.Op, AreaM2: 1}, nil
}
func (f *fakeService) PolygonStats(ctx context.Context, req StatsRequest) (StatsResult, error) {
	return StatsResult{Release: "test", Count: 0}, nil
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
