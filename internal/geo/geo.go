// Package geo holds the planar and spherical geometry this service needs,
// with no dependencies beyond the standard library.
package geo

import "math"

const earthRadiusM = 6371008.8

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
// the given point, clipped to valid coordinates.
func Around(lon, lat, radiusM float64) Rect {
	dLat := radiusM / earthRadiusM * 180 / math.Pi
	cos := math.Cos(lat * math.Pi / 180)
	if cos < 1e-6 {
		cos = 1e-6
	}
	dLon := dLat / cos
	r := Rect{XMin: lon - dLon, YMin: lat - dLat, XMax: lon + dLon, YMax: lat + dLat}
	if r.YMin < -90 {
		r.YMin = -90
	}
	if r.YMax > 90 {
		r.YMax = 90
	}
	if r.XMin < -180 || r.XMax > 180 {
		// wrap the box rather than clip it
		if r.XMin < -180 {
			r.XMin += 360
		}
		if r.XMax > 180 {
			r.XMax -= 360
		}
	}
	return r
}

// DistanceM is the great-circle distance between two lon/lat points.
func DistanceM(lon1, lat1, lon2, lat2 float64) float64 {
	const rad = math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	la1, la2 := lat1*rad, lat2*rad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(la1)*math.Cos(la2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusM * math.Asin(math.Sqrt(math.Min(1, h)))
}
