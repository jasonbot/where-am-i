package geo

import (
	"encoding/binary"
	"errors"
	"math"
)

// XY is a lon/lat coordinate.
type XY struct {
	X, Y float64
}

// Shape is a decoded WKB geometry: a point, a line, or one or more polygons.
type Shape struct {
	Point *XY
	Line  []XY
	Polys []Poly
}

// Poly is a polygon with holes; rings are not required to be closed.
type Poly struct {
	Exterior []XY
	Holes    [][]XY
	bbox     Rect
	valid    bool
}

// Multi is a set of polygons; Contains is true if any of them holds the point.
type Multi []Poly

var errWKB = errors.New("geo: malformed WKB")

// WKB types, per the OGC and ISO simple-features encodings.
const (
	wkbPoint      = 1
	wkbLineString = 2
	wkbPolygon    = 3
)

// ParseWKB decodes the WKB a geometry column carries. Only points and polygons
// (single or multi) are interesting here; lines and other types parse to an
// empty Shape rather than an error.
func ParseWKB(b []byte) (Shape, error) {
	if len(b) < 5 {
		return Shape{}, errWKB
	}
	d := &decoder{b: b}
	bo := d.b[0]
	switch bo {
	case 0x00:
		d.le = false
	case 0x01:
		d.le = true
	default:
		return Shape{}, errWKB
	}
	d.off = 1
	typ := d.u32()
	dims := 2
	if typ >= 1000 { // ISO WKB with a dimension suffix
		typ -= 1000
		dims = 3
	}
	typ &= 0xFF
	switch typ {
	case wkbPoint:
		lon, lat := d.f64(), d.f64()
		if d.err != nil {
			return Shape{}, d.err
		}
		p := XY{lon, lat}
		return Shape{Point: &p}, nil
	case wkbLineString:
		n := d.u32()
		if d.err != nil {
			return Shape{}, d.err
		}
		line := make([]XY, 0, n)
		for i := uint32(0); i < n; i++ {
			x := d.f64()
			y := d.f64()
			if dims == 3 {
				d.f64()
			}
			if d.err != nil {
				return Shape{}, d.err
			}
			line = append(line, XY{x, y})
		}
		return Shape{Line: line}, nil
	case wkbPolygon:
		p, err := d.polygon(dims)
		if err != nil {
			return Shape{}, err
		}
		return Shape{Polys: []Poly{p}}, nil
	case 6: // MultiPolygon
		n := d.u32()
		if d.err != nil {
			return Shape{}, d.err
		}
		var out []Poly
		for i := uint32(0); i < n; i++ {
			// Each member repeats its own byte order and type.
			if len(d.b[d.off:]) < 5 {
				return Shape{}, errWKB
			}
			d.le = d.b[d.off] == 0x01
			d.off++
			t := d.u32()
			dm := dims
			if t >= 1000 {
				t -= 1000
				dm = 3
			}
			if t&0xFF != wkbPolygon {
				return Shape{}, errWKB
			}
			p, err := d.polygon(dm)
			if err != nil {
				return Shape{}, err
			}
			out = append(out, p)
		}
		return Shape{Polys: out}, nil
	default:
		return Shape{}, nil
	}
}

type decoder struct {
	b   []byte
	off int
	le  bool
	err error
}

func (d *decoder) u32() uint32 {
	if d.err != nil {
		return 0
	}
	if d.off+4 > len(d.b) {
		d.err = errWKB
		return 0
	}
	var v uint32
	if d.le {
		v = binary.LittleEndian.Uint32(d.b[d.off:])
	} else {
		v = binary.BigEndian.Uint32(d.b[d.off:])
	}
	d.off += 4
	return v
}

func (d *decoder) f64() float64 {
	if d.err != nil {
		return 0
	}
	if d.off+8 > len(d.b) {
		d.err = errWKB
		return 0
	}
	var v uint64
	if d.le {
		v = binary.LittleEndian.Uint64(d.b[d.off:])
	} else {
		v = binary.BigEndian.Uint64(d.b[d.off:])
	}
	d.off += 8
	return math.Float64frombits(v)
}

func (d *decoder) ring(dims int) []XY {
	n := d.u32()
	if d.err != nil {
		return nil
	}
	out := make([]XY, 0, n)
	for i := uint32(0); i < n; i++ {
		x := d.f64()
		y := d.f64()
		if dims == 3 {
			d.f64()
		}
		if d.err != nil {
			return nil
		}
		out = append(out, XY{x, y})
	}
	return out
}

func (d *decoder) polygon(dims int) (Poly, error) {
	n := d.u32()
	if d.err != nil {
		return Poly{}, d.err
	}
	if n == 0 {
		return Poly{}, errWKB
	}
	p := Poly{}
	p.Exterior = d.ring(dims)
	for i := uint32(1); i < n; i++ {
		h := d.ring(dims)
		if len(h) > 0 {
			p.Holes = append(p.Holes, h)
		}
	}
	if d.err != nil {
		return Poly{}, d.err
	}
	if len(p.Exterior) < 3 {
		return Poly{}, errWKB
	}
	p.computeBBox()
	return p, nil
}

func (p *Poly) computeBBox() {
	r := Rect{XMin: math.Inf(1), YMin: math.Inf(1), XMax: math.Inf(-1), YMax: math.Inf(-1)}
	for _, pt := range p.Exterior {
		r.XMin = math.Min(r.XMin, pt.X)
		r.YMin = math.Min(r.YMin, pt.Y)
		r.XMax = math.Max(r.XMax, pt.X)
		r.YMax = math.Max(r.YMax, pt.Y)
	}
	p.bbox = r
	p.valid = r.XMin <= r.XMax && r.YMin <= r.YMax
}

// NewPoly builds a polygon from rings and computes its bounding box.
func NewPoly(exterior []XY, holes [][]XY) Poly {
	p := Poly{Exterior: exterior, Holes: holes}
	if len(exterior) >= 3 {
		p.computeBBox()
	}
	return p
}

// BBox is the polygon's bounding box.
func (p *Poly) BBox() Rect { return p.bbox }

// Contains reports whether the point is inside the polygon and outside its holes.
func (p *Poly) Contains(x, y float64) bool {
	if !p.valid || x < p.bbox.XMin || x > p.bbox.XMax || y < p.bbox.YMin || y > p.bbox.YMax {
		return false
	}
	if !ringContains(p.Exterior, x, y) {
		return false
	}
	for _, h := range p.Holes {
		if ringContains(h, x, y) {
			return false
		}
	}
	return true
}

// BBox is the union of the polygons' bounding boxes.
func (m Multi) BBox() Rect {
	r := Rect{XMin: math.Inf(1), YMin: math.Inf(1), XMax: math.Inf(-1), YMax: math.Inf(-1)}
	for i := range m {
		b := m[i].BBox()
		r.XMin = math.Min(r.XMin, b.XMin)
		r.YMin = math.Min(r.YMin, b.YMin)
		r.XMax = math.Max(r.XMax, b.XMax)
		r.YMax = math.Max(r.YMax, b.YMax)
	}
	return r
}

// Contains reports whether any polygon in the multi holds the point.
func (m Multi) Contains(x, y float64) bool {
	for i := range m {
		if m[i].Contains(x, y) {
			return true
		}
	}
	return false
}

// ringContains is the standard crossing-number test.
func ringContains(ring []XY, x, y float64) bool {
	inside := false
	for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
		xi, yi := ring[i].X, ring[i].Y
		xj, yj := ring[j].X, ring[j].Y
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			inside = !inside
		}
	}
	return inside
}

// ParseWKBLine decodes a WKB LineString, which is what a transportation
// segment's geometry is.
func ParseWKBLine(b []byte) ([]XY, bool) {
	s, err := ParseWKB(b)
	if err != nil || len(s.Line) < 2 {
		return nil, false
	}
	return s.Line, true
}

// ParseWKBPoint decodes a WKB point, which is the common case for places,
// addresses and division centroids.
func ParseWKBPoint(b []byte) (lon, lat float64, ok bool) {
	s, err := ParseWKB(b)
	if err != nil || s.Point == nil {
		return 0, 0, false
	}
	return s.Point.X, s.Point.Y, true
}
