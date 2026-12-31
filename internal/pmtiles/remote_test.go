package pmtiles

import (
	"bytes"
	"os"
	"testing"

	"github.com/jscheier/where-am-i/internal/overture"
)

// Opt-in: WHEREAMI_PMTILES=<url> WHEREAMI_REF=/tmp/z0.tile go test ./internal/pmtiles -run Remote -v
func TestRemoteTile(t *testing.T) {
	url := os.Getenv("WHEREAMI_PMTILES")
	ref := os.Getenv("WHEREAMI_REF")
	if url == "" || ref == "" {
		t.Skip("set WHEREAMI_PMTILES and WHEREAMI_REF")
	}
	want, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	f := overture.NewFetcher(overture.FetchOptions{BlockSize: 64 << 10})
	at, size, err := f.Reader(url)
	if err != nil {
		t.Fatal(err)
	}
	a, err := Open(at, size)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := a.read(a.H.TileDataOffset, uint64(len(want)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, want) {
		for i := range raw {
			if raw[i] != want[i] {
				t.Fatalf("raw bytes differ at %d of %d", i, len(want))
			}
		}
	}
	out, err := a.decompress(raw, a.H.TileCompression)
	if err != nil {
		t.Fatalf("decompress of the correct bytes failed: %v", err)
	}
	t.Logf("tile section ok, %d bytes -> %d decompressed, %d GETs", len(out), len(out), f.Stats().Gets)
	if _, err := a.Tile(0, 0, 0); err != nil {
		t.Fatalf("Tile(0,0,0): %v", err)
	}
}
