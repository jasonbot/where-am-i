package geo

import "testing"

func TestAroundAndDistance(t *testing.T) {
	r := Around(-122.6765, 45.5231, 500)
	if !r.Contains(-122.6765, 45.5231) {
		t.Fatal("box does not contain its own centre")
	}
	// 500 m north must be inside, 5 km north outside.
	lat := 45.5231 + 500/111320.0
	if !r.Contains(-122.6765, lat) {
		t.Fatal("500 m north fell outside the box")
	}
	if r.Contains(-122.6765, 45.5231+5000/111320.0) {
		t.Fatal("5 km north fell inside the box")
	}
	if d := DistanceM(-122.6765, 45.5231, -122.6765, 45.5231); d != 0 {
		t.Fatalf("distance to self = %v", d)
	}
	if d := DistanceM(0, 0, 0, 1); d < 110500 || d > 110650 {
		t.Fatalf("one degree of latitude = %v m, want 110574", d)
	}
	if d := DistanceM(0, 0, 1, 0); d < 111250 || d > 111400 {
		t.Fatalf("one degree of longitude at the equator = %v m, want 111319", d)
	}
}

func TestRectWrap(t *testing.T) {
	r := Around(179.999, 0, 5000) // crosses the antimeridian
	if r.XMin <= r.XMax {
		t.Fatalf("expected a wrapping box, got %+v", r)
	}
	if !r.Contains(179.999, 0) || !r.Contains(-179.999, 0) {
		t.Fatalf("wrapping box misses a point on one side: %+v", r)
	}
}
