package geo

import (
	"encoding/binary"
	"math"
	"testing"
)

type wbuf struct{ b []byte }

func (w *wbuf) u32(v uint32) *wbuf {
	var x [4]byte
	binary.LittleEndian.PutUint32(x[:], v)
	w.b = append(w.b, x[:]...)
	return w
}

func (w *wbuf) f64(v float64) *wbuf {
	var x [8]byte
	binary.LittleEndian.PutUint64(x[:], math.Float64bits(v))
	w.b = append(w.b, x[:]...)
	return w
}

func (w *wbuf) ring(pts ...XY) *wbuf {
	w.u32(uint32(len(pts)))
	for _, p := range pts {
		w.f64(p.X)
		w.f64(p.Y)
	}
	return w
}

// square is a unit square with a hole, in lon/lat.
func squareWKB() []byte {
	w := &wbuf{b: []byte{0x01}}
	w.u32(3) // polygon
	w.u32(2) // two rings: exterior and hole
	w.ring(XY{0, 0}, XY{10, 0}, XY{10, 10}, XY{0, 10}, XY{0, 0})
	w.ring(XY{4, 4}, XY{6, 4}, XY{6, 6}, XY{4, 6}, XY{4, 4})
	return w.b
}

func TestParseWKBPolygon(t *testing.T) {
	s, err := ParseWKB(squareWKB())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Polys) != 1 {
		t.Fatalf("got %d polygons", len(s.Polys))
	}
	p := s.Polys[0]
	if b := p.BBox(); b.XMin != 0 || b.YMax != 10 {
		t.Fatalf("bbox = %+v", b)
	}
	for _, c := range []struct {
		x, y float64
		in   bool
	}{
		{1, 1, true},   // inside
		{5, 5, false},  // inside the hole
		{11, 5, false}, // outside
		{-1, 5, false},
		{7, 7, true}, // inside the exterior, outside the hole
	} {
		if got := p.Contains(c.x, c.y); got != c.in {
			t.Errorf("Contains(%.1f,%.1f) = %v, want %v", c.x, c.y, got, c.in)
		}
	}
}

func TestParseWKBPointAndMulti(t *testing.T) {
	w := &wbuf{b: []byte{0x01}}
	w.u32(1).f64(-122.6765).f64(45.5231)
	lon, lat, ok := ParseWKBPoint(w.b)
	if !ok || math.Abs(lon+122.6765) > 1e-9 || math.Abs(lat-45.5231) > 1e-9 {
		t.Fatalf("point = %v %v %v", lon, lat, ok)
	}

	// MultiPolygon with two members: the second one covers the probe point.
	m := &wbuf{b: []byte{0x01}}
	m.u32(6).u32(2)
	sub := func(x0 float64) *wbuf {
		s := &wbuf{b: []byte{0x01}}
		s.u32(3).u32(1)
		s.ring(XY{x0, 0}, XY{x0 + 1, 0}, XY{x0 + 1, 1}, XY{x0, 1}, XY{x0, 0})
		return s
	}
	m.b = append(m.b, sub(0).b...)
	m.b = append(m.b, sub(5).b...)
	s, err := ParseWKB(m.b)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Polys) != 2 {
		t.Fatalf("multipolygon members = %d", len(s.Polys))
	}
	if !Multi(s.Polys).Contains(5.5, 0.5) || Multi(s.Polys).Contains(2.5, 0.5) {
		t.Fatal("multipolygon containment is wrong")
	}
}

func TestParseWKBRejectsGarbage(t *testing.T) {
	for _, b := range [][]byte{nil, {0x02}, {0x01, 0x03, 0x00}} {
		if _, err := ParseWKB(b); err == nil {
			t.Fatalf("parsed %v as WKB", b)
		}
	}
	// A linestring is not interesting but must not be an error.
	w := &wbuf{b: []byte{0x01}}
	w.u32(2).ring(XY{0, 0}, XY{1, 1})
	if s, err := ParseWKB(w.b); err != nil || s.Point != nil || len(s.Polys) != 0 {
		t.Fatalf("linestring = %+v %v", s, err)
	}
}

func TestParseWKBLineString(t *testing.T) {
	w := &wbuf{b: []byte{0x01}}
	w.u32(2) // linestring
	w.u32(3)
	w.f64(-122.68).f64(45.52)
	w.f64(-122.67).f64(45.53)
	w.f64(-122.66).f64(45.54)
	line, ok := ParseWKBLine(w.b)
	if !ok || len(line) != 3 {
		t.Fatalf("line = %v %v", line, ok)
	}
	if line[2].X != -122.66 || line[2].Y != 45.54 {
		t.Fatalf("last point = %v", line[2])
	}
	// A point is not a line.
	p := &wbuf{b: []byte{0x01}}
	p.u32(1).f64(0).f64(0)
	if _, ok := ParseWKBLine(p.b); ok {
		t.Fatal("a point decoded as a line")
	}
}
