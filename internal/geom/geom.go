// Package geom wraps the geometry engine: Overture data is lon/lat (EPSG:4326),
// while "buffer 500 m" and "how many square kilometres" only mean something in
// metres, so the wrapper projects to a local metre plane, does the work there,
// and comes back.
package geom

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/peterstace/simplefeatures/geom"
)

// Geometry re-exports the engine's geometry so callers do not import it
// directly.
type Geometry = geom.Geometry

const earthRadiusM = 6371008.8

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

// projection is the local metre plane: equirectangular about a centre. Accurate
// to well under a metre per kilometre at the scales a buffer or an area query
// cares about.
type projection struct {
	lon0, lat0 float64
	perLat     float64
	perLon     float64
}

func newProjection(c geom.Point) projection {
	xy, _ := c.XY()
	perLat := earthRadiusM * math.Pi / 180
	return projection{
		lon0: xy.X, lat0: xy.Y,
		perLat: perLat,
		perLon: perLat * math.Cos(xy.Y*math.Pi/180),
	}
}

func (p projection) forward(g Geometry) Geometry {
	return g.TransformXY(func(c geom.XY) geom.XY {
		return geom.XY{X: (c.X - p.lon0) * p.perLon, Y: (c.Y - p.lat0) * p.perLat}
	})
}

func (p projection) inverse(g Geometry) Geometry {
	return g.TransformXY(func(c geom.XY) geom.XY {
		return geom.XY{X: p.lon0 + c.X/p.perLon, Y: p.lat0 + c.Y/p.perLat}
	})
}

// centre picks the projection centre: the centroid when it exists, otherwise
// the envelope's middle.
func centre(g Geometry) geom.Point {
	if c := g.Centroid(); !c.IsEmpty() {
		return c
	}
	return g.Envelope().Center()
}

// Buffer grows a geometry by a distance in metres.
func Buffer(g Geometry, metres float64) (Geometry, error) {
	if metres == 0 {
		return g, nil
	}
	p := newProjection(centre(g))
	out, err := geom.Buffer(p.forward(g), metres, geom.BufferQuadSegments(16))
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: buffer: %w", err)
	}
	return p.inverse(out), nil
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

// AreaM2 is the geometry's area in square metres, measured on the local plane
// so the answer is not in square degrees.
func AreaM2(g Geometry) float64 {
	p := newProjection(centre(g))
	return p.forward(g).Area()
}

// LengthM is the length in metres: line length for linear geometry, perimeter
// for areal geometry (a polygon's own Length is zero).
func LengthM(g Geometry) float64 {
	p := newProjection(centre(g))
	gg := p.forward(g)
	if gg.Area() > 0 {
		gg = gg.Boundary()
	}
	return gg.Length()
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
	p := newProjection(centre(g))
	out, err := p.forward(g).Simplify(metres)
	if err != nil {
		return Geometry{}, fmt.Errorf("geom: simplify: %w", err)
	}
	return p.inverse(out), nil
}

// IsEmpty reports whether the geometry holds nothing (an intersection that
// missed, for example).
func IsEmpty(g Geometry) bool { return g.IsEmpty() }
