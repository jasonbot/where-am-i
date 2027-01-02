// Package geom wraps the geometry engine. Overture data is lon/lat (EPSG:4326)
// and every distance the service promises is in metres on the WGS84 ellipsoid,
// so there is no metre plane in here at all: buffers are built out of geodesic
// arcs (see buffer.go), simplification measures geodesic cross-track distance,
// length is summed along geodesics, and area is the surface integral of the
// ellipsoid's area element over the polygon as drawn.
//
// Overlay — intersection, union, difference — is done on the lon/lat coordinates
// directly, and that is exact rather than planar: (lon,lat) → surface is a
// one-to-one map, so the set of points where two polygonal curves cross is the
// same set whether you find it in degrees or on the ellipsoid. Those curves are
// straight in lon/lat, not geodesics, which is what GeoJSON says they are.
package geom

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/peterstace/simplefeatures/geom"
)

// Geometry re-exports the engine's geometry so callers do not import it
// directly.
type Geometry = geom.Geometry

// ParseGeoJSON accepts a GeoJSON geometry, Feature, FeatureCollection or bare
// geometry text and returns a single geometry (features are unioned).
func ParseGeoJSON(raw []byte) (Geometry, error) {
	type probe struct {
		Type     string          `json:"type"`
		Geometry json.RawMessage `json:"geometry"`
		Features []struct {
			Geometry json.RawMessage `json:"geometry"`
		} `json:"features"`
	}
	var p probe
	if err := json.Unmarshal(raw, &p); err != nil {
		return Geometry{}, fmt.Errorf("geom: %w", err)
	}
	switch p.Type {
	case "Feature":
		if len(p.Geometry) == 0 {
			return Geometry{}, fmt.Errorf("geom: feature has no geometry")
		}
		return ParseGeoJSON(p.Geometry)
	case "FeatureCollection":
		var acc Geometry
		have := false
		for _, f := range p.Features {
			g, err := ParseGeoJSON(f.Geometry)
			if err != nil {
				return Geometry{}, err
			}
			if !have {
				acc, have = g, true
				continue
			}
			acc, err = geom.Union(acc, g)
			if err != nil {
				return Geometry{}, err
			}
		}
		if !have {
			return Geometry{}, fmt.Errorf("geom: empty FeatureCollection")
		}
		return acc, nil
	}
	g, err := geom.UnmarshalGeoJSON(raw)
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: %w", err)
	}
	return g, nil
}

// DefaultTolerance is the fraction of the buffer radius the polygon may cut
// inside the true circle when the caller does not say. 0.5% works out to eight
// segments per quadrant (a 32-gon, 33 points) and an area within 0.7% of the
// circle, at any scale.
const DefaultTolerance = 0.005

// QuadSegments returns how many segments per quadrant are needed so that the
// chord error r(1-cos(π/(4q))) stays within tolerance. One quadrant segment is a
// square (four points); the result is capped at 64 (256 points), past which the
// polygon is finer than the metre or so of extra detail anyone asks for.
func QuadSegments(radius, tolerance float64) int {
	if radius <= 0 || tolerance <= 0 {
		return 1
	}
	if tolerance >= radius {
		return 1 // even a square cuts the corner by less than the tolerance
	}
	// r(1-cos(pi/(4q))) <= tol  =>  q >= pi / (4*acos(1 - tol/r))
	ratio := 1 - tolerance/radius
	if ratio <= -1 {
		return 1
	}
	q := math.Pi / (4 * math.Acos(ratio))
	if q < 1 {
		q = 1
	}
	if q > 64 {
		q = 64
	}
	return int(math.Ceil(q))
}

// Sagitta is the worst-case distance between the buffered polygon and the true
// circle, in metres, for a given radius and segment count.
func Sagitta(radius float64, quadSegments int) float64 {
	if quadSegments < 1 {
		quadSegments = 1
	}
	return radius * (1 - math.Cos(math.Pi/(4*float64(quadSegments))))
}

// Intersection, Union and Difference are the planar boolean operations.
func Intersection(a, b Geometry) (Geometry, error) {
	out, err := geom.Intersection(a, b)
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: intersection: %w", err)
	}
	return out, nil
}

func Union(a, b Geometry) (Geometry, error) {
	out, err := geom.Union(a, b)
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: union: %w", err)
	}
	return out, nil
}

func Difference(a, b Geometry) (Geometry, error) {
	out, err := geom.Difference(a, b)
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: difference: %w", err)
	}
	return out, nil
}

// AreaM2 is the geometry's area in square metres on the WGS84 ellipsoid: exact
// for a polygon whose edges are straight in longitude and latitude, which is
// what a GeoJSON polygon is. See ringAreaM2 for the method. Holes are taken off
// their polygon, whatever direction their rings are wound in.
func AreaM2(g Geometry) float64 {
	var total float64
	for _, poly := range dumpPolygons(g) {
		a := math.Abs(ringAreaM2(poly.ExteriorRing().Coordinates()))
		for i := 0; i < poly.NumInteriorRings(); i++ {
			a -= math.Abs(ringAreaM2(poly.InteriorRingN(i).Coordinates()))
		}
		total += a
	}
	return total
}

// ringAreaM2 is the ellipsoidal area enclosed by one lon/lat ring: a² ∮ q(φ) dλ,
// taken counter-clockwise, where q(φ) is the authalic ordinate, the area of the
// ellipsoid's zone from the equator to φ divided by a². That is the surface
// integral of the ellipsoid's area element, so it is the exact area and not a
// projection: Karney (2011, §6) builds his geodesic-polygon area on the same
// decomposition, a spherical term plus an ellipsoidal correction, with c² (the
// authalic radius) in place of a². His answer is the area of a polygon whose
// edges are geodesics; ours is the area of the polygon as drawn, which is what
// the caller gets back as GeoJSON.
func ringAreaM2(ring geom.Sequence) float64 {
	n := ring.Length()
	if n < 3 {
		return 0
	}
	var total float64
	for i := 0; i < n; i++ { // GeoJSON rings are closed; wrap anyway
		a := ring.GetXY(i)
		b := ring.GetXY((i + 1) % n)
		dLon := wrapRadians((b.X - a.X) * math.Pi / 180)
		if dLon == 0 {
			continue
		}
		phi1 := a.Y * math.Pi / 180
		phi2 := b.Y * math.Pi / 180
		dPhi := phi2 - phi1
		if dPhi == 0 {
			// A parallel edge: q is constant and the integral is q·Δλ.
			total += dLon * authalicQ(math.Sin(phi1))
			continue
		}
		// φ is linear in λ along the edge, and q is analytic, so a fixed
		// Gauss–Legendre rule on the edge's parameter is exact to round-off.
		var integral float64
		for _, nd := range gaussLegendre {
			integral += nd.w * authalicQ(math.Sin(phi1+nd.x*dPhi))
		}
		total += dLon * integral
	}
	return total * geo.SemiMajorAxisM * geo.SemiMajorAxisM
}

// authalicQ is q(sin φ), the zone area from the equator to φ in units of a²:
//
//	q = (1−e²) [ s/(2(1−e²s²)) + atanh(e·s)/(2e) ],  s = sin φ.
//
// It integrates the ellipsoid's area element sin-independent part: dA =
// a²(1−e²)cos φ/(1−e²sin²φ)² dφ dλ. q(1)·4π is the ellipsoid's whole area in
// units of a², i.e. 4πc² for the authalic radius c of Karney (2011, eq. 60).
func authalicQ(sinPhi float64) float64 {
	e := math.Sqrt(geo.EccentricitySq())
	e2 := geo.EccentricitySq()
	s2 := sinPhi * sinPhi
	den := 1 - e2*s2
	return (1 - e2) * (sinPhi/(2*den) + math.Atanh(e*sinPhi)/(2*e))
}

// wrapRadians brings an angle into (−π, π], so an edge across the antimeridian
// takes the short way round.
func wrapRadians(a float64) float64 {
	const twoPi = 2 * math.Pi
	a = math.Mod(a+math.Pi, twoPi)
	if a < 0 {
		a += twoPi
	}
	return a - math.Pi
}

// gaussLegendre holds a 12-point Gauss–Legendre rule on [0, 1], which integrates
// an analytic function to round-off.
var gaussLegendre = func() [12]struct{ x, w float64 } {
	const n = 12
	var out [n]struct{ x, w float64 }
	// Nodes are the roots of P_n, found by Newton's method from the usual
	// cosine starting guess; the weights follow from P_n′.
	for i := 0; i < (n+1)/2; i++ {
		x := math.Cos(math.Pi * (float64(i) + 0.75) / (float64(n) + 0.5))
		var dp float64
		for k := 0; k < 100; k++ {
			p0, p1 := 1.0, x
			for j := 2; j <= n; j++ {
				p0, p1 = p1, ((2*float64(j)-1)*x*p1-float64(j-1)*p0)/float64(j)
			}
			dp = float64(n) * (x*p1 - p0) / (x*x - 1)
			dx := p1 / dp
			x -= dx
			if math.Abs(dx) < 1e-16 {
				break
			}
		}
		w := 2 / ((1 - x*x) * dp * dp)
		// Map from [−1, 1] to [0, 1].
		out[i] = struct{ x, w float64 }{(1 - x) / 2, w / 2}
		out[n-1-i] = struct{ x, w float64 }{(1 + x) / 2, w / 2}
	}
	return out
}()

// dumpPolygons lists every polygon in the geometry, collections unwrapped.
func dumpPolygons(g Geometry) []geom.Polygon {
	var out []geom.Polygon
	var walk func(geom.Geometry)
	walk = func(cur geom.Geometry) {
		switch {
		case cur.IsPolygon():
			poly, _ := cur.AsPolygon()
			out = append(out, poly)
		case cur.IsMultiPolygon():
			mp, _ := cur.AsMultiPolygon()
			for i := 0; i < mp.NumPolygons(); i++ {
				out = append(out, mp.PolygonN(i))
			}
		case cur.IsGeometryCollection():
			gc, _ := cur.AsGeometryCollection()
			for i := 0; i < gc.NumGeometries(); i++ {
				walk(gc.GeometryN(i))
			}
		}
	}
	walk(g)
	return out
}

// LengthM is the length in metres: line length for linear geometry, the sum of
// the rings for areal geometry (a polygon's own Length is zero). Each segment is
// measured over the WGS84 ellipsoid, so a long line is not stretched by one flat
// plane around the shape's centre; at city scale the two agree to well under a
// metre, and across a country the geodesic figure is the right one.
func LengthM(g Geometry) float64 {
	var total float64
	var seq func(geom.Sequence)
	seq = func(s geom.Sequence) {
		n := s.Length()
		for i := 1; i < n; i++ {
			a, b := s.GetXY(i-1), s.GetXY(i)
			total += geo.GeodesicDistance(a.X, a.Y, b.X, b.Y)
		}
	}
	var walk func(geom.Geometry)
	walk = func(cur geom.Geometry) {
		switch {
		case cur.IsPoint():
			// a point has no length
		case cur.IsLineString():
			ls, _ := cur.AsLineString()
			seq(ls.Coordinates())
		case cur.IsPolygon():
			poly, _ := cur.AsPolygon()
			for _, ring := range poly.DumpRings() {
				seq(ring.Coordinates())
			}
		case cur.IsMultiPoint():
			// no length
		case cur.IsMultiLineString():
			ml, _ := cur.AsMultiLineString()
			for i := 0; i < ml.NumLineStrings(); i++ {
				seq(ml.LineStringN(i).Coordinates())
			}
		case cur.IsMultiPolygon():
			mp, _ := cur.AsMultiPolygon()
			for i := 0; i < mp.NumPolygons(); i++ {
				for _, ring := range mp.PolygonN(i).DumpRings() {
					seq(ring.Coordinates())
				}
			}
		case cur.IsGeometryCollection():
			gc, _ := cur.AsGeometryCollection()
			for i := 0; i < gc.NumGeometries(); i++ {
				walk(gc.GeometryN(i))
			}
		}
	}
	walk(g)
	return total
}

// Envelope returns the lon/lat bounding box.
func Envelope(g Geometry) (minLon, minLat, maxLon, maxLat float64) {
	min, max, _ := g.Envelope().MinMaxXYs()
	return min.X, min.Y, max.X, max.Y
}

// Intersects reports whether two lon/lat geometries share any point.
func Intersects(a, b Geometry) bool { return geom.Intersects(a, b) }

// ContainsPoint tests a lon/lat point against a geometry.
func ContainsPoint(g Geometry, lon, lat float64) bool {
	return geom.Intersects(g, geom.NewPointXY(lon, lat).AsGeometry())
}

// MarshalGeoJSON encodes a geometry as GeoJSON.
func MarshalGeoJSON(g Geometry) (json.RawMessage, error) {
	b, err := json.Marshal(g)
	if err != nil {
		return nil, fmt.Errorf("geom: encode: %w", err)
	}
	return b, nil
}

// Simplify drops vertices within a tolerance in metres, to keep responses small.
func Simplify(g Geometry, metres float64) (Geometry, error) {
	if metres <= 0 {
		return g, nil
	}
	out, err := simplifyGeodesic(g, metres)
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: simplify: %w", err)
	}
	return out, nil
}

// IsEmpty reports whether the geometry holds nothing (an intersection that
// missed, for example).
func IsEmpty(g Geometry) bool { return g.IsEmpty() }

// GeodesicAreaM2 is the area of a geometry whose edges are meant as geodesics
// rather than as the straight lines drawn between vertices: the measure a buffer
// wants, since a buffer's vertices are points on a geodesic offset curve and the
// straight lines between them only stand in for the arcs. It is the sum of
// Karney's segment areas round each ring, holes taken off.
func GeodesicAreaM2(g Geometry) float64 {
	var total float64
	ringOf := func(seq geom.Sequence) [][2]float64 {
		pts := make([][2]float64, 0, seq.Length())
		for i := 0; i < seq.Length(); i++ {
			xy := seq.GetXY(i)
			pts = append(pts, [2]float64{xy.X, xy.Y})
		}
		return pts
	}
	for _, poly := range dumpPolygons(g) {
		a := math.Abs(geo.GeodesicPolygonAreaM2(ringOf(poly.ExteriorRing().Coordinates())))
		for i := 0; i < poly.NumInteriorRings(); i++ {
			a -= math.Abs(geo.GeodesicPolygonAreaM2(ringOf(poly.InteriorRingN(i).Coordinates())))
		}
		total += a
	}
	return total
}
