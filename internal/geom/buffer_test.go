package geom

import (
	"math"
	"testing"

	"github.com/jasonbot/where-am-i/internal/geo"
)

func TestQuadSegmentsFollowTolerance(t *testing.T) {
	cases := []struct {
		radius, tol float64
		wantQ       int
	}{
		{1, 1, 1},       // tolerance as big as the radius: a 4-point square
		{1, 0.3, 1},     // r(1-cos45) = 0.293 <= 0.3: still a square
		{1, 0.1, 2},     // square too coarse, an octagon is enough
		{1000, 1, 18},   // a kilometre within a metre
		{1609, 1, 23},   // a mile within a metre
		{1000, 0.1, 56}, // finer
		{10, 0.01, 18},  // scale-free: the same fraction gives the same segments
	}
	for _, c := range cases {
		got := QuadSegments(c.radius, c.tol)
		if got != c.wantQ {
			t.Errorf("QuadSegments(%.0f m, %.2f m) = %d, want %d", c.radius, c.tol, got, c.wantQ)
		}
		// Whatever it returns must actually meet the tolerance.
		if sag := Sagitta(c.radius, got); sag > c.tol+1e-9 {
			t.Errorf("r=%.0f tol=%.2f: q=%d leaves sagitta %.3f > tolerance", c.radius, c.tol, got, sag)
		}
	}
}

func TestQuadSegmentsMonotonicInRadius(t *testing.T) {
	prev := 0
	for _, r := range []float64{1, 10, 100, 1000, 10000} {
		q := QuadSegments(r, 1) // one metre tolerance at every scale
		if q < prev {
			t.Fatalf("segments fell from %d to %d as the radius grew to %.0f", prev, q, r)
		}
		prev = q
	}
	if prev < 40 {
		t.Fatalf("10 km within a metre only got %d segments per quadrant", prev)
	}
	if got := QuadSegments(10000, 0.1); got > 64 {
		t.Fatalf("segments not capped: %d", got)
	}
}

func TestPointBufferVertexCounts(t *testing.T) {
	pt, err := ParseGeoJSON([]byte(`{"type":"Point","coordinates":[-122.144079,37.738478]}`))
	if err != nil {
		t.Fatal(err)
	}

	// A 1 m buffer at 1 m tolerance is a handful of points, not a 64-gon.
	small, err := BufferTol(pt, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if n := small.DumpCoordinates().Length(); n > 6 {
		t.Fatalf("1 m buffer at 1 m tolerance has %d vertices, want <= 6", n)
	}
	if a := AreaM2(small); math.Abs(a-2.0) > 0.2 {
		t.Fatalf("1 m buffer at 1 m tolerance has area %.2f, want ~2 (a square)", a)
	}

	// A kilometre at the same tolerance needs real segments, and gets the area
	// right: 18 segments per quadrant is ~0.1% short of the circle.
	big, err := BufferTol(pt, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if nBig := big.DumpCoordinates().Length(); nBig < 70 || nBig > 80 {
		t.Fatalf("1 km buffer at 1 m tolerance has %d vertices, want ~73", nBig)
	}
	if want := math.Pi * 1e6; math.Abs(AreaM2(big)-want)/want > 0.01 {
		t.Fatalf("1 km buffer area %.0f, want ~%.0f", AreaM2(big), want)
	}

	// The default tolerance is scale-free: eight segments per quadrant, so 33
	// vertices, and the area is that of the ring, which inscribes the circle by
	// 0.64% — the tolerance the caller allowed.
	for _, r := range []float64{100, 5000} {
		b, err := Buffer(pt, r)
		if err != nil {
			t.Fatal(err)
		}
		want := math.Pi * r * r * 0.99359
		if rel := math.Abs(GeodesicAreaM2(b)-want) / want; rel > 0.001 {
			t.Errorf("default buffer r=%.0f: area %.2f, want ~%.2f (%.2f%% off)", r, GeodesicAreaM2(b), want, rel*100)
		}
		if n := b.DumpCoordinates().Length(); n != 33 { // 4 quadrants * 8 segments, closed
			t.Errorf("default buffer r=%.0f has %d vertices, want 33", r, n)
		}
	}
}

// TestPointBufferIsGeodesic is the one the plane cannot pass: at 65° north a
// plane with one scale factor puts the due-east vertex far too far away, and the
// ring of true geodesic destinations is exactly 10 km out in every direction.
func TestPointBufferIsGeodesic(t *testing.T) {
	const lon, lat, r = -122.144079, 65.0, 10000
	pt, err := ParseGeoJSON([]byte(`{"type":"Point","coordinates":[-122.144079,65.0]}`))
	if err != nil {
		t.Fatal(err)
	}
	buf, err := Buffer(pt, r)
	if err != nil {
		t.Fatal(err)
	}
	seq := buf.DumpCoordinates()
	for i := 0; i < seq.Length(); i++ {
		xy := seq.GetXY(i)
		if d := geo.GeodesicDistance(lon, lat, xy.X, xy.Y); math.Abs(d-r) > 0.01 {
			t.Fatalf("vertex %d is %.3f m out, want 10000", i, d)
		}
	}
	// Everything a little inside is in, everything a little outside is out — and
	// "inside" is a geodesic distance, so this is true due east as well, where a
	// flat plane is off by 1/cos(65°) = 2.4 times.
	for bearing := 0; bearing < 360; bearing += 15 {
		inLon, inLat := geo.GeodesicDestination(lon, lat, float64(bearing), r*0.99)
		outLon, outLat := geo.GeodesicDestination(lon, lat, float64(bearing), r*1.02)
		if !ContainsPoint(buf, inLon, inLat) {
			t.Errorf("bearing %d: a point 9.9 km out is outside the 10 km buffer", bearing)
		}
		if ContainsPoint(buf, outLon, outLat) {
			t.Errorf("bearing %d: a point 10.2 km out is inside the 10 km buffer", bearing)
		}
	}
	// And the area is the circle's, not an ellipse stretched by the latitude.
	want := math.Pi * r * r
	if rel := math.Abs(GeodesicAreaM2(buf)-want) / want; rel > 0.01 {
		t.Fatalf("10 km buffer at 65N: area %.0f, want ~%.0f (%.2f%% off)", GeodesicAreaM2(buf), want, rel*100)
	}
}

// TestLineBufferIsGeodesic checks a corridor that runs north: its width in
// longitude has to grow with the latitude, which is exactly what a plane with one
// scale factor cannot do.
func TestLineBufferIsGeodesic(t *testing.T) {
	const lon0, latS, latN, r = -122.10, 60.0, 60.9, 10000.0
	line, err := ParseGeoJSON([]byte(`{"type":"LineString","coordinates":[[-122.10,60.0],[-122.10,60.9]]}`))
	if err != nil {
		t.Fatal(err)
	}
	buf, err := Buffer(line, r)
	if err != nil {
		t.Fatal(err)
	}
	length := geo.GeodesicDistance(lon0, latS, lon0, latN)
	want := 2*r*length + math.Pi*r*r
	if rel := math.Abs(GeodesicAreaM2(buf)-want) / want; rel > 0.02 {
		t.Fatalf("line buffer area %.0f, want ~%.0f (%.2f%% off)", GeodesicAreaM2(buf), want, rel*100)
	}
	// At the far north end of the line the buffer reaches exactly 10 km east,
	// where a plane scaled at the line's middle would reach only 9.9 km.
	for _, c := range []struct {
		lat, bearing, dist float64
		inside             bool
	}{
		{latN, 90, r * 0.99, true},
		{latN, 90, r * 1.03, false},
		{latS, 90, r * 0.99, true},
		{latS, 90, r * 1.03, false},
		{latS, 180, r * 0.99, true}, // round cap below the end
		{latN, 0, r * 0.99, true},   // and above it
		{latN, 0, r * 1.03, false},
		{(latS + latN) / 2, 270, r * 0.99, true},
		{(latS + latN) / 2, 270, r * 1.03, false},
	} {
		x, y := geo.GeodesicDestination(lon0, c.lat, c.bearing, c.dist)
		if got := ContainsPoint(buf, x, y); got != c.inside {
			t.Errorf("lat %.2f bearing %.0f %.0f m: inside=%v, want %v", c.lat, c.bearing, c.dist, got, c.inside)
		}
	}
}

func TestBufferOfAnAreaIncludesTheArea(t *testing.T) {
	// A 200 m buffer of a polygon contains the polygon, and around the outside it
	// is a 200 m corridor: a point 190 m outside an edge is in.
	box, err := ParseGeoJSON([]byte(boxA))
	if err != nil {
		t.Fatal(err)
	}
	buf, err := Buffer(box, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !ContainsPoint(buf, -122.15, 37.73) {
		t.Fatal("the buffer of an area lost the area")
	}
	x, y := geo.GeodesicDestination(-122.15, 37.72, 180, 190) // 190 m south of the south edge
	if !ContainsPoint(buf, x, y) {
		t.Fatal("190 m outside the boundary is not in a 200 m buffer")
	}
	x, y = geo.GeodesicDestination(-122.15, 37.72, 180, 220)
	if ContainsPoint(buf, x, y) {
		t.Fatal("220 m outside the boundary is in a 200 m buffer")
	}
	// The buffer grows the box by 200 m all round, so its area is the box plus a
	// corridor: more than the box, less than the box plus a 400 m border square.
	boxArea := AreaM2(box)
	bufArea := GeodesicAreaM2(buf)
	if bufArea <= boxArea {
		t.Fatalf("buffer area %.0f did not grow the %.0f box", bufArea, boxArea)
	}
}

func TestSimplifyKeepsGeodesicTolerance(t *testing.T) {
	// A wiggly line: every vertex dropped must be within the tolerance of the
	// line that replaced it, measured geodesically.
	line, err := ParseGeoJSON([]byte(`{"type":"LineString","coordinates":[[0,60],[0.01,60.0005],[0.02,60],[0.03,60.0004],[0.04,60],[0.05,60.0006],[0.06,60]]}`))
	if err != nil {
		t.Fatal(err)
	}
	const tol = 70 // metres, more than the 55 m wiggle
	simple, err := Simplify(line, tol)
	if err != nil {
		t.Fatal(err)
	}
	orig, _ := line.AsLineString()
	out, _ := simple.AsLineString()
	if out.Coordinates().Length() >= orig.Coordinates().Length() {
		t.Fatalf("simplify did not drop anything")
	}
	// Each original vertex is within the tolerance of the simplified line.
	in := orig.Coordinates()
	kept := out.Coordinates()
	for i := 0; i < in.Length(); i++ {
		p := in.GetXY(i)
		best := math.Inf(1)
		for j := 1; j < kept.Length(); j++ {
			a, b := kept.GetXY(j-1), kept.GetXY(j)
			if d := geo.PointToSegmentM(p.X, p.Y, a.X, a.Y, b.X, b.Y); d < best {
				best = d
			}
		}
		if best > tol*1.02 {
			t.Fatalf("vertex %d sits %.1f m from the simplified line (tolerance %d)", i, best, 20)
		}
	}
	// A generous tolerance leaves a straight chord; a zero one touches nothing.
	if n := len(simplifySequence(in, 1e6, false)); n != 2 {
		t.Fatalf("a huge tolerance left %d vertices, want 2", n)
	}
	if n := len(simplifySequence(in, 1e-9, false)); n != in.Length() {
		t.Fatalf("a zero tolerance left %d vertices of %d", n, in.Length())
	}
}
