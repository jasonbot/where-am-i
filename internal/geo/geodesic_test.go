package geo

import (
	"math"
	"testing"
)

func TestGeodesicDistance(t *testing.T) {
	// One degree of latitude on the meridian at the equator: 110 574.39 m.
	if d := GeodesicDistance(0, 0, 0, 1); math.Abs(d-110574.39) > 0.5 {
		t.Fatalf("1 deg of latitude = %.2f m, want 110574.39", d)
	}
	// One degree of longitude on the equator: 111 319.49 m.
	if d := GeodesicDistance(0, 0, 1, 0); math.Abs(d-111319.49) > 0.5 {
		t.Fatalf("1 deg of longitude at the equator = %.2f m, want 111319.49", d)
	}
	// A parallel is not a geodesic: the shortest line between two points at 60N
	// bows poleward, so it is shorter than the arc along the parallel, whose
	// radius there is N(60)·cos(60).
	const f = 1 / 298.257223563
	const e2 = f * (2 - f)
	sin60, cos60 := math.Sincos(60 * math.Pi / 180)
	n60 := 6378137 / math.Sqrt(1-e2*sin60*sin60)
	parallelArc := n60 * cos60 * math.Pi / 180
	d := GeodesicDistance(0, 60, 1, 60)
	if d >= parallelArc {
		t.Fatalf("0,60 to 1,60 = %.1f m, not shorter than the parallel arc %.1f", d, parallelArc)
	}
	if math.Abs(d-55799.5) > 3 {
		t.Fatalf("0,60 to 1,60 = %.1f m, want ~55799.5", d)
	}
	// GeographicLib's WGS84 answer for San Francisco to New York, to the
	// millimetre.
	if d := GeodesicDistance(-122.4, 37.78, -74.0, 40.7); math.Abs(d-4138130.633059) > 1e-3 {
		t.Fatalf("SF to NY = %.6f m, want 4138130.633059", d)
	}
	// Nearly antipodal pairs have no unique answer to this precision; the
	// great-circle fallback still answers within a few kilometres.
	if d := GeodesicDistance(0, 0, 179.5, 0.5); math.Abs(d-19950000) > 50000 {
		t.Fatalf("near-antipodal distance = %.0f m", d)
	}
	if d := GeodesicDistance(3, 4, 3, 4); d != 0 {
		t.Fatalf("identical points are %.3f m apart", d)
	}
}

func TestGeodesicDestination(t *testing.T) {
	// Karney (2011), table 7: from 0,40 on azimuth 30 for 10 000 km.
	lon, lat := GeodesicDestination(0, 40, 30, 1e7)
	if math.Abs(lon-137.844900044) > 1e-9 || math.Abs(lat-41.793310205) > 1e-9 {
		t.Fatalf("destination 137.8449,41.7933 came out %.9f,%.9f", lon, lat)
	}
	// From the equator, one degree north is 110 574 m on WGS84.
	lon, lat = GeodesicDestination(0, 0, 0, 110574)
	if math.Abs(lon) > 1e-9 || math.Abs(lat-1.0) > 2e-4 {
		t.Fatalf("north 110574 m from 0,0 = %.6f,%.6f", lon, lat)
	}
	// East along the equator, one degree of longitude.
	lon, lat = GeodesicDestination(0, 0, 90, 111319.49)
	if math.Abs(lat) > 1e-9 || math.Abs(lon-1.0) > 2e-4 {
		t.Fatalf("east 111319 m from 0,0 = %.6f,%.6f", lon, lat)
	}
	// Zero distance is the identity.
	if x, y := GeodesicDestination(-122.2, 45.5, 33, 0); x != -122.2 || y != 45.5 {
		t.Fatalf("zero distance moved the point")
	}
	// A destination is on the circle: distance back is the distance asked for.
	for _, b := range []float64{0, 45, 90, 180, 300} {
		x, y := GeodesicDestination(-122.2, 45.5, b, 1234.5)
		if d := GeodesicDistance(-122.2, 45.5, x, y); math.Abs(d-1234.5) > 1e-6 {
			t.Fatalf("bearing %.0f: asked for 1234.5 m, got %.6f", b, d)
		}
	}
}

// The area references below are GeographicLib's PolygonArea on the same vertices,
// which is the same construction (S₁₂ summed round a geodesic ring) computed
// independently. Every case agrees to 1e-8 relative or better; what is left is
// the cancellation of large S₁₂ terms when a small ring is summed.
func TestGeodesicPolygonArea(t *testing.T) {
	cases := []struct {
		name string
		ring [][2]float64
		want float64
	}{
		{"one degree cell at 45N", [][2]float64{{0, 45}, {1, 45}, {1, 46}, {0, 46}}, 8686379301.739562988},
		{"hundredth degree cell", [][2]float64{{-122.16, 37.72}, {-122.15, 37.72}, {-122.15, 37.73}, {-122.16, 37.73}}, 978492.846827507},
		{"five hundredth degree cell", [][2]float64{{-122.16, 37.72}, {-122.14, 37.72}, {-122.14, 37.74}, {-122.16, 37.74}}, 3913711.566509247},
		{"box across forty degrees", [][2]float64{{-10, 30}, {40, 30}, {40, 60}, {-10, 60}}, 12587008936421.050781250},
		// A ring that winds about the north pole: the answer is the cap, and it
		// needs the hemisphere correction to come out at all.
		{"polar cap ring", [][2]float64{{0, 80}, {90, 80}, {180, 80}, {-90, 80}}, 2507270031169.875},
		{"same ring, the other way", [][2]float64{{0, 80}, {-90, 80}, {180, 80}, {90, 80}}, 2507270031169.875},
		{"ten km circle at 65N", GeodesicCircle(0, 65, 10000, 360), 314143251.825693190},
		{"one km circle at the equator", GeodesicCircle(0, 0, 1000, 16), 3061467.454079608},
		{"twenty km circle near the pole", GeodesicCircle(0, 89.5, 20000, 100), 1255809374.528045654},
	}
	for _, c := range cases {
		got := GeodesicPolygonAreaM2(c.ring)
		if rel := math.Abs(got-c.want) / c.want; rel > 1e-8 {
			t.Errorf("%s: area %.6f, want %.6f (%.2e off)", c.name, got, c.want, rel)
		}
	}
}

// TestGeodesicSegmentArea is Karney (2011) table 7: a 10 000 km geodesic from 0,40
// on azimuth 30 encloses 84 275 623.422 35 km² with the equator, and reaches
// azimuth 149.090 169 318 07° at the far end. The second check is what the area
// series is worth: it is built on those azimuths.
func TestGeodesicSegmentArea(t *testing.T) {
	lon, lat := GeodesicDestination(0, 40, 30, 1e7)
	sol, ok := geodesicInverse(0, 40, lon, lat)
	if !ok {
		t.Fatal("inverse did not converge")
	}
	if km2 := segmentAreaM2(sol) / 1e6; math.Abs(km2-84275623.42235) > 1e-4 {
		t.Fatalf("S12 = %.5f km², want 84275623.42235", km2)
	}
	if a2 := sol.a2 * rad; math.Abs(a2-149.09016931807) > 1e-9 {
		t.Fatalf("final azimuth %.11f, want 149.09016931807", a2)
	}
	// A segment along the equator encloses nothing with the equator, and a
	// meridian likewise.
	if a := segmentAreaM2(mustInverse(t, 0, 0, 10, 0)); math.Abs(a) > 1e-6 {
		t.Fatalf("equatorial segment area %.6f", a)
	}
	if a := segmentAreaM2(mustInverse(t, 0, 10, 0, 20)); math.Abs(a) > 1e-6 {
		t.Fatalf("meridional segment area %.6f", a)
	}
}

func mustInverse(t *testing.T, lon1, lat1, lon2, lat2 float64) geodesicSolution {
	t.Helper()
	sol, ok := geodesicInverse(lon1, lat1, lon2, lat2)
	if !ok {
		t.Fatalf("inverse %.3f,%.3f → %.3f,%.3f did not converge", lon1, lat1, lon2, lat2)
	}
	return sol
}

func TestAuthalicRadiusCoversTheEllipsoid(t *testing.T) {
	// 4πc² is the whole ellipsoid's area: 510 065 621.724 km², the textbook
	// figure for WGS84.
	if a := 4 * math.Pi * AuthalicRadiusSq(); math.Abs(a/1e6-510065621.724) > 1 {
		t.Fatalf("ellipsoid area %.3f km², want 510065621.724", a/1e6)
	}
}

func TestPointToSegment(t *testing.T) {
	// Perpendicular distance to a parallel five thousandths of a degree south:
	// half a kilometre and a bit.
	d := PointToSegmentM(-122.15, 37.725, -122.16, 37.73, -122.14, 37.73)
	if math.Abs(d-555.9) > 2 {
		t.Fatalf("perpendicular distance = %.2f m, want ~555.9", d)
	}
	// Past the end of the segment, the distance is to the end.
	d = PointToSegmentM(-122.20, 37.73, -122.16, 37.73, -122.14, 37.73)
	end := GeodesicDistance(-122.20, 37.73, -122.16, 37.73)
	// The distance is spherical, so it is within half a percent of the
	// ellipsoidal end distance — which is what this function promises.
	if rel := math.Abs(d-end) / end; rel > 0.005 {
		t.Fatalf("beyond the end: %.3f m, want the end distance %.3f (%.3f%% off)", d, end, rel*100)
	}
	// A point in the middle of the segment is as far away as the great circle
	// bows from the parallel through the ends: (1.7 km)²/8R, a few centimetres.
	if d := PointToSegmentM(-122.15, 37.73, -122.16, 37.73, -122.14, 37.73); d > 0.1 {
		t.Fatalf("point on the segment is %.6f m away", d)
	}
	// A degenerate segment behaves as a point.
	if d := PointToSegmentM(-122.15, 37.73, -122.15, 37.73, -122.15, 37.73); d > 1e-6 {
		t.Fatalf("degenerate segment: %.6f m", d)
	}
}

func TestGreatCircleIsABound(t *testing.T) {
	// The sphere is within 1% of the ellipsoid, which is all a pruning bound
	// promises (a degree of latitude at the equator is the worst case, 0.56%).
	for _, c := range [][4]float64{{0, 0, 1, 0}, {0, 0, 0, 1}, {-122.4, 37.78, -74.0, 40.7}, {10, 60, 40, 61}} {
		g := GreatCircleM(c[0], c[1], c[2], c[3])
		e := GeodesicDistance(c[0], c[1], c[2], c[3])
		if rel := math.Abs(g-e) / e; rel > 0.01 {
			t.Errorf("%v: sphere %.1f vs ellipsoid %.1f (%.3f%% off)", c, g, e, rel*100)
		}
	}
}

func TestAroundFollowsTheGeodesicCircle(t *testing.T) {
	// The box must hold every point of the circle, and it must not be loose: the
	// extreme it found has to be reached by walking the circle.
	cases := [][3]float64{
		{-122.6765, 45.5231, 500},
		{-122.144079, 37.738478, 1000},
		{10, 80, 100000}, // a high latitude, where Δlat/cos(lat) is a third too wide
		{0, 0, 500},
		{5, -60, 20000},
		{179.5, 12, 200000},
	}
	for _, c := range cases {
		lon, lat, r := c[0], c[1], c[2]
		box := Around(lon, lat, r)
		var maxLon, maxLat, minLat float64
		for b := 0; b < 3600; b++ {
			x, y := GeodesicDestination(lon, lat, float64(b)/10, r)
			if d := math.Abs(wrapRadians((x-lon)*deg)) * rad; d > maxLon {
				maxLon = d
			}
			maxLat = math.Max(maxLat, y)
			minLat = math.Min(minLat, y)
		}
		if dLon := math.Abs(wrapRadians((box.XMax - lon) * deg)) * rad; dLon < maxLon-1e-6 {
			t.Errorf("%v: box half-width %.9f° misses a point at %.9f°", c, dLon, maxLon)
		}
		if lat > 0 && maxLat > box.YMax+1e-9 || lat < 0 && minLat < box.YMin-1e-9 {
			t.Errorf("%v: box latitude [%f,%f] misses [%f,%f]", c, box.YMin, box.YMax, minLat, maxLat)
		}
		// Not loose: within a hair of the circle.
		if dLon := math.Abs(wrapRadians((box.XMax - lon) * deg)) * rad; dLon > maxLon*1.001+1e-9 {
			t.Errorf("%v: box half-width %.9f° is far wider than the circle's %.9f°", c, dLon, maxLon)
		}
	}
}

func TestGaussLegendre(t *testing.T) {
	// ∫₀^π sin = 2: twenty nodes on an analytic integrand is exact to round-off.
	if got := integrate(0, math.Pi, math.Sin); math.Abs(got-2) > 1e-15 {
		t.Fatalf("∫₀^π sin = %.17f, want 2", got)
	}
	if got := integrate(-3, 5, func(x float64) float64 { return x * x }); math.Abs(got-(125.0/3+9)) > 1e-12 {
		t.Fatalf("∫ x² = %.12f", got)
	}
}
