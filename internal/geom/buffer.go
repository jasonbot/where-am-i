package geom

// The buffer is built on the ellipsoid, not on a plane. A point buffer is a ring
// of exact geodesic destinations; a line or an area is the union of *stadiums*,
// one per (short) piece of every edge: the two curves at exactly the buffer
// distance to either side of the piece, closed by half-circles of exact geodesic
// destinations around its ends. The union of those stadiums, together with the
// original area, is precisely the set of points within the distance of the
// input — set-theoretically exact, with only the chord-versus-arc error of the
// sampled arcs left, which is what the tolerance controls.
//
// A plane cannot express this. Project the shape onto a metre plane and "500 m"
// becomes 500 m with a single scale factor, so at 60° north a 10 km buffer comes
// out half again too long in longitude; there is no scale factor here at all.

import (
	"fmt"
	"math"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/peterstace/simplefeatures/geom"
)

// Buffer grows a geometry by a distance in metres over the WGS84 ellipsoid,
// approximating round caps and joins with as few segments as the tolerance
// allows.
func Buffer(g Geometry, metres float64) (Geometry, error) {
	return BufferTol(g, metres, 0)
}

// BufferTol is Buffer with an explicit tolerance in metres: the polygon may cut
// the corner of the true circular arc by at most this much. The segment count
// follows from the geometry of that: a chord subtending angle θ leaves a sagitta
// of r(1−cos(θ/2)), so with q segments per quadrant the error is
// r(1−cos(π/(4q))).
//
// That is what makes a 1 m buffer 4 or 5 points at a 1 m tolerance while a mile
// long line buffered by a mile needs ~90, instead of every buffer being the same
// 64-segment circle.
func BufferTol(g Geometry, metres, tolerance float64) (Geometry, error) {
	if metres == 0 {
		return g, nil
	}
	if g.IsEmpty() {
		return Geometry{}, nil
	}
	r := math.Abs(metres)
	if tolerance <= 0 {
		tolerance = r * DefaultTolerance
	}
	if tolerance >= r {
		tolerance = r * 0.999
	}
	q := QuadSegments(r, tolerance)
	// One quadrant of the circle is π/(2q) of arc, so the offset curve is sampled
	// at that same spacing along each edge: the chord error is then the sagitta
	// the tolerance asked for.
	step := r * math.Pi / (2 * float64(q))

	parts := make([]Geometry, 0, 8)
	bufferedParts(g, r, step, 4*q, &parts)
	switch len(parts) {
	case 0:
		return Geometry{}, nil
	case 1:
		return parts[0], nil
	}
	out, err := geom.UnionMany(parts)
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: buffer: %w", err)
	}
	return out, nil
}

// bufferedParts appends, for each element of g, the geodesic pieces whose union
// is that element's buffer.
func bufferedParts(g Geometry, r, step float64, segs int, out *[]Geometry) {
	switch {
	case g.IsPoint():
		p, _ := g.AsPoint()
		xy, _ := p.XY()
		*out = append(*out, circlePolygon(xy.X, xy.Y, r, segs, true))
	case g.IsMultiPoint():
		mp, _ := g.AsMultiPoint()
		for i := 0; i < mp.NumPoints(); i++ {
			xy, _ := mp.PointN(i).XY()
			*out = append(*out, circlePolygon(xy.X, xy.Y, r, segs, true))
		}
	case g.IsLineString():
		ls, _ := g.AsLineString()
		*out = append(*out, stadiums(ls.Coordinates(), r, step, segs)...)
	case g.IsMultiLineString():
		ml, _ := g.AsMultiLineString()
		for i := 0; i < ml.NumLineStrings(); i++ {
			*out = append(*out, stadiums(ml.LineStringN(i).Coordinates(), r, step, segs)...)
		}
	case g.IsPolygon():
		poly, _ := g.AsPolygon()
		// Everything inside is within the distance of its own boundary, so the
		// polygon itself is part of its buffer; the boundary adds the rest, holes
		// included.
		*out = append(*out, g)
		for _, ring := range poly.DumpRings() {
			*out = append(*out, stadiums(ring.Coordinates(), r, step, segs)...)
		}
	case g.IsMultiPolygon():
		mp, _ := g.AsMultiPolygon()
		for i := 0; i < mp.NumPolygons(); i++ {
			bufferedParts(mp.PolygonN(i).AsGeometry(), r, step, segs, out)
		}
	case g.IsGeometryCollection():
		gc, _ := g.AsGeometryCollection()
		for i := 0; i < gc.NumGeometries(); i++ {
			bufferedParts(gc.GeometryN(i), r, step, segs, out)
		}
	}
}

// circlePolygon is the geodesic circle as a polygon; closed says whether to
// repeat the first vertex at the end (the polygon constructor needs it).
func circlePolygon(lon, lat, r float64, segs int, closed bool) Geometry {
	ring := geo.GeodesicCircle(lon, lat, r, segs)
	return ringGeometry(ring, closed)
}

// ringGeometry turns a [(lon,lat)] ring into a polygon.
func ringGeometry(ring [][2]float64, closed bool) Geometry {
	flat := make([]float64, 0, 2*(len(ring)+1))
	for _, p := range ring {
		flat = append(flat, p[0], p[1])
	}
	if closed && len(ring) > 0 {
		for flat[len(flat)-2] != ring[0][0] || flat[len(flat)-1] != ring[0][1] {
			flat = append(flat, ring[0][0], ring[0][1])
		}
	}
	return geom.NewPolygon([]geom.LineString{geom.NewLineStringXY(flat...)}).AsGeometry()
}

// stadiums builds one stadium per piece of a lon/lat polyline, each piece no
// longer than step.
func stadiums(seq geom.Sequence, r, step float64, segs int) []Geometry {
	n := seq.Length()
	if n < 2 {
		return nil
	}
	out := make([]Geometry, 0, n)
	for i := 1; i < n; i++ {
		a, b := seq.GetXY(i-1), seq.GetXY(i)
		if a == b {
			continue
		}
		// Split the piece so that no stadium is longer than the offset sampling
		// step; a lon/lat-straight edge stays straight when split.
		length := geo.DistanceM(a.X, a.Y, b.X, b.Y)
		pieces := int(math.Ceil(length / step))
		if pieces < 1 {
			pieces = 1
		}
		for k := 0; k < pieces; k++ {
			t0, t1 := float64(k)/float64(pieces), float64(k+1)/float64(pieces)
			p := geom.XY{X: a.X + (b.X-a.X)*t0, Y: a.Y + (b.Y-a.Y)*t0}
			q := geom.XY{X: a.X + (b.X-a.X)*t1, Y: a.Y + (b.Y-a.Y)*t1}
			out = append(out, stadium(p, q, r, segs))
		}
	}
	return out
}

// stadium is the set of points within r of the short segment p→q: the curves at
// distance r to its left and right, closed by half-circles around its ends.
func stadium(p, q geom.XY, r float64, segs int) Geometry {
	bearing := geo.InitialAzimuth(p.X, p.Y, q.X, q.Y)
	// The piece is straight in lon/lat, to well within the tolerance over the
	// step it is short enough for, so one bearing serves the whole of it.
	half := segs * 2 // segments around a half circle
	coords := make([]float64, 0, 2*(2*(half+1)+2))

	left := func(x, y float64) (float64, float64) { return geo.GeodesicDestination(x, y, bearing+90, r) }
	right := func(x, y float64) (float64, float64) { return geo.GeodesicDestination(x, y, bearing-90, r) }

	x, y := left(p.X, p.Y)
	coords = append(coords, x, y)
	x, y = left(q.X, q.Y)
	coords = append(coords, x, y)
	// Round the far end, from the left side through the direction of travel to
	// the right side.
	for j := 1; j < half; j++ {
		x, y := geo.GeodesicDestination(q.X, q.Y, bearing+90-180*float64(j)/float64(half), r)
		coords = append(coords, x, y)
	}
	x, y = right(q.X, q.Y)
	coords = append(coords, x, y)
	x, y = right(p.X, p.Y)
	coords = append(coords, x, y)
	// And round the near end, back to where the ring started.
	for j := 1; j < half; j++ {
		x, y := geo.GeodesicDestination(p.X, p.Y, bearing-90-180*float64(j)/float64(half), r)
		coords = append(coords, x, y)
	}
	coords = append(coords, coords[0], coords[1]) // close
	return geom.NewPolygon([]geom.LineString{geom.NewLineStringXY(coords...)}).AsGeometry()
}
