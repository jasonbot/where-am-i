package overture

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// rangeServer serves a fixed blob with Range support and counts GETs.
func rangeServer(t *testing.T, blob []byte) (*httptest.Server, *int64) {
	t.Helper()
	var gets int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(blob)))
			return
		}
		atomic.AddInt64(&gets, 1)
		parse := func(s string) (int64, int64, bool) {
			var lo, hi int64
			if _, err := fmt.Sscanf(strings.TrimPrefix(s, "bytes="), "%d-%d", &lo, &hi); err != nil {
				return 0, 0, false
			}
			return lo, hi, true
		}
		lo, hi, ok := parse(r.Header.Get("Range"))
		if !ok || lo > int64(len(blob)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if hi >= int64(len(blob)) {
			hi = int64(len(blob)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", lo, hi, len(blob)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(blob[lo : hi+1])
	}))
	t.Cleanup(srv.Close)
	return srv, &gets
}

func TestReaderCoalescesAndCaches(t *testing.T) {
	blob := make([]byte, 64*1024)
	for i := range blob {
		blob[i] = byte(i * 7)
	}
	srv, gets := rangeServer(t, blob)

	f := NewFetcher(FetchOptions{BlockSize: 4096, MaxInflight: 2, MemBytes: 1 << 20})
	at, size, err := f.Reader(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(len(blob)) {
		t.Fatalf("size = %d, want %d", size, len(blob))
	}

	// One small read pulls exactly one block.
	p := make([]byte, 100)
	if _, err := at.ReadAt(p, 10); err != nil {
		t.Fatal(err)
	}
	if want := blob[10:110]; !bytes.Equal(p, want) {
		t.Fatal("short read returned the wrong bytes")
	}
	if *gets != 1 {
		t.Fatalf("after one read: %d GETs, want 1", *gets)
	}

	// A second read inside the same block must not touch the network.
	if _, err := at.ReadAt(p, 100); err != nil {
		t.Fatal(err)
	}
	if *gets != 1 {
		t.Fatalf("cached read: %d GETs, want 1", *gets)
	}

	// A small read straddling a block boundary pulls the blocks it needs, not more.
	small := make([]byte, 200)
	if _, err := at.ReadAt(small, 4090); err != nil {
		t.Fatal(err)
	}
	if want := blob[4090:4290]; !bytes.Equal(small, want) {
		t.Fatal("straddling read returned the wrong bytes")
	}
	if got := *gets; got > 3 {
		t.Fatalf("straddling small read: %d GETs, want <= 3", got)
	}

	// A read that wants most of a multi-block span is one GET.
	before := atomic.LoadInt64(gets)
	big := make([]byte, 16*1024)
	if _, err := at.ReadAt(big, 2048); err != nil {
		t.Fatal(err)
	}
	if want := blob[2048 : 2048+len(big)]; !bytes.Equal(big, want) {
		t.Fatal("large read returned the wrong bytes")
	}
	after := atomic.LoadInt64(gets)
	if after-before > 1 {
		t.Fatalf("large read used %d GETs, want 1", after-before)
	}

	// Reading past the end reports EOF but still returns what it could.
	tail := make([]byte, 10)
	n, err := at.ReadAt(tail, int64(len(blob))-4)
	if n != 4 || err != io.EOF {
		t.Fatalf("tail read: n=%d err=%v, want 4, EOF", n, err)
	}
}

// Two fetchers with different block sizes must not share cache entries.
func TestDiskCacheKeyedByBlockSize(t *testing.T) {
	blob := make([]byte, 32*1024)
	for i := range blob {
		blob[i] = byte(i)
	}
	srv, _ := rangeServer(t, blob)
	dir := t.TempDir()

	big := NewFetcher(FetchOptions{BlockSize: 16384, Dir: dir})
	small := NewFetcher(FetchOptions{BlockSize: 4096, Dir: dir})
	for _, f := range []*Fetcher{big, small} {
		at, _, err := f.Reader(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		p := make([]byte, 8192)
		if _, err := at.ReadAt(p, 5000); err != nil {
			t.Fatal(err)
		}
		if want := blob[5000 : 5000+len(p)]; !bytes.Equal(p, want) {
			t.Fatalf("block size %d returned the wrong bytes", f.opt.BlockSize)
		}
	}
}

func TestFetcherStatsAndDiskCache(t *testing.T) {
	blob := bytes.Repeat([]byte("overture"), 2048)
	srv, gets := rangeServer(t, blob)
	dir := t.TempDir()

	f := NewFetcher(FetchOptions{BlockSize: 4096, Dir: dir})
	at, _, err := f.Reader(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := make([]byte, 4096)
	if _, err := at.ReadAt(p, 0); err != nil {
		t.Fatal(err)
	}
	if s := f.Stats(); s.Gets != 1 || s.Bytes != int64(len(p)) {
		t.Fatalf("stats = %+v, want 1 GET of %d bytes", s, len(p))
	}

	// A fresh fetcher over the same on-disk cache hits the disk, not the network.
	first := atomic.LoadInt64(gets)
	f2 := NewFetcher(FetchOptions{BlockSize: 4096, Dir: dir})
	at2, _, err := f2.Reader(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := at2.ReadAt(p, 0); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt64(gets); got != first {
		t.Fatalf("disk-cached read made %d GETs, want 0", got-first)
	}
	if s := f2.Stats(); s.DiskHits == 0 {
		t.Fatal("expected a disk hit")
	}
}
