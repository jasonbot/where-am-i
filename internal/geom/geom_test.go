package geom

import (
	"fmt"
	"math"
	"testing"
)

const boxA = `{"type":"Polygon","coordinates":[[[-122.16,37.72],[-122.14,37.72],[-122.14,37.74],[-122.16,37.74],[-122.16,37.72]]]}`
const boxB = `{"type":"Polygon","coordinates":[[[-122.15,37.73],[-122.13,37.73],[-122.13,37.75],[-122.15,37.75],[-122.15,37.73]]]}`

func TestBufferArea(t *testing.T) {
	pt, err := ParseGeoJSON([]byte(`{"type":"Point","coordinates":[-122.144079,37.738478]}`))
	if err != nil {
		t.Fatal(err)
	}
	buf, err := Buffer(pt, 500)
	if err != nil {
		t.Fatal(err)
	}
	area := AreaM2(buf)
	want := math.Pi * 500 * 500
	if rel := math.Abs(area-want) / want; rel > 0.02 {
		t.Fatalf("500 m buffer area = %.0f m2, want ~%.0f (%.1f%% off)", area, want, rel*100)
	}
	// The buffered shape must contain the point and a point 400 m north of it.
	if !ContainsPoint(buf, -122.144079, 37.738478) {
		t.Fatal("buffer misses its own centre")
	}
	if !ContainsPoint(buf, -122.144079, 37.738478+400/111195.0) {
		t.Fatal("buffer misses a point 400 m inside it")
	}
	if rel := math.Abs(LengthM(buf)-2*math.Pi*500) / (2 * math.Pi * 500); rel > 0.02 {
		t.Fatalf("buffer perimeter off by %.1f%%", rel*100)
	}
}

func TestIntersectUnionDifference(t *testing.T) {
	a, err := ParseGeoJSON([]byte(boxA))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseGeoJSON([]byte(boxB))
	if err != nil {
		t.Fatal(err)
	}
	inter, err := Intersection(a, b)
	if err != nil {
		t.Fatal(err)
	}
	// Both boxes are 0.02 deg square; they overlap by 0.01 x 0.01 deg, a quarter
	// of each.
	ra, rb, ri := AreaM2(a), AreaM2(b), AreaM2(inter)
	if math.Abs(ri/((ra+rb)/2)-0.25) > 0.01 {
		t.Fatalf("intersection area %.0f vs halves %.0f/%.0f", ri, ra, rb)
	}

	un, err := Union(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if u := AreaM2(un); math.Abs(u-(ra+rb-ri))/(ra+rb-ri) > 0.001 {
		t.Fatalf("union area %.0f, want %.0f", u, ra+rb-ri)
	}

	diff, err := Difference(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if d := AreaM2(diff); math.Abs(d-(ra-ri))/ra > 0.01 {
		t.Fatalf("difference area %.0f, want %.0f", d, ra-ri)
	}

	// A disjoint pair intersects to nothing.
	far, err := ParseGeoJSON([]byte(`{"type":"Polygon","coordinates":[[[10,10],[10.1,10],[10.1,10.1],[10,10.1],[10,10]]]}`))
	if err != nil {
		t.Fatal(err)
	}
	emptyInter, err := Intersection(a, far)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEmpty(emptyInter) {
		t.Fatal("disjoint boxes intersected to something")
	}
}

func TestParseGeoJSONFeatureAndCollection(t *testing.T) {
	feat := `{"type":"Feature","properties":{},"geometry":{"type":"Point","coordinates":[1,2]}}`
	g, err := ParseGeoJSON([]byte(feat))
	if err != nil {
		t.Fatal(err)
	}
	if g.IsEmpty() {
		t.Fatal("feature parsed to nothing")
	}
	fc := `{"type":"FeatureCollection","features":[` + feat + `,` + feat + `]}`
	if _, err := ParseGeoJSON([]byte(fc)); err != nil {
		t.Fatalf("feature collection: %v", err)
	}
	if _, err := ParseGeoJSON([]byte(`{"type":"FeatureCollection","features":[]}`)); err == nil {
		t.Fatal("empty collection accepted")
	}
	if _, err := ParseGeoJSON([]byte(`not json`)); err == nil {
		t.Fatal("junk accepted")
	}
}

func TestSimplifyAndEnvelope(t *testing.T) {
	pt, _ := ParseGeoJSON([]byte(`{"type":"Point","coordinates":[-122.144079,37.738478]}`))
	buf, err := Buffer(pt, 200)
	if err != nil {
		t.Fatal(err)
	}
	simple, err := Simplify(buf, 20)
	if err != nil {
		t.Fatal(err)
	}
	if nSimple, nBuf := simple.DumpCoordinates().Length(), buf.DumpCoordinates().Length(); nSimple >= nBuf {
		t.Fatalf("simplify did not drop vertices (%d vs %d)", nSimple, nBuf)
	}
	minLon, minLat, maxLon, maxLat := Envelope(buf)
	if !(minLon < -122.144 && maxLon > -122.144 && minLat < 37.738 && maxLat > 37.738) {
		t.Fatalf("envelope %v %v %v %v", minLon, minLat, maxLon, maxLat)
	}
}

// ellipsoidCellArea is an independent reference: the same area by a two-track
// Gauss–Legendre quadrature of the ellipsoid's area element dA = M·N·cosφ dφ dλ,
// built from the meridional and prime-vertical radii rather than from the
// authalic ordinate the implementation sums.
func ellipsoidCellArea(lon1, lat1, lon2, lat2 float64) float64 {
	const f = 1 / 298.257223563
	const e2 = f * (2 - f)
	mn := func(sinPhi float64) float64 { // M(φ)·N(φ)·cosφ per rad², cosφ folded in below
		den := 1 - e2*sinPhi*sinPhi
		return 6378137 * 6378137 * (1 - e2) / (den * den)
	}
	var total float64
	for _, u := range gaussLegendre {
		phi := (lat1 + u.x*(lat2-lat1)) * math.Pi / 180
		for _, v := range gaussLegendre {
			total += u.w * v.w * mn(math.Sin(phi)) * math.Cos(phi)
		}
	}
	dLat := (lat2 - lat1) * math.Pi / 180
	dLon := (lon2 - lon1) * math.Pi / 180
	return total * dLat * dLon
}

func TestAreaMatchesEllipsoidElement(t *testing.T) {
	cases := [][4]float64{
		{0, 0, 1, 1},
		{10, 45, 11, 46},
		{-122.16, 37.72, -122.14, 37.74},
		{100, -60, 110, -50},
	}
	for _, c := range cases {
		g, err := ParseGeoJSON([]byte(fmt.Sprintf(
			`{"type":"Polygon","coordinates":[[[%g,%g],[%g,%g],[%g,%g],[%g,%g],[%g,%g]]]}`,
			c[0], c[1], c[2], c[1], c[2], c[3], c[0], c[3], c[0], c[1])))
		if err != nil {
			t.Fatal(err)
		}
		got := AreaM2(g)
		want := ellipsoidCellArea(c[0], c[1], c[2], c[3])
		if rel := math.Abs(got-want) / want; rel > 1e-12 {
			t.Fatalf("cell %v: area %.6f m2, element quadrature %.6f (%.3g off)", c, got, want, rel)
		}
	}
}

func TestAreaWholeEllipsoid(t *testing.T) {
	// Four 90° lunes make the whole ellipsoid, 510 065 621.724 km² for WGS84.
	lune, err := ParseGeoJSON([]byte(`{"type":"Polygon","coordinates":[[[0,-90],[90,-90],[90,90],[0,90],[0,-90]]]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := 4 * AreaM2(lune)
	const want = 5.100656217240886e14
	if rel := math.Abs(got-want) / want; rel > 1e-9 {
		t.Fatalf("whole ellipsoid %.6e m2, want %.6e (%.3g off)", got, want, rel)
	}
}

func TestAreaNotFlat(t *testing.T) {
	// A 10° square at 45N: the flat answer, one plane around the centre, is a
	// good fraction of a percent off; the ellipsoidal one is not.
	g, err := ParseGeoJSON([]byte(`{"type":"Polygon","coordinates":[[[0,45],[10,45],[10,55],[0,55],[0,45]]]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := ellipsoidCellArea(0, 45, 10, 55)
	got := AreaM2(g)
	if rel := math.Abs(got-want) / want; rel > 1e-12 {
		t.Fatalf("10 deg square: %.6f m2, want %.6f", got, want)
	}
	// What a plane would say: one scale factor for latitude and one for
	// longitude, taken at the shape's middle.
	const perLatDeg = 111195.0
	perLonDeg := perLatDeg * math.Cos(50*math.Pi/180)
	flat := 10 * perLonDeg * 10 * perLatDeg
	if rel := math.Abs(flat-want) / want; rel < 1e-3 {
		t.Fatalf("the flat answer (%.6f) is within %.1g of the ellipsoidal one; the test cannot tell them apart", flat, rel)
	}
}

func TestAreaHolesAndAntimeridian(t *testing.T) {
	// A square with a quarter-size hole keeps three quarters of its area.
	sq, err := ParseGeoJSON([]byte(`{"type":"Polygon","coordinates":[[[0,0],[2,0],[2,2],[0,2],[0,0]]]}`))
	if err != nil {
		t.Fatal(err)
	}
	holed, err := ParseGeoJSON([]byte(`{"type":"Polygon","coordinates":[[[0,0],[2,0],[2,2],[0,2],[0,0]],[[0.5,0.5],[1.5,0.5],[1.5,1.5],[0.5,1.5],[0.5,0.5]]]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := ellipsoidCellArea(0, 0, 2, 2) - ellipsoidCellArea(0.5, 0.5, 1.5, 1.5)
	if rel := math.Abs(AreaM2(holed)-want) / want; rel > 1e-12 {
		t.Fatalf("holed square %.3f, want %.3f (plain square is %.3f)", AreaM2(holed), want, AreaM2(sq))
	}
	// A ring straddling the antimeridian measures the same as the one shifted west.
	west, err := ParseGeoJSON([]byte(`{"type":"Polygon","coordinates":[[[-180,-1],[-179,-1],[-179,1],[-180,1],[-180,-1]]]}`))
	if err != nil {
		t.Fatal(err)
	}
	east, err := ParseGeoJSON([]byte(`{"type":"Polygon","coordinates":[[[179,-1],[180,-1],[180,1],[179,1],[179,-1]]]}`))
	if err != nil {
		t.Fatal(err)
	}
	if rel := math.Abs(AreaM2(west)-AreaM2(east)) / AreaM2(west); rel > 1e-12 {
		t.Fatalf("antimeridian halves differ: %.6f vs %.6f", AreaM2(west), AreaM2(east))
	}
}
