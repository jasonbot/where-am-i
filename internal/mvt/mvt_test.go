package mvt

import "testing"

func TestDecodeGeometry(t *testing.T) {
	// MoveTo(1) 0,0 ; LineTo(2) 10,0 0,10 ; ClosePath
	moveTo := uint32(1<<3 | 1)
	lineTo := uint32(2<<3 | 2)
	closePath := uint32(7<<3 | 1)
	g := []uint32{moveTo, 0, 0, lineTo, 20, 0, 0, 20, closePath}

	f := Feature{Type: Polygon}
	decodeGeometry(&f, g)
	if len(f.Rings) != 1 {
		t.Fatalf("rings = %d, want 1", len(f.Rings))
	}
	want := []Pt{{0, 0}, {10, 0}, {10, 10}}
	if len(f.Rings[0]) != len(want) {
		t.Fatalf("ring = %v", f.Rings[0])
	}
	for i := range want {
		if f.Rings[0][i] != want[i] {
			t.Fatalf("ring[%d] = %v, want %v", i, f.Rings[0][i], want[i])
		}
	}
}

func TestDecodeGeometryPoints(t *testing.T) {
	// A point feature: MoveTo with count 2, i.e. (2<<3)|1, then two zigzag pairs.
	g := []uint32{2<<3 | 1, 10, 10, 4, 4}
	f := Feature{Type: Point}
	decodeGeometry(&f, g)
	if len(f.Points) != 2 || len(f.Rings) != 0 {
		t.Fatalf("points = %v rings = %v", f.Points, f.Rings)
	}
	if f.Points[0] != (Pt{5, 5}) || f.Points[1] != (Pt{7, 7}) {
		t.Fatalf("points = %v", f.Points)
	}
}

func TestProp(t *testing.T) {
	l := Layer{Keys: []string{"id", "subtype"}, Values: []Value{{Kind: 's', S: "abc"}, {Kind: 's', S: "locality"}}}
	f := Feature{Tags: []uint32{0, 0, 1, 1}}
	if v, ok := l.Prop(f, "subtype"); !ok || v != "locality" {
		t.Fatalf("Prop = %q %v", v, ok)
	}
	if _, ok := l.Prop(f, "missing"); ok {
		t.Fatal("found a property that is not there")
	}
}
