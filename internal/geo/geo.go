// Package geo holds the geometry of the ellipsoid this service measures on —
// WGS84 distances, destinations, areas and bounding boxes — with no dependencies
// beyond the standard library. There is no flat earth anywhere in it: see
// geodesic.go.
package geo

import "math"

// Rect is a lon/lat bounding box. Antimeridian-crossing boxes have XMin > XMax.
type Rect struct {
	XMin, YMin, XMax, YMax float64
}

func (r Rect) Empty() bool { return r.XMin == 0 && r.XMax == 0 && r.YMin == 0 && r.YMax == 0 }

// Contains reports whether r covers the point.
func (r Rect) Contains(lon, lat float64) bool {
	if lat < r.YMin || lat > r.YMax {
		return false
	}
	if r.XMin <= r.XMax {
		return lon >= r.XMin && lon <= r.XMax
	}
	return lon >= r.XMin || lon <= r.XMax // wraps
}

// Intersects reports whether two boxes overlap.
func (r Rect) Intersects(o Rect) bool {
	if r.YMax < o.YMin || o.YMax < r.YMin {
		return false
	}
	if r.XMin <= r.XMax && o.XMin <= o.XMax {
		return r.XMin <= o.XMax && o.XMin <= r.XMax
	}
	return true // one side wraps: be conservative, prune later
}

// Around returns the lon/lat box containing every point within radius meters of
// the given point. The latitude extent is the meridian arc, exact from the direct
// geodesic problem; the longitude extent is the easternmost (and, mirrored, the
// westernmost) point of the geodesic circle, found by walking it — the widest
// longitude is where the circle's tangent runs north, not where it runs east. A
// flat-earth box would put those limits at Δlat/cos(lat), which is right in the
// middle latitudes and wrong by a quarter near the poles.
func Around(lon, lat, radiusM float64) Rect {
	if radiusM <= 0 {
		return Rect{XMin: lon, YMin: lat, XMax: lon, YMax: lat}
	}
	_, north := GeodesicDestination(lon, lat, 0, radiusM)
	_, south := GeodesicDestination(lon, lat, 180, radiusM)
	dLon := circleLonExtent(lon, lat, radiusM)

	r := Rect{
		XMin: wrapLon(lon - dLon),
		YMin: math.Max(-90, south),
		XMax: wrapLon(lon + dLon),
		YMax: math.Min(90, north),
	}
	if r.YMin < -89.999999 && r.YMax > 89.999999 {
		// A circle that takes in a pole has no longitude limit: every meridian is
		// inside it.
		return Rect{XMin: -180, YMin: r.YMin, XMax: 180, YMax: r.YMax}
	}
	return r
}

// circleLonExtent is half the longitude span of the circle of radius metres about
// a point: the largest λ − λ₀ over the ring, found by golden-section search on the
// azimuth, whose maximum is a smooth interior one. It is good to a centimetre.
func circleLonExtent(lon, lat, radiusM float64) float64 {
	// The ring's longitude runs from lon−e to lon+e; the eastern extreme sits at an
	// azimuth somewhere between due east and due north (south in the far south),
	// so search the half circle that holds it.
	lo, hi := 0.0, 180.0
	gr := (math.Sqrt(5) - 1) / 2
	x1, x2 := hi-gr*(hi-lo), lo+gr*(hi-lo)
	f := func(b float64) float64 {
		x, _ := GeodesicDestination(lon, lat, b, radiusM)
		return wrapRadians((x-lon)*deg) * rad
	}
	f1, f2 := f(x1), f(x2)
	for i := 0; i < 60 && hi-lo > 1e-9; i++ {
		if f1 < f2 {
			lo, x1, f1 = x1, x2, f2
			x2 = lo + gr*(hi-lo)
			f2 = f(x2)
		} else {
			hi, x2, f2 = x2, x1, f1
			x1 = hi - gr*(hi-lo)
			f1 = f(x1)
		}
	}
	return math.Max(f1, f2)
}

// wrapLon folds a longitude into [−180, 180].
func wrapLon(lon float64) float64 {
	for lon < -180 || lon > 180 {
		if lon < -180 {
			lon += 360
		} else {
			lon -= 360
		}
	}
	return lon
}

// DistanceM is the geodesic distance between two lon/lat points on WGS84.
func DistanceM(lon1, lat1, lon2, lat2 float64) float64 {
	return GeodesicDistance(lon1, lat1, lon2, lat2)
}
