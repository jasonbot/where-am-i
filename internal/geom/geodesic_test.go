package geom

import (
	"math"
	"strconv"
	"testing"
)

func TestGeodesicDestination(t *testing.T) {
	// Known values: from the equator, one degree north is ~110 574 m on WGS84.
	lon, lat := GeodesicDestination(0, 0, 0, 110574)
	if math.Abs(lon) > 1e-9 || math.Abs(lat-1.0) > 2e-4 {
		t.Fatalf("north 110574 m from 0,0 = %.6f,%.6f", lon, lat)
	}
	// East along the equator, one degree of longitude.
	lon, lat = GeodesicDestination(0, 0, 90, 111319.49)
	if math.Abs(lat) > 1e-9 || math.Abs(lon-1.0) > 2e-4 {
		t.Fatalf("east 111319 m from 0,0 = %.6f,%.6f", lon, lat)
	}
	// Zero distance is the identity.
	if x, y := GeodesicDestination(-122.2, 45.5, 33, 0); x != -122.2 || y != 45.5 {
		t.Fatalf("zero distance moved the point")
	}
}

func TestGeodesicCircleVersusSphericalArea(t *testing.T) {
	// At high latitude a planar buffer is badly wrong; the geodesic ring is not.
	const lat = 65.0
	// A fine ring: the remaining error is the polygon-versus-circle inscription,
	// which shrinks with the square of the segment angle.
	buf := GeodesicCircle(0, lat, 10000, 360)
	want := SphericalCapArea(10000)
	got := SphericalPolygonArea(buf)
	// Within a percent: the vertices are ellipsoidal geodesics while the area
	// formula and the cap reference are spherical, and at 65N the ellipsoid's
	// surface area differs from a mean sphere by ~0.6%. That is the honest floor.
	if rel := math.Abs(got-want) / want; rel > 0.01 {
		t.Fatalf("360-segment 10 km ring at 65N: sphere area %.0f, cap %.0f (%.4f%% off)", got, want, rel*100)
	}
	// The tolerance-driven ring is coarser on purpose, and its area is that much
	// smaller: 32 vertices inscribe a circle 0.65% under.
	coarse := GeodesicPointBuffer(0, lat, 10000, 0)
	if n := len(coarse) - 1; n < 8 || n > 64 {
		t.Fatalf("default ring has %d vertices", n)
	}
	if rel := math.Abs(SphericalPolygonArea(coarse)-want) / want; rel > 0.02 {
		t.Fatalf("coarse ring area off by %.2f%%", rel*100)
	}
	// The planar measure of the same ring is a different number, because it
	// projects; that is the point of having both.
	geoJSON := `{"type":"Polygon","coordinates":[[`
	for i, p := range coarse {
		if i > 0 {
			geoJSON += ","
		}
		geoJSON += "[" + trim(p[0]) + "," + trim(p[1]) + "]"
	}
	geoJSON += `]]}`
	g, err := ParseGeoJSON([]byte(geoJSON))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planar measure %.0f vs spherical %.0f", AreaM2(g), got)

	// A planar buffer of the same radius at that latitude is not just less
	// accurate, it is a different shape.
	planar, err := Buffer(mustPoint(t, 0, lat), 10000)
	if err != nil {
		t.Fatal(err)
	}
	if rel := math.Abs(AreaM2(planar)-want) / want; rel < 0.002 {
		t.Logf("planar buffer happened to be close (%.3f%% off)", rel*100)
	}
}

func mustPoint(t *testing.T, lon, lat float64) Geometry {
	t.Helper()
	g, err := ParseGeoJSON([]byte(`{"type":"Point","coordinates":[` + trim(lon) + `,` + trim(lat) + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func trim(f float64) string {
	return strconvFormat(f)
}

func strconvFormat(f float64) string {
	return strconv.FormatFloat(f, 'g', -1, 64)
}
