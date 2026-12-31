package overture

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestPointWKB(t *testing.T) {
	// little-endian point at (-122.6765, 45.5231)
	le := make([]byte, 21)
	le[0] = 0x01
	binary.LittleEndian.PutUint32(le[1:5], 1)
	binary.LittleEndian.PutUint64(le[5:13], math.Float64bits(-122.6765))
	binary.LittleEndian.PutUint64(le[13:21], math.Float64bits(45.5231))
	lon, lat, ok := PointWKB(le)
	if !ok || math.Abs(lon+122.6765) > 1e-9 || math.Abs(lat-45.5231) > 1e-9 {
		t.Fatalf("le point = %v %v %v", lon, lat, ok)
	}

	be := make([]byte, 21)
	be[0] = 0x00
	binary.BigEndian.PutUint32(be[1:5], 1)
	binary.BigEndian.PutUint64(be[5:13], math.Float64bits(-122.6765))
	binary.BigEndian.PutUint64(be[13:21], math.Float64bits(45.5231))
	lon, lat, ok = PointWKB(be)
	if !ok || math.Abs(lon+122.6765) > 1e-9 || math.Abs(lat-45.5231) > 1e-9 {
		t.Fatalf("be point = %v %v %v", lon, lat, ok)
	}

	linestring := append([]byte{0x01, 0x02, 0x00, 0x00, 0x00}, be[5:]...)
	if _, _, ok := PointWKB(linestring); ok {
		t.Fatal("a linestring decoded as a point")
	}
}
