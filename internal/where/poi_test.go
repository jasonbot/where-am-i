package where

import (
	"testing"

	"github.com/jscheier/where-am-i/internal/api"
	"github.com/parquet-go/parquet-go"
)

func TestMatchesCategory(t *testing.T) {
	hierarchy := []string{"food_and_drink", "restaurant"}
	cases := []struct {
		want  []string
		basic string
		prim  string
		res   bool
	}{
		{nil, "restaurant", "barbecue_restaurant", true},
		{[]string{"restaurant"}, "restaurant", "barbecue_restaurant", true},
		{[]string{"barbecue_restaurant"}, "restaurant", "barbecue_restaurant", true},
		{[]string{"food_and_drink"}, "restaurant", "barbecue_restaurant", true}, // hierarchy
		{[]string{"cafe"}, "restaurant", "barbecue_restaurant", false},
		{[]string{"RESTAURANT"}, "restaurant", "barbecue_restaurant", true}, // case
		{[]string{"", "cafe"}, "restaurant", "barbecue_restaurant", false},
		{[]string{"", "restaurant"}, "restaurant", "barbecue_restaurant", true},
	}
	for _, c := range cases {
		if got := matchesCategory(c.want, c.basic, c.prim, hierarchy); got != c.res {
			t.Errorf("matchesCategory(%v, %q, %q) = %v, want %v", c.want, c.basic, c.prim, got, c.res)
		}
	}
}

func TestParseAreaRadius(t *testing.T) {
	a, err := ParseArea(api.POIRequest{Point: &api.Point{Lon: -122.6765, Lat: 45.5231}})
	if err != nil {
		t.Fatal(err)
	}
	if a.RadiusM != 250 {
		t.Fatalf("default radius = %v", a.RadiusM)
	}
	if in, _ := a.Contains(-122.6765, 45.5231); !in {
		t.Fatal("centre not in its own circle")
	}
	if in, _ := a.Contains(-122.6765, 45.5331); in {
		t.Fatal("1 km away reported inside a 250 m circle")
	}
	b := a.BBox()
	if !b.Contains(-122.6765, 45.5231) {
		t.Fatalf("bbox %+v misses the centre", b)
	}
	if _, err := ParseArea(api.POIRequest{RadiusM: 1}); err == nil {
		t.Fatal("a request with neither point nor polygon was accepted")
	}
	if _, err := ParseArea(api.POIRequest{Point: &api.Point{}, RadiusM: 100000}); err == nil {
		t.Fatal("a 100 km radius was accepted")
	}
}

func TestParseGeoJSONPolygons(t *testing.T) {
	// A polygon with a deliberate hole, to check the hole is carried through.
	m, err := ParseGeoJSONPolygons([]byte(`{"type":"Polygon","coordinates":[
		[[-122.68,45.52],[-122.67,45.52],[-122.67,45.53],[-122.68,45.53],[-122.68,45.52]]
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	a := Area{Polygon: m}
	if in, _ := a.Contains(-122.675, 45.525); !in {
		t.Fatal("point inside the polygon reported outside")
	}
	if in, _ := a.Contains(-122.7, 45.525); in {
		t.Fatal("point outside the polygon reported inside")
	}
	if b := a.BBox(); b.XMin > -122.68 || b.XMax < -122.67 {
		t.Fatalf("bbox = %+v", b)
	}
	holey := []byte(`{"type":"Polygon","coordinates":[
		[[-122.68,45.52],[-122.67,45.52],[-122.67,45.53],[-122.68,45.53],[-122.68,45.52]],
		[[-122.678,45.524],[-122.675,45.524],[-122.675,45.527],[-122.678,45.527],[-122.678,45.524]]
	]}`)
	mh, err := ParseGeoJSONPolygons(holey)
	if err != nil {
		t.Fatal(err)
	}
	if (Area{Polygon: mh}).ContainsOrDie(-122.6765, 45.5255) {
		t.Fatal("a point inside the hole was reported inside the polygon")
	}
	if !(Area{Polygon: mh}).ContainsOrDie(-122.6790, 45.5290) {
		t.Fatal("a point between the hole and the edge was reported outside")
	}

	multi := []byte(`{"type":"MultiPolygon","coordinates":[
		[[[-122.68,45.52],[-122.67,45.52],[-122.67,45.53],[-122.68,45.53],[-122.68,45.52]]],
		[[[-122.60,45.50],[-122.59,45.50],[-122.59,45.51],[-122.60,45.51],[-122.60,45.50]]]
	]}`)
	m2, err := ParseGeoJSONPolygons(multi)
	if err != nil {
		t.Fatal(err)
	}
	if len(m2) != 2 {
		t.Fatalf("multipolygon members = %d", len(m2))
	}
	if !(Area{Polygon: m2}).ContainsOrDie(-122.595, 45.505) {
		t.Fatal("second member not searched")
	}

	for _, bad := range []string{
		`{"type":"LineString","coordinates":[[0,0],[1,1]]}`,
		`{"type":"Polygon","coordinates":[]}`,
		`not json`,
	} {
		if _, err := ParseGeoJSONPolygons([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestFirstRep(t *testing.T) {
	reps := [][]parquet.Value{{{}, {}}}
	if got := firstRep(reps, -1); got != "" {
		t.Fatalf("negative index = %q", got)
	}
	if got := firstRep(reps, 5); got != "" {
		t.Fatalf("out of range index = %q", got)
	}
	if got := firstRep(nil, 0); got != "" {
		t.Fatalf("nil reps = %q", got)
	}
}

// ContainsOrDie keeps the test above readable.
func (a Area) ContainsOrDie(lon, lat float64) bool {
	in, _ := a.Contains(lon, lat)
	return in
}
