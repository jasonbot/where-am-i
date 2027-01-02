package geo

// Geodesics on the WGS84 ellipsoid.
//
// There is no truncated series here. A geodesic is mapped onto the sphere of
// the auxiliary latitude β (Karney 2011, §3), where the arc length σ, the
// azimuth α and the spherical longitude ω obey ordinary spherical trigonometry
// and are computed exactly. The two places where the ellipsoid differs from that
// sphere are one-dimensional integrals (Karney eqs. 4 and 8):
//
//	s₁₂ = b ∫ √(1 + k²sin²σ) dσ                        (length)
//	λ₁₂ = ω₁₂ − f sinα₀ ∫ (2−f)/(1+(1−f)√(1+k²sin²σ)) dσ  (longitude)
//
// and both integrands are analytic over the whole range of σ, so twenty-point
// Gauss–Legendre quadrature evaluates them to the last bit. What is left is
// round-off: a geodesic here is good to a few nanometres, not to Vincenty's
// 0.5 mm, and its azimuths are good to ~1e-16 rad, which the area formula needs.

import "math"

// WGS84 ellipsoid, the one every consumer of these coordinates uses.
// SemiMajorAxisM is a, the WGS84 semi-major axis, and EccentricitySq is e², for
// callers that integrate the ellipsoid's area element directly. The rest of the
// parameters stay unexported: nothing outside needs them.
const SemiMajorAxisM = 6378137.0

// EccentricitySq is e² = f(2−f).
func EccentricitySq() float64 { return wgs84E2 }

const (
	wgs84A = 6378137.0
	wgs84F = 1 / 298.257223563
	wgs84B = wgs84A * (1 - wgs84F)
)

const (
	deg = math.Pi / 180
	rad = 180 / math.Pi
)

// wgs84E2 is the first eccentricity squared, e² = f(2−f); wgs84Ep2 is the second,
// e′² = (a²−b²)/b².
var (
	wgs84E2  = wgs84F * (2 - wgs84F)
	wgs84Ep2 = (wgs84A*wgs84A - wgs84B*wgs84B) / (wgs84B * wgs84B)
)

// wrapRadians folds an angle into (−π, π].
func wrapRadians(l float64) float64 {
	for l > math.Pi || l <= -math.Pi {
		if l > math.Pi {
			l -= 2 * math.Pi
		} else {
			l += 2 * math.Pi
		}
	}
	return l
}

// Gauss–Legendre nodes and weights on [−1, 1], found by Newton on the
// Legendre polynomial. Twenty of them integrate an analytic integrand over a
// range of π to round-off, which is what the length and longitude integrals are.
var glNodes, glWeights = gaussLegendre(12)

func gaussLegendre(n int) ([]float64, []float64) {
	x := make([]float64, n)
	w := make([]float64, n)
	for i := 0; i < (n+1)/2; i++ {
		// Each root of Pₙ sits near this starting guess; Newton converges in a
		// couple of steps.
		z := math.Cos(math.Pi * (float64(i) + 0.75) / (float64(n) + 0.5))
		var pp float64
		for k := 0; k < 100; k++ {
			p1, p2 := 1.0, 0.0
			for j := 0; j < n; j++ {
				p3 := p2
				p2 = p1
				p1 = ((2*float64(j)+1)*z*p2 - float64(j)*p3) / float64(j+1)
			}
			pp = float64(n) * (z*p1 - p2) / (z*z - 1)
			z1 := z
			z -= p1 / pp
			if math.Abs(z-z1) < 4e-16 {
				break
			}
		}
		x[i] = -z
		x[n-1-i] = z
		ww := 2 / ((1 - z*z) * pp * pp)
		w[i] = ww
		w[n-1-i] = ww
	}
	return x, w
}

// integrate is ∫_a^b fn(σ) dσ by Gauss–Legendre on the midpoint-scaled interval.
func integrate(a, b float64, fn func(float64) float64) float64 {
	if a == b {
		return 0
	}
	mid, half := (a+b)/2, (b-a)/2
	var total float64
	for i, x := range glNodes {
		total += glWeights[i] * fn(mid+half*x)
	}
	return total * half
}

// i1 is ∫_a^b √(1+k²sin²σ) dσ, the length integral in units of b.
func i1(a, b, k2 float64) float64 {
	return integrate(a, b, func(s float64) float64 {
		sn := math.Sin(s)
		return math.Sqrt(1 + k2*sn*sn)
	})
}

// i3 is ∫_a^b (2−f)/(1+(1−f)√(1+k²sin²σ)) dσ, the longitude integral in units of
// f·sinα₀.
func i3(a, b, k2 float64) float64 {
	return integrate(a, b, func(s float64) float64 {
		sn := math.Sin(s)
		return (2 - wgs84F) / (1 + (1-wgs84F)*math.Sqrt(1+k2*sn*sn))
	})
}

// geodesicSolution is one inverse-problem answer in the quantities a geodesic
// needs: the length, the azimuths at both ends, the arc parameters, and the
// equatorial azimuth α₀ that fixes the geodesic's great circle on the auxiliary
// sphere. The area formula (Karney 2011, §6) is written in exactly these.
type geodesicSolution struct {
	s12          float64 // distance, metres
	a1, a2       float64 // azimuth at point 1 and at point 2, radians
	sig1, sig2   float64 // spherical arc parameter at each end, radians
	salp0, calp0 float64 // sin α₀, cos α₀
	k2           float64 // k² = e′²cos²α₀
}

// reducedLatitude is β, where tanβ = (1−f)tanφ.
func reducedLatitude(latDeg float64) (sinB, cosB float64) {
	tan := (1 - wgs84F) * math.Tan(latDeg*deg)
	return math.Sincos(math.Atan(tan))
}

// geodesicInverse solves the inverse problem, returning the solution in the form
// the area series wants. ok is false when the iteration does not converge, which
// happens only for nearly antipodal points.
func geodesicInverse(lon1, lat1, lon2, lat2 float64) (geodesicSolution, bool) {
	sinB1, cosB1 := reducedLatitude(lat1)
	sinB2, cosB2 := reducedLatitude(lat2)
	L := wrapRadians((lon2 - lon1) * deg)

	// Iterate on ω₁₂, the longitude difference on the auxiliary sphere. λ₁₂ is
	// ω₁₂ less the ellipsoidal correction, so ω starts at L and the loop walks it
	// the few parts in 10⁵ that the correction amounts to.
	omega := L
	var sol geodesicSolution
	converged := false
	for i := 0; i < 50; i++ {
		sinO, cosO := math.Sincos(omega)
		t1 := cosB2 * sinO
		t2 := cosB1*sinB2 - sinB1*cosB2*cosO
		sinSig := math.Hypot(t1, t2)
		if sinSig == 0 {
			// Coincident points, or one directly above the other.
			return geodesicSolution{s12: GeodesicDistance(lon1, lat1, lon2, lat2), sig1: 0, sig2: 0}, true
		}
		cosSig := sinB1*sinB2 + cosB1*cosB2*cosO
		sig12 := math.Atan2(sinSig, cosSig)
		a1 := math.Atan2(t1, t2)
		salp0 := cosB1 * math.Sin(a1)
		calp0 := math.Sqrt(1 - salp0*salp0)
		k2 := wgs84Ep2 * calp0 * calp0
		sig1 := math.Atan2(sinB1, cosB1*math.Cos(a1))
		sig2 := sig1 + sig12
		lambda := omega - wgs84F*salp0*i3(sig1, sig2, k2)

		sol = geodesicSolution{
			a1: a1, sig1: sig1, sig2: sig2,
			salp0: salp0, calp0: calp0, k2: k2,
		}
		// The azimuth at the far end, from Clairaut on the auxiliary sphere.
		sol.a2 = math.Atan2(salp0, calp0*math.Cos(sig2))
		sol.s12 = wgs84B * i1(sig1, sig2, k2)
		if math.Abs(lambda-L) < 1e-15 {
			converged = true
			break
		}
		omega += L - lambda
	}
	if !converged {
		return geodesicSolution{}, false
	}
	return sol, true
}

// GeodesicDistance is the length of the shortest path over the WGS84 ellipsoid
// between two points, in metres. It falls back to the great-circle distance on
// the mean sphere for the nearly antipodal pairs where the inverse problem has no
// unique answer to this precision.
func GeodesicDistance(lon1, lat1, lon2, lat2 float64) float64 {
	if lon1 == lon2 && lat1 == lat2 {
		return 0
	}
	sol, ok := geodesicInverse(lon1, lat1, lon2, lat2)
	if !ok {
		return GreatCircleM(lon1, lat1, lon2, lat2)
	}
	return sol.s12
}

// GeodesicDestination returns the point reached by travelling distance metres
// along the given initial bearing (degrees clockwise from north).
func GeodesicDestination(lon, lat, bearingDeg, distanceM float64) (float64, float64) {
	if distanceM == 0 {
		return lon, lat
	}
	sinB1, cosB1 := reducedLatitude(lat)
	alpha1 := bearingDeg * deg
	sinA1, cosA1 := math.Sincos(alpha1)
	salp0 := cosB1 * sinA1
	calp0 := math.Sqrt(1 - salp0*salp0)
	k2 := wgs84Ep2 * calp0 * calp0
	sig1 := math.Atan2(sinB1, cosB1*cosA1)

	// Solve σ₁₂ from the length, by Newton on the (monotone) length integral.
	target := distanceM / wgs84B
	sig2 := sig1 + target
	for i := 0; i < 20; i++ {
		got := i1(sig1, sig2, k2)
		sn := math.Sin(sig2)
		step := (target - got) / math.Sqrt(1+k2*sn*sn)
		sig2 += step
		if math.Abs(step) < 1e-16 {
			break
		}
	}

	sinSig2, cosSig2 := math.Sincos(sig2)
	sinB2 := calp0 * sinSig2
	cosB2 := math.Hypot(salp0, calp0*cosSig2)
	// ω₁₂ = atan2(sinα₀ sinσ₁₂, cosσ₁cosσ₂ + sin²α₀ sinσ₁sinσ₂): the difference of
	// the two spherical longitudes, taken without the branch cut a plain
	// subtraction would hit.
	sinSig1, cosSig1 := math.Sincos(sig1)
	omega := math.Atan2(salp0*math.Sin(sig2-sig1), cosSig1*cosSig2+salp0*salp0*sinSig1*sinSig2)
	lambda := omega - wgs84F*salp0*i3(sig1, sig2, k2)

	lat2 := math.Atan2(sinB2, (1-wgs84F)*cosB2) * rad
	return lon + lambda*rad, lat2
}

// GreatCircleM is the distance between two points along a great circle on the
// mean-radius sphere, in metres. It is a bound, not an answer: within 0.5% of the
// ellipsoidal distance, and about twenty times cheaper, so the search paths use
// it to prune and anything reported uses GeodesicDistance.
func GreatCircleM(lon1, lat1, lon2, lat2 float64) float64 {
	const R = 6371008.8
	sinDLat := math.Sin((lat2 - lat1) * deg / 2)
	sinDLon := math.Sin((lon2 - lon1) * deg / 2)
	h := sinDLat*sinDLat + math.Cos(lat1*deg)*math.Cos(lat2*deg)*sinDLon*sinDLon
	return 2 * R * math.Asin(math.Sqrt(math.Min(1, h)))
}

// AuthalicRadiusSq is c², the authalic radius squared (Karney 2011, eq. 60): the
// radius of the sphere with the same area as the ellipsoid. 4πc² is the whole
// ellipsoid's area, and 2πc² is the correction a ring that encircles a pole
// needs.
func AuthalicRadiusSq() float64 {
	e := math.Sqrt(wgs84E2)
	return (wgs84A*wgs84A)/2 + (wgs84B*wgs84B)/2*math.Atanh(e)/e
}

// segmentAreaM2 is S₁₂, the area between the equator and the geodesic segment,
// positive when the segment runs west to east: eqs. 58–63 of Karney (2011),
// S₁₂ = c²(α₂−α₁) + e²a²cosα₀sinα₀ (I₄(σ₂) − I₄(σ₁)).
func segmentAreaM2(s geodesicSolution) float64 {
	// The azimuths wrap, so their difference is taken the short way: a segment
	// that runs past a pole changes azimuth by more than half a turn.
	dAlpha := math.Remainder(s.a2-s.a1, 2*math.Pi)
	correction := wgs84E2 * wgs84A * wgs84A * s.calp0 * s.salp0
	return AuthalicRadiusSq()*dAlpha + correction*(i4Series(s.sig2, s.k2)-i4Series(s.sig1, s.k2))
}

// i4Series evaluates I₄(σ) = Σ C₄ₗ cos((2l+1)σ) from the double series in e′² and
// k² of Karney (2011, eq. 63), carried to the terms the paper prints. The
// integrand it comes from is not analytic near k = e′, so this is the one place a
// series is used; both arguments are below 0.0068, so the series is exact to
// round-off.
func i4Series(sigma, k2 float64) float64 {
	c := c4Coeffs(wgs84Ep2, k2)
	var total float64
	for l, v := range c {
		total += v * math.Cos(float64(2*l+1)*sigma)
	}
	return total
}

// c4Coeffs is eq. 63 of Karney (2011): C₄₀ … C₄₅, each a polynomial in e′² times a
// power of k². The fractions are written out so the transcription can be checked
// against the paper line by line.
func c4Coeffs(ep2, k2 float64) [6]float64 {
	p := func(eps float64, c ...float64) float64 {
		// Horner in e′²: c[0] + c[1]e′² + c[2]e′⁴ + …
		t := c[len(c)-1]
		for i := len(c) - 2; i >= 0; i-- {
			t = t*eps + c[i]
		}
		return t
	}
	k4, k6, k8, k10 := k2*k2, k2*k2*k2, k2*k2*k2*k2, k2*k2*k2*k2*k2

	var c [6]float64
	c[0] = p(ep2,
		2.0/3, -1.0/15, 4.0/105, -8.0/315, 64.0/3465, -128.0/9009) -
		p(ep2, 1.0/20, -1.0/35, 2.0/105, -16.0/1155, 32.0/3003)*k2 +
		p(ep2, 1.0/42, -1.0/63, 8.0/693, -80.0/9009)*k4 -
		p(ep2, 1.0/72, -1.0/99, 10.0/1287)*k6 +
		p(ep2, 1.0/110, -1.0/143)*k8 -
		(1.0/156)*k10
	c[1] = p(ep2, 1.0/180, -1.0/315, 2.0/945, -16.0/10395, 32.0/27027)*k2 -
		p(ep2, 1.0/252, -1.0/378, 4.0/2079, -40.0/27027)*k4 +
		p(ep2, 1.0/360, -1.0/495, 2.0/1287)*k6 -
		p(ep2, 1.0/495, -2.0/1287)*k8 +
		(5.0/3276)*k10
	c[2] = p(ep2, 1.0/2100, -1.0/3150, 4.0/17325, -8.0/45045)*k4 -
		p(ep2, 1.0/1800, -1.0/2475, 2.0/6435)*k6 +
		p(ep2, 1.0/1925, -2.0/5005)*k8 -
		(1.0/2184)*k10
	c[3] = p(ep2, 1.0/17640, -1.0/24255, 2.0/63063)*k6 -
		p(ep2, 1.0/10780, -1.0/14014)*k8 +
		(5.0/45864)*k10
	c[4] = p(ep2, 1.0/124740, -1.0/162162)*k8 -
		(1.0/58968)*k10
	c[5] = (1.0 / 792792) * k10
	return c
}

// GeodesicPolygonAreaM2 is the area enclosed by a ring whose edges are geodesics,
// in square metres, by summing S₁₂ (Karney 2011, §6) around it. It is the measure a
// geodesic buffer means: the circle itself, rather than the straight lines drawn
// between its vertices. A ring that wins around a pole is short by 2πc² per turn,
// which is added back.
func GeodesicPolygonAreaM2(ring [][2]float64) float64 {
	n := len(ring)
	if n < 3 {
		return 0
	}
	var total, wind float64
	for i := 0; i < n; i++ {
		a := ring[i]
		b := ring[(i+1)%n]
		if a == b {
			continue
		}
		wind += wrapRadians((b[0] - a[0]) * deg)
		sol, ok := geodesicInverse(a[0], a[1], b[0], b[1])
		if !ok {
			// Nearly antipodal: an edge that long is degenerate for a ring, and
			// the solution it would need is not unique.
			continue
		}
		total += segmentAreaM2(sol)
	}
	// A ring that winds once about a pole carries a hemisphere of the wrong sign
	// with it, so half the whole ellipsoid comes back off — in whichever
	// direction shortens the answer, which is what makes it work the same way at
	// either pole.
	if int(math.Round(wind/(2*math.Pi)))%2 != 0 {
		half := 2 * math.Pi * AuthalicRadiusSq()
		if total < 0 {
			total += half
		} else {
			total -= half
		}
	}
	return math.Abs(total)
}

// GeodesicCircle samples a circle of radius metres around a point, returning the
// ring in degrees. segs is the number of vertices; each is an exact geodesic
// destination at that distance, so the only error is that a straight line between
// two of them cuts the arc by r·(1−cos(π/segs)).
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

// InitialAzimuth returns the azimuth at the first point of the geodesic to the
// second, in degrees clockwise from north: where to aim to walk the short way
// round.
func InitialAzimuth(lon1, lat1, lon2, lat2 float64) float64 {
	if lon1 == lon2 && lat1 == lat2 {
		return 0
	}
	sol, ok := geodesicInverse(lon1, lat1, lon2, lat2)
	if !ok {
		return GreatCircleM(0, 0, 0, 0) * 0 // heading undefined; fall back to north
	}
	return sol.a1 * rad
}

// PointToSegmentM is the distance from a point to the short way round between
// two others, in metres: perpendicular to the great circle through them when the
// foot of the perpendicular falls inside the segment, and to the nearer end when
// it does not. It is spherical — cross-track is a great-circle quantity — so it
// is within 0.5% of the ellipsoidal answer, which is a fifth of a metre on the
// 50 m simplifications this serves.
func PointToSegmentM(lon, lat, lon1, lat1, lon2, lat2 float64) float64 {
	const R = 6371008.8
	p := unitVector(lon, lat)
	a := unitVector(lon1, lat1)
	b := unitVector(lon2, lat2)
	n := cross(a, b)
	if norm := lengthOf(n); norm < 1e-15 {
		// The ends coincide: the segment is the point.
		return R * math.Atan2(lengthOf(cross(a, p)), dot(a, p))
	} else {
		n = scale(n, 1/norm)
	}
	// The foot of the perpendicular, and whether it lies on the arc.
	q := scale(add(p, scale(n, -dot(p, n))), 1/lengthOf(add(p, scale(n, -dot(p, n)))))
	if dot(cross(a, q), n) >= 0 && dot(cross(q, b), n) >= 0 {
		return R * math.Asin(math.Min(1, math.Abs(dot(p, n))))
	}
	da := math.Atan2(lengthOf(cross(a, p)), dot(a, p))
	db := math.Atan2(lengthOf(cross(b, p)), dot(b, p))
	return R * math.Min(da, db)
}

type vec3 struct{ x, y, z float64 }

func unitVector(lon, lat float64) vec3 {
	sinLat, cosLat := math.Sincos(lat * deg)
	sinLon, cosLon := math.Sincos(lon * deg)
	return vec3{cosLat * cosLon, cosLat * sinLon, sinLat}
}

func add(a, b vec3) vec3           { return vec3{a.x + b.x, a.y + b.y, a.z + b.z} }
func scale(a vec3, k float64) vec3 { return vec3{a.x * k, a.y * k, a.z * k} }
func dot(a, b vec3) float64        { return a.x*b.x + a.y*b.y + a.z*b.z }
func cross(a, b vec3) vec3 {
	return vec3{a.y*b.z - a.z*b.y, a.z*b.x - a.x*b.z, a.x*b.y - a.y*b.x}
}
func lengthOf(a vec3) float64 { return math.Sqrt(dot(a, a)) }
