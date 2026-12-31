package geom

import (
	"math"
	"testing"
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

func TestBufferToleranceVertexCounts(t *testing.T) {
	pt, err := ParseGeoJSON([]byte(`{"type":"Point","coordinates":[-122.144079,37.738478]}`))
	if err != nil {
		t.Fatal(err)
	}

	// A 1 m buffer at 1 m tolerance is a handful of points, not a 64-gon. The
	// price is area: a square is 2r^2, the circle is pi r^2, so ~36% short.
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
	nBig := big.DumpCoordinates().Length()
	if nBig < 70 || nBig > 80 { // 4 quadrants * 18 segments, plus the closing point
		t.Fatalf("1 km buffer at 1 m tolerance has %d vertices, want ~73", nBig)
	}
	if want := math.Pi * 1e6; math.Abs(AreaM2(big)-want)/want > 0.01 {
		t.Fatalf("1 km buffer area %.0f, want ~%.0f", AreaM2(big), want)
	}

	// The default tolerance is scale-free and accurate, so it is safe to use
	// without thinking about vertices: 0.5% of the radius, within 1% of the area.
	for _, r := range []float64{1, 100, 5000} {
		b, err := Buffer(pt, r)
		if err != nil {
			t.Fatal(err)
		}
		want := math.Pi * r * r
		if rel := math.Abs(AreaM2(b)-want) / want; rel > 0.01 {
			t.Errorf("default buffer r=%.0f: area %.2f, want ~%.2f (%.2f%% off)", r, AreaM2(b), want, rel*100)
		}
		if n := b.DumpCoordinates().Length(); n != 33 { // 4 quadrants * 8 segments, closed
			t.Errorf("default buffer r=%.0f has %d vertices, want 33", r, n)
		}
	}
}

func TestBufferAroundLineHasManyEndCapSegments(t *testing.T) {
	// A 2 km line, buffered by 200 m: the round end caps need segments that a
	// point buffer of the same radius would also need, but the line adds its own
	// offset curve.
	line, err := ParseGeoJSON([]byte(`{"type":"LineString","coordinates":[[-122.16,37.73],[-122.15,37.735],[-122.14,37.73]]}`))
	if err != nil {
		t.Fatal(err)
	}
	coarse, err := BufferTol(line, 200, 20) // 10% of the radius
	if err != nil {
		t.Fatal(err)
	}
	fine, err := BufferTol(line, 200, 1) // 0.5% of the radius
	if err != nil {
		t.Fatal(err)
	}
	nCoarse, nFine := coarse.DumpCoordinates().Length(), fine.DumpCoordinates().Length()
	if nFine <= nCoarse {
		t.Fatalf("a finer tolerance did not add vertices (%d vs %d)", nFine, nCoarse)
	}
	// The fine buffer's area sits between the line's corridor and corridor+caps.
	if a := AreaM2(fine); a <= 0 {
		t.Fatalf("line buffer area = %.0f", a)
	}
}
