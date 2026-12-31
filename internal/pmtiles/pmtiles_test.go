package pmtiles

import "testing"

// TestTileID checks the Hilbert ordering against positions worked out by hand,
// and that the inverse agrees.
func TestTileID(t *testing.T) {
	if got := TileID(0, 0, 0); got != 0 {
		t.Fatalf("z0 = %d", got)
	}
	// Hilbert orientation is not unique; these are the positions this curve
	// takes, confirmed against the live archive: at zoom 2 the entry this code
	// picks for (0,1) holds Mexico and Guatemala, and the one for (1,0) holds
	// Greenland, which is where those tiles are.
	want := map[[3]uint32]uint64{
		{1, 0, 0}: 1, {1, 0, 1}: 2, {1, 1, 1}: 3, {1, 1, 0}: 4,
		{2, 0, 0}: 5, {2, 1, 0}: 6, {2, 1, 1}: 7, {2, 0, 1}: 8,
		{2, 0, 2}: 9, {2, 0, 3}: 10, {2, 1, 3}: 11, {2, 1, 2}: 12,
	}
	for k, w := range want {
		if got := TileID(k[0], k[1], k[2]); got != w {
			t.Errorf("TileID(%d,%d,%d) = %d, want %d", k[0], k[1], k[2], got, w)
		}
	}
	for z := uint32(0); z <= 6; z++ {
		n := uint32(1) << z
		for x := uint32(0); x < n; x++ {
			for y := uint32(0); y < n; y++ {
				id := TileID(z, x, y)
				acc := uint64(0)
				for i := uint32(0); i < z; i++ {
					acc += uint64(1) << (2 * i)
				}
				gx, gy := HilbertXY(z, id-acc)
				if gx != x || gy != y {
					t.Fatalf("round trip z%d %d,%d -> %d -> %d,%d", z, x, y, id, gx, gy)
				}
			}
		}
	}
}

func TestDirectory(t *testing.T) {
	// Two entries: tile 3 run 1 len 10, then tile 4 run 2 with contiguous offset.
	b := []byte{}
	put := func(v uint64) {
		for v >= 0x80 {
			b = append(b, byte(v)|0x80)
			v >>= 7
		}
		b = append(b, byte(v))
	}
	put(2)  // count
	put(3)  // tileID delta
	put(1)  // tileID delta
	put(1)  // runLength
	put(2)  // runLength
	put(10) // length
	put(20) // length
	put(0)  // offset: first entry, no previous
	put(0)  // offset: contiguous with the previous
	entries, err := decodeDirectory(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d", len(entries))
	}
	if entries[0].TileID != 3 || entries[0].RunLength != 1 || entries[0].Length != 10 || entries[0].Offset != 0 {
		t.Fatalf("entry0 = %+v", entries[0])
	}
	if entries[1].TileID != 4 || entries[1].RunLength != 2 || entries[1].Offset != 10 {
		t.Fatalf("entry1 = %+v", entries[1])
	}
	if e, ok := find(entries, 5); !ok || e.TileID != 4 {
		t.Fatalf("find(5) = %+v %v", e, ok)
	}
	if _, ok := find(entries, 6); ok {
		t.Fatal("find(6) found an entry past the last run")
	}
}

func TestZXYFor(t *testing.T) {
	x, y := ZXYFor(-122.6765, 45.5231, 12)
	if x != 652 || y != 1464 {
		t.Fatalf("portland z12 = %d,%d", x, y)
	}
	x, y = ZXYFor(0, 0, 0)
	if x != 0 || y != 0 {
		t.Fatalf("z0 = %d,%d", x, y)
	}
}
