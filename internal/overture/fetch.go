// Package overture reads Overture Maps GeoParquet straight from the public
// object store with HTTP range requests: no DuckDB, no CGO, no up-front
// download.
package overture

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// FetchOptions tunes the ranged reader.
type FetchOptions struct {
	Client      *http.Client // nil: a 60s-timeout default
	BlockSize   int64        // cached granularity, default 1 MiB
	MaxInflight int          // concurrent GETs per reader, default 6
	MaxGlobal   int          // concurrent GETs across the whole fetcher, default 16
	MemBytes    int64        // in-memory block cache budget, default 256 MiB
	Dir         string       // optional on-disk block cache
	Retries     int          // retries per GET, default 2
}

func (o FetchOptions) withDefaults() FetchOptions {
	if o.Client == nil {
		o.Client = &http.Client{Timeout: 60 * time.Second}
	}
	if o.BlockSize <= 0 {
		o.BlockSize = 1 << 20
	}
	if o.MaxInflight <= 0 {
		o.MaxInflight = 6
	}
	if o.MaxGlobal <= 0 {
		o.MaxGlobal = 16
	}
	if o.MemBytes <= 0 {
		o.MemBytes = 256 << 20
	}
	if o.Retries <= 0 {
		o.Retries = 2
	}
	return o
}

// Fetcher serves io.ReaderAt implementations over HTTP, caching blocks so that
// parquet's many small page reads turn into a handful of large GETs.
type Fetcher struct {
	opt FetchOptions

	mu     sync.Mutex
	files  map[string]*remoteFile
	blocks map[blockKey]*cacheEntry
	lru    []blockKey // oldest first; small enough that a slice is fine
	used   int64

	global chan struct{} // caps concurrent GETs across every file

	gets, bytes, cacheHits, diskHits int64 // atomic counters
}

type blockKey struct {
	url string
	idx int64
}

type cacheEntry struct {
	data []byte
}

// NewFetcher returns a fetcher. It holds no network state until used.
func NewFetcher(opt FetchOptions) *Fetcher {
	opt = opt.withDefaults()
	return &Fetcher{
		opt:    opt,
		files:  map[string]*remoteFile{},
		blocks: map[blockKey]*cacheEntry{},
		global: make(chan struct{}, opt.MaxGlobal),
	}
}

// Stats reports cumulative fetch activity.
type Stats struct {
	Gets      int64
	Bytes     int64
	MemHits   int64
	DiskHits  int64
	BlockSize int64
}

func (f *Fetcher) Stats() Stats {
	return Stats{
		Gets:      atomic.LoadInt64(&f.gets),
		Bytes:     atomic.LoadInt64(&f.bytes),
		MemHits:   atomic.LoadInt64(&f.cacheHits),
		DiskHits:  atomic.LoadInt64(&f.diskHits),
		BlockSize: f.opt.BlockSize,
	}
}

// ResetStats zeroes the counters, for measuring one query.
func (f *Fetcher) ResetStats() {
	for _, p := range []*int64{&f.gets, &f.bytes, &f.cacheHits, &f.diskHits} {
		atomic.StoreInt64(p, 0)
	}
}

// Reader returns a random-access view of the remote object.
func (f *Fetcher) Reader(url string) (io.ReaderAt, int64, error) {
	f.mu.Lock()
	rf := f.files[url]
	f.mu.Unlock()
	if rf != nil {
		return rf, rf.size, nil
	}
	size, err := f.size(url)
	if err != nil {
		return nil, 0, err
	}
	rf = &remoteFile{f: f, url: url, size: size, pending: map[int64]*inflight{}, sem: make(chan struct{}, f.opt.MaxInflight)}
	f.mu.Lock()
	if old := f.files[url]; old != nil {
		f.mu.Unlock()
		return old, old.size, nil
	}
	f.files[url] = rf
	f.mu.Unlock()
	return rf, size, nil
}

type remoteFile struct {
	f       *Fetcher
	url     string
	size    int64
	sem     chan struct{}
	mu      sync.Mutex
	pending map[int64]*inflight
}

type inflight struct {
	done chan struct{}
	data []byte
	err  error
}

func (rf *remoteFile) Size() int64 { return rf.size }

func (f *Fetcher) size(url string) (int64, error) {
	req, _ := http.NewRequest(http.MethodHead, url, nil)
	resp, err := f.opt.Client.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
			return resp.ContentLength, nil
		}
	}
	// HEAD can be blocked; ask for one byte and read the total from the header.
	req, _ = http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Range", "bytes=0-0")
	resp, err = f.opt.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		var total int64
		if _, err := fmt.Sscanf(cr[lastSlash(cr)+1:], "%d", &total); err == nil && total > 0 {
			return total, nil
		}
	}
	if resp.ContentLength > 0 && resp.StatusCode == http.StatusOK {
		return resp.ContentLength, nil
	}
	return 0, &StatusError{URL: url, Code: resp.StatusCode, Op: "determine the size"}
}

// StatusError is an HTTP status the fetcher cannot use: the object is missing,
// withdrawn or the server refused the range request.
type StatusError struct {
	URL  string
	Code int
	Op   string // "" for a plain GET
}

func (e *StatusError) Error() string {
	if e.Op == "" {
		return fmt.Sprintf("overture: %s: status %d", e.URL, e.Code)
	}
	return fmt.Sprintf("overture: cannot %s of %s (status %d)", e.Op, e.URL, e.Code)
}

// IsGone reports whether err says the object is gone for good: a 410, or a 404
// where it used to be, both of which mean "stop retrying, resolve again".
func IsGone(err error) bool {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code == http.StatusGone || se.Code == http.StatusNotFound
	}
	return false
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return 0
}

// ReadAt implements io.ReaderAt by copying out of cached blocks.
func (rf *remoteFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("overture: negative offset")
	}
	if off >= rf.size {
		return 0, io.EOF
	}
	want := off + int64(len(p))
	end := want
	if end > rf.size {
		end = rf.size
	}
	bs := rf.f.opt.BlockSize
	// A read spanning several blocks (a parquet footer, typically ~5 MB) is
	// fetched as one range instead of one GET per block: same bytes, one round
	// trip, then the pieces are cached individually.
	first, last := off/bs, (end-1)/bs
	// Only when the caller actually wants most of the span: parquet reads data
	// pages a few hundred bytes at a time, and those must not drag in a megabyte.
	if last > first && end-off <= maxCoalesce && int64(len(p)) >= (last-first+1)*bs/2 {
		if err := rf.f.prefetchSpan(rf, first, last); err != nil {
			return 0, err
		}
	}
	n := 0
	for idx := first; idx*bs < end; idx++ {
		b, err := rf.f.block(rf, idx)
		if err != nil {
			return n, err
		}
		base := idx * bs
		lo := max64(off, base) - base
		hi := min64(end, base+bs) - base
		if hi > int64(len(b)) {
			hi = int64(len(b))
		}
		if lo < hi {
			n += copy(p[n:], b[lo:hi])
		}
	}
	if end < want {
		return n, io.EOF
	}
	return n, nil
}

// maxCoalesce caps how many bytes one ReadAt will pull in a single GET.
const maxCoalesce = 16 << 20

// prefetchSpan pulls blocks [first,last] in as few GETs as possible: cached
// blocks are skipped and each contiguous run of missing blocks is one request.
// This is what turns a parquet footer (5 MB across 5 blocks) into one GET, and
// a second process over the same on-disk cache into none.
func (f *Fetcher) prefetchSpan(rf *remoteFile, first, last int64) error {
	bs := f.opt.BlockSize
	var runStart int64 = -1
	flush := func(endExclusive int64) error {
		if runStart < 0 {
			return nil
		}
		lo := runStart * bs
		hi := min64(endExclusive*bs, rf.size) - 1
		f.global <- struct{}{}
		rf.sem <- struct{}{}
		b, _, err := f.rangeGet(rf.url, lo, hi)
		<-rf.sem
		<-f.global
		if err != nil {
			return err
		}
		for idx := runStart; idx < endExclusive; idx++ {
			s := (idx - runStart) * bs
			if s >= int64(len(b)) {
				break
			}
			e := min64(s+bs, int64(len(b)))
			f.memPut(rf.url, idx, b[s:e])
			f.diskPut(rf.url, idx, b[s:e])
		}
		runStart = -1
		return nil
	}
	for idx := first; idx <= last; idx++ {
		// Load disk-cached blocks first, otherwise a fresh process would refetch
		// the whole footer from the network over the top of a warm cache.
		if !f.memHas(rf.url, idx) && f.opt.Dir != "" {
			if b := f.diskGet(rf.url, idx); b != nil {
				atomic.AddInt64(&f.diskHits, 1)
				f.memPut(rf.url, idx, b)
			}
		}
		if f.memHas(rf.url, idx) {
			if err := flush(idx); err != nil {
				return err
			}
			continue
		}
		if runStart < 0 {
			runStart = idx
		}
	}
	return flush(last + 1)
}

// memHas reports whether a block is cached, without touching the LRU order.
func (f *Fetcher) memHas(url string, idx int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.blocks[blockKey{url, idx}]
	return ok
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// block returns one cached block, fetching it if nobody else is.
func (f *Fetcher) block(rf *remoteFile, idx int64) ([]byte, error) {
	if b := f.memGet(rf.url, idx); b != nil {
		atomic.AddInt64(&f.cacheHits, 1)
		return b, nil
	}
	if f.opt.Dir != "" {
		if b := f.diskGet(rf.url, idx); b != nil {
			atomic.AddInt64(&f.diskHits, 1)
			f.memPut(rf.url, idx, b)
			return b, nil
		}
	}

	rf.mu.Lock()
	p := rf.pending[idx]
	owner := p == nil
	if owner {
		p = &inflight{done: make(chan struct{})}
		rf.pending[idx] = p
	}
	rf.mu.Unlock()

	if owner {
		p.data, p.err = f.fetchBlock(rf, idx)
		if p.err == nil {
			f.memPut(rf.url, idx, p.data)
			f.diskPut(rf.url, idx, p.data)
		}
		rf.mu.Lock()
		delete(rf.pending, idx)
		rf.mu.Unlock()
		close(p.done)
	} else {
		<-p.done
	}
	return p.data, p.err
}

func (f *Fetcher) fetchBlock(rf *remoteFile, idx int64) ([]byte, error) {
	bs := f.opt.BlockSize
	lo := idx * bs
	hi := min64(lo+bs, rf.size) - 1
	var lastErr error
	for attempt := 0; attempt <= f.opt.Retries; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
		}
		f.global <- struct{}{}
		rf.sem <- struct{}{}
		b, retry, err := f.rangeGet(rf.url, lo, hi)
		<-rf.sem
		<-f.global
		if err == nil {
			return b, nil
		}
		lastErr = err
		if !retry {
			break
		}
	}
	return nil, lastErr
}

// rangeGet performs one HTTP GET for [lo,hi] and reports whether a retry is
// worth attempting.
func (f *Fetcher) rangeGet(url string, lo, hi int64) (data []byte, retry bool, err error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", lo, hi))
	resp, err := f.opt.Client.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusPartialContent:
	case resp.StatusCode == http.StatusOK:
		// The server ignored Range: refuse rather than pull the whole file.
		return nil, false, fmt.Errorf("overture: %s ignored range request (%d bytes)", url, resp.ContentLength)
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return nil, true, &StatusError{URL: url, Code: resp.StatusCode}
	default:
		return nil, false, &StatusError{URL: url, Code: resp.StatusCode}
	}
	want := hi - lo + 1
	buf, err := io.ReadAll(io.LimitReader(resp.Body, want+1))
	if err != nil {
		return nil, true, err
	}
	if int64(len(buf)) != want {
		return nil, true, fmt.Errorf("overture: %s: short read %d != %d", url, len(buf), want)
	}
	atomic.AddInt64(&f.gets, 1)
	atomic.AddInt64(&f.bytes, int64(len(buf)))
	return buf, false, nil
}

func (f *Fetcher) memGet(url string, idx int64) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e, ok := f.blocks[blockKey{url, idx}]; ok {
		f.touch(blockKey{url, idx})
		return e.data
	}
	return nil
}

func (f *Fetcher) memPut(url string, idx int64, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := blockKey{url, idx}
	if _, ok := f.blocks[k]; ok {
		return
	}
	f.blocks[k] = &cacheEntry{data: data}
	f.lru = append(f.lru, k)
	f.used += int64(len(data))
	for f.used > f.opt.MemBytes && len(f.lru) > 0 {
		old := f.lru[0]
		f.lru = f.lru[1:]
		if e, ok := f.blocks[old]; ok {
			f.used -= int64(len(e.data))
			delete(f.blocks, old)
		}
	}
}

func (f *Fetcher) touch(k blockKey) {
	for i := len(f.lru) - 1; i >= 0; i-- {
		if f.lru[i] == k {
			f.lru = append(append(f.lru[:i], f.lru[i+1:]...), k)
			return
		}
	}
}

func (f *Fetcher) blockPath(url string, idx int64) string {
	// The block size is part of the key: the same object cached at 1 MiB and at
	// 64 KiB would otherwise collide and hand back the wrong bytes.
	sum := sha256.Sum256([]byte(url))
	return filepath.Join(f.opt.Dir,
		fmt.Sprintf("%s-%d", hex.EncodeToString(sum[:8]), f.opt.BlockSize),
		fmt.Sprintf("%08x.bin", idx))
}

func (f *Fetcher) diskGet(url string, idx int64) []byte {
	b, err := os.ReadFile(f.blockPath(url, idx))
	if err != nil {
		return nil
	}
	return b
}

func (f *Fetcher) diskPut(url string, idx int64, data []byte) {
	if f.opt.Dir == "" {
		return
	}
	p := f.blockPath(url, idx)
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	f.noteURL(dir, url)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}
