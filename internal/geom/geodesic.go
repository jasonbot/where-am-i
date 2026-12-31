package geom

import "math"

// A geodesic buffer for a point: the polygon's vertices are true geodesic
// destinations at the given range, computed with Vincenty's direct formula, so
// the error is only the chord-versus-arc term and not the projection's. A planar
// buffer is wrong by the cosine-of-latitude factor in longitude, which at 60°
// north stretches a 10 km circle by half; this does not care where it is.

// constsWGS84 are the WGS84 ellipsoid parameters Vincenty's formulae use.
const (
	wgs84A = 6378137.0
	wgs84F = 1 / 298.257223563
	wgs84B = wgs84A * (1 - wgs84F)
)

// GeodesicDestination returns the point reached by travelling distance metres
// along the given initial bearing (degrees clockwise from north).
func GeodesicDestination(lon, lat, bearingDeg, distanceM float64) (float64, float64) {
	if distanceM == 0 {
		return lon, lat
	}
	alpha1 := bearingDeg * math.Pi / 180
	phi1 := lat * math.Pi / 180
	lambda1 := lon * math.Pi / 180

	sinAlpha1, cosAlpha1 := math.Sincos(alpha1)
	tanU1 := (1 - wgs84F) * math.Tan(phi1)
	cosU1 := 1 / math.Sqrt(1+tanU1*tanU1)
	sinU1 := tanU1 * cosU1
	sigma1 := math.Atan2(tanU1, cosAlpha1)
	sinAlpha := cosU1 * sinAlpha1
	cosSqAlpha := 1 - sinAlpha*sinAlpha
	uSq := cosSqAlpha * (wgs84A*wgs84A - wgs84B*wgs84B) / (wgs84B * wgs84B)
	A := 1 + uSq/16384*(4096+uSq*(-768+uSq*(320-175*uSq)))
	B := uSq / 1024 * (256 + uSq*(-128+uSq*(74-47*uSq)))

	sigma := distanceM / (wgs84B * A)
	var sinSigma, cosSigma, cos2SigmaM float64
	for i := 0; i < 100; i++ {
		cos2SigmaM = math.Cos(2*sigma1 + sigma)
		sinSigma, cosSigma = math.Sincos(sigma)
		deltaSigma := B * sinSigma * (cos2SigmaM + B/4*(cosSigma*(-1+2*cos2SigmaM*cos2SigmaM)-
			B/6*cos2SigmaM*(-3+4*sinSigma*sinSigma)*(-3+4*cos2SigmaM*cos2SigmaM)))
		prev := sigma
		sigma = distanceM/(wgs84B*A) + deltaSigma
		if math.Abs(sigma-prev) < 1e-12 {
			break
		}
	}
	cos2SigmaM = math.Cos(2*sigma1 + sigma)
	sinSigma, cosSigma = math.Sincos(sigma)

	tmp := sinU1*sinSigma - cosU1*cosSigma*cosAlpha1
	phi2 := math.Atan2(sinU1*cosSigma+cosU1*sinSigma*cosAlpha1,
		(1-wgs84F)*math.Sqrt(sinAlpha*sinAlpha+tmp*tmp))
	lambda := math.Atan2(sinSigma*sinAlpha1, cosU1*cosSigma-sinU1*sinSigma*cosAlpha1)
	C := wgs84F / 16 * cosSqAlpha * (4 + wgs84F*(4-3*cosSqAlpha))
	L := lambda - (1-C)*wgs84F*sinAlpha*(sigma+C*sinSigma*(cos2SigmaM+C*cosSigma*(-1+2*cos2SigmaM*cos2SigmaM)))
	return (lambda1 + L) * 180 / math.Pi, phi2 * 180 / math.Pi
}

// GeodesicCircle samples a circle of radius metres around a point, returning the
// ring in degrees. segs is the number of vertices; each is an exact geodesic
// destination, so the only error is that a straight line between two of them cuts
// the arc by r·(1−cos(π/segs)).
func GeodesicCircle(lon, lat, metres float64, segs int) [][2]float64 {
	if segs < 4 {
		segs = 4
	}
	ring := make([][2]float64, 0, segs+1)
	for i := 0; i < segs; i++ {
		b := 360 * float64(i) / float64(segs)
		x, y := GeodesicDestination(lon, lat, b, metres)
		ring = append(ring, [2]float64{x, y})
	}
	ring = append(ring, ring[0]) // closed
	return ring
}

// SphericalPolygonArea is the area of a lon/lat ring on the sphere, in square
// metres, by the standard spherical-excess formula. It is what a geodesic buffer
// should be measured with: the planar AreaM2 applies a local projection, which is
// the wrong measure for a shape drawn on the ellipsoid.
func SphericalPolygonArea(ring [][2]float64) float64 {
	if len(ring) < 3 {
		return 0
	}
	const R = 6371008.8
	var total float64
	for i := 0; i < len(ring); i++ {
		a := ring[i]
		b := ring[(i+1)%len(ring)]
		phi1 := a[1] * math.Pi / 180
		phi2 := b[1] * math.Pi / 180
		dLon := (b[0] - a[0]) * math.Pi / 180
		total += dLon * (2 + math.Sin(phi1) + math.Sin(phi2))
	}
	return math.Abs(total) * R * R / 2
}

// SphericalCapArea is the true area of a circle of radius metres on a sphere of
// the mean radius: 2πR²(1 − cos(r/R)). It is the number a geodesic buffer is
// approximating, so callers can report the error honestly.
func SphericalCapArea(metres float64) float64 {
	const R = 6371008.8
	return 2 * math.Pi * R * R * (1 - math.Cos(metres/R))
}

// GeodesicPointBuffer builds the ring for a geodesic buffer, choosing the segment
// count from a tolerance the same way the planar buffer does.
func GeodesicPointBuffer(lon, lat, metres, tolerance float64) [][2]float64 {
	radius := math.Abs(metres)
	if tolerance <= 0 {
		tolerance = radius * DefaultTolerance
	}
	return GeodesicCircle(lon, lat, metres, 4*QuadSegments(radius, tolerance))
}
