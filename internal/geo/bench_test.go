package geo

import "testing"

func BenchmarkGeodesicDistance(b *testing.B) {
	for i := 0; i < b.N; i++ {
		GeodesicDistance(-122.144079, 37.738478, -122.15, 37.74)
	}
}

func BenchmarkGeodesicDestination(b *testing.B) {
	for i := 0; i < b.N; i++ {
		GeodesicDestination(-122.144079, 37.738478, 33, 500)
	}
}

func BenchmarkGreatCircle(b *testing.B) {
	for i := 0; i < b.N; i++ {
		GreatCircleM(-122.144079, 37.738478, -122.15, 37.74)
	}
}

func BenchmarkAround(b *testing.B) {
	for i := 0; i < b.N; i++ {
		Around(-122.144079, 37.738478, 1000)
	}
}

func BenchmarkPolygonArea(b *testing.B) {
	ring := GeodesicCircle(-122.144079, 37.738478, 500, 32)
	for i := 0; i < b.N; i++ {
		GeodesicPolygonAreaM2(ring)
	}
}
