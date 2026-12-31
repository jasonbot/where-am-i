package geom

import (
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
