package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestTransitRouteHTTP: the coordinates and the walking and transfer settings
// reach the request, and an absent max_transfers stays absent instead of
// meaning "a single vehicle".
func TestTransitRouteHTTP(t *testing.T) {
	f := &fakeService{}
	srv := httptest.NewServer(Handler(f))
	defer srv.Close()

	res, err := http.Get(srv.URL + "/v1/transit/route?from=34.0522,-118.2437&to=34.0195,-118.4912" +
		"&start=2027-01-05T08:00:00-08:00&access_m=1200&window_minutes=90")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	req := f.lastRoute
	if req.From.Lat != 34.0522 || req.From.Lon != -118.2437 || req.To.Lat != 34.0195 || req.To.Lon != -118.4912 {
		t.Fatalf("ends = %+v -> %+v", req.From, req.To)
	}
	if req.Start != "2027-01-05T08:00:00-08:00" || req.AccessM != 1200 || req.WindowMinutes != 90 {
		t.Fatalf("request = %+v", req)
	}
	if req.MaxTransfers != nil {
		t.Fatalf("max_transfers absent, got %d", *req.MaxTransfers)
	}

	// An explicit 0 is a single vehicle, and must not be read as unset.
	get(t, srv, "/v1/transit/route?from=1,2&to=3,4&max_transfers=0")
	if f.lastRoute.MaxTransfers == nil || *f.lastRoute.MaxTransfers != 0 {
		t.Fatalf("max_transfers=0 request = %+v", f.lastRoute.MaxTransfers)
	}

	// POST takes the same request as JSON, with the transfer count as a number.
	body, _ := json.Marshal(map[string]any{
		"from":          map[string]float64{"lat": 34.05, "lon": -118.24},
		"to":            map[string]float64{"lat": 34.02, "lon": -118.49},
		"max_transfers": 3, "walk_graph": false,
	})
	post, err := http.Post(srv.URL+"/v1/transit/route", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer post.Body.Close()
	if post.StatusCode != http.StatusOK {
		t.Fatalf("POST status = %d", post.StatusCode)
	}
	if f.lastRoute.MaxTransfers == nil || *f.lastRoute.MaxTransfers != 3 {
		t.Fatalf("POST max_transfers = %+v", f.lastRoute.MaxTransfers)
	}
	if f.lastRoute.WalkGraph == nil || *f.lastRoute.WalkGraph {
		t.Fatalf("POST walk_graph = %+v", f.lastRoute.WalkGraph)
	}

	// Both ends are required, and the answer says which one is missing.
	if res, err := http.Get(srv.URL + "/v1/transit/route?from=34.05,-118.24"); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("route without to: status = %d", res.StatusCode)
		}
	}
}

// TestTransitRouteMCP: flat lat/lon fields in, an itinerary summary out.
func TestTransitRouteMCP(t *testing.T) {
	f := &fakeService{}
	cs := connect(t, f)

	text := call(t, cs, "transit_route", map[string]any{
		"from_lat": 34.0522, "from_lon": -118.2437,
		"to_lat": 34.0195, "to_lon": -118.4912,
		"start": "2027-01-05T08:00:00-08:00", "window_minutes": 120,
	})
	if f.lastRoute.From.Lat != 34.0522 || f.lastRoute.To.Lon != -118.4912 {
		t.Fatalf("route request = %+v", f.lastRoute)
	}
	if f.lastRoute.MaxTransfers != nil {
		t.Fatalf("max_transfers absent, got %d", *f.lastRoute.MaxTransfers)
	}
	if f.lastRoute.WindowMinutes != 120 {
		t.Fatalf("window_minutes = %v", f.lastRoute.WindowMinutes)
	}
	// The summary names the line and the operator, not just the stops.
	for _, want := range []string{"LA Metro Bus", "Union Station", "B", "subway", "41 min"} {
		if !strings.Contains(text, want) {
			t.Errorf("transit_route text = %q, missing %q", text, want)
		}
	}
}

// get performs a GET and fails the test on anything but 200.
func get(t *testing.T, srv *httptest.Server, path string) map[string]any {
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
