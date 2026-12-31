package overture

import (
	"bytes"
	"os"
	"testing"
)

// TestRemoteReadAt fetches a real byte range and compares it against a local
// copy, if one is provided. Opt in with:
//
//	WHEREAMI_URL=... WHEREAMI_REF=/tmp/ref.bin WHEREAMI_OFF=16384 go test ./internal/overture -run Remote
func TestRemoteReadAt(t *testing.T) {
	url := os.Getenv("WHEREAMI_URL")
	ref := os.Getenv("WHEREAMI_REF")
	if url == "" || ref == "" {
		t.Skip("set WHEREAMI_URL and WHEREAMI_REF to run")
	}
	want, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFetcher(FetchOptions{BlockSize: 64 << 10})
	at, _, err := f.Reader(url)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := at.ReadAt(got, 16384); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("first difference at byte %d of %d", i, len(want))
			}
		}
	}
	if s := f.Stats(); s.Gets > 40 {
		t.Fatalf("%d GETs for %d bytes", s.Gets, len(want))
	} else {
		t.Logf("%d GETs, %.2f MB, block %d", s.Gets, float64(s.Bytes)/1e6, s.BlockSize)
	}
}
