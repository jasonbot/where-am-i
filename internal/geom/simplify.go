package geom

// Simplification measures how far a vertex sits from the chord it would be
// dropped onto, and that distance is a geodesic one: the perpendicular to the
// great circle through the chord's ends, or to the nearer end when the foot of
// the perpendicular falls outside. A plane would need a scale factor to turn the
// tolerance in metres into degrees, and there is no scale factor that is right
// across a shape that spans latitudes.

import (
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/peterstace/simplefeatures/geom"
)

// simplifyGeodesic is Douglas–Peucker against a geodesic tolerance.
func simplifyGeodesic(g Geometry, metres float64) (Geometry, error) {
	switch {
	case g.IsEmpty(), g.IsPoint(), g.IsMultiPoint():
		return g, nil
	case g.IsLineString():
		ls, _ := g.AsLineString()
		pts := simplifySequence(ls.Coordinates(), metres, false)
		if len(pts) < 2 {
			return emptyGeometry(), nil
		}
		return geom.NewLineStringXY(flattenXY(pts)...).AsGeometry(), nil
	case g.IsMultiLineString():
		ml, _ := g.AsMultiLineString()
		kept := make([]geom.LineString, 0, ml.NumLineStrings())
		for i := 0; i < ml.NumLineStrings(); i++ {
			pts := simplifySequence(ml.LineStringN(i).Coordinates(), metres, false)
			if len(pts) >= 2 {
				kept = append(kept, geom.NewLineStringXY(flattenXY(pts)...))
			}
		}
		if len(kept) == 0 {
			return emptyGeometry(), nil
		}
		return geom.NewMultiLineString(kept).AsGeometry(), nil
	case g.IsPolygon():
		poly, _ := g.AsPolygon()
		p, ok := simplifyPolygon(poly, metres)
		if !ok {
			return emptyGeometry(), nil
		}
		return p.AsGeometry(), nil
	case g.IsMultiPolygon():
		mp, _ := g.AsMultiPolygon()
		kept := make([]geom.Polygon, 0, mp.NumPolygons())
		for i := 0; i < mp.NumPolygons(); i++ {
			if p, ok := simplifyPolygon(mp.PolygonN(i), metres); ok {
				kept = append(kept, p)
			}
		}
		if len(kept) == 0 {
			return emptyGeometry(), nil
		}
		return geom.NewMultiPolygon(kept).AsGeometry(), nil
	case g.IsGeometryCollection():
		gc, _ := g.AsGeometryCollection()
		kept := make([]Geometry, 0, gc.NumGeometries())
		for i := 0; i < gc.NumGeometries(); i++ {
			part, err := simplifyGeodesic(gc.GeometryN(i), metres)
			if err != nil {
				return Geometry{}, err
			}
			if !part.IsEmpty() {
				kept = append(kept, part)
			}
		}
		if len(kept) == 0 {
			return emptyGeometry(), nil
		}
		return geom.NewGeometryCollection(kept).AsGeometry(), nil
	}
	return g, nil
}

// simplifyPolygon keeps the exterior ring if it survives with three distinct
// vertices, and drops a hole that collapses.
func simplifyPolygon(poly geom.Polygon, metres float64) (geom.Polygon, bool) {
	rings := make([]geom.LineString, 0, 1+poly.NumInteriorRings())
	ext := simplifySequence(poly.ExteriorRing().Coordinates(), metres, true)
	if len(ext) < 4 {
		return geom.Polygon{}, false
	}
	rings = append(rings, geom.NewLineStringXY(flattenXY(ext)...))
	for i := 0; i < poly.NumInteriorRings(); i++ {
		hole := simplifySequence(poly.InteriorRingN(i).Coordinates(), metres, true)
		if len(hole) >= 4 {
			rings = append(rings, geom.NewLineStringXY(flattenXY(hole)...))
		}
	}
	return geom.NewPolygon(rings), true
}

// simplifySequence runs Douglas–Peucker over a coordinate sequence, returning the
// vertices it keeps. A ring is closed again afterwards.
func simplifySequence(seq geom.Sequence, metres float64, ring bool) []geom.XY {
	n := seq.Length()
	if n == 0 {
		return nil
	}
	pts := make([]geom.XY, 0, n)
	for i := 0; i < n; i++ {
		p := seq.GetXY(i)
		if len(pts) > 0 && pts[len(pts)-1] == p {
			continue // repeated vertex
		}
		pts = append(pts, p)
	}
	if len(pts) < 3 {
		return pts
	}
	keep := make([]bool, len(pts))
	keep[0], keep[len(pts)-1] = true, true
	douglasPeucker(pts, 0, len(pts)-1, metres, keep)
	out := make([]geom.XY, 0, len(pts))
	for i, p := range pts {
		if keep[i] {
			out = append(out, p)
		}
	}
	if ring && out[0] != out[len(out)-1] {
		out = append(out, out[0])
	}
	return out
}

// douglasPeucker marks the vertices to keep between lo and hi, splitting at the
// one that sits furthest from the chord.
func douglasPeucker(pts []geom.XY, lo, hi int, metres float64, keep []bool) {
	if hi <= lo+1 {
		return
	}
	a, b := pts[lo], pts[hi]
	worst, worstAt := -1.0, -1
	for i := lo + 1; i < hi; i++ {
		p := pts[i]
		d := geo.PointToSegmentM(p.X, p.Y, a.X, a.Y, b.X, b.Y)
		if d > worst {
			worst, worstAt = d, i
		}
	}
	if worstAt < 0 || worst <= metres {
		return
	}
	keep[worstAt] = true
	douglasPeucker(pts, lo, worstAt, metres, keep)
	douglasPeucker(pts, worstAt, hi, metres, keep)
}

func flattenXY(pts []geom.XY) []float64 {
	out := make([]float64, 0, 2*len(pts))
	for _, p := range pts {
		out = append(out, p.X, p.Y)
	}
	return out
}

// emptyGeometry is the answer when simplification leaves nothing: an empty
// collection, which every consumer already handles.
func emptyGeometry() Geometry {
	return geom.NewGeometryCollection(nil).AsGeometry()
}
