package transit

// Getting the feed catalog off GitHub.
//
// The catalog is only ever read as files: Sources() walks a directory of JSON
// manifests and dirStamp notices when it changes. No history, no branches, no
// diffs — so the repository's source archive is the whole of what is needed, and
// a plain HTTPS download gets it without a git binary on the machine (Windows
// ships without one) and without a git implementation in the build.
//
// GitHub is a shared and sometimes unhappy service, so a fetch is polite and
// patient: one archive request per process at a time, a gap between requests,
// bounded retries with jittered backoff, Retry-After honoured, and a copy of the
// catalog that already works is never thrown away because a refresh failed.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// CatalogTarball is the source archive of the feed catalog: the branch tip
	// as a gzipped tar, about half a megabyte. Its manifests are all that is
	// read, so nothing else from the repository is unpacked.
	CatalogTarball = "https://codeload.github.com/MobilityData/mobility-database-catalogs/tar.gz/refs/heads/main"

	// CatalogRef names the branch CatalogTarball points at, for the record.
	CatalogRef = "refs/heads/main"

	// CatalogMaxAge is how long a fetched catalog answers without asking GitHub
	// whether a newer one exists. A revalidation is a conditional GET, so a
	// catalog that has not changed costs a 304 and no body.
	CatalogMaxAge = 30 * 24 * time.Hour

	// catalogMarker records where the trees on disk came from and when. It is
	// what tells a fetched catalog from a half-written or empty directory.
	catalogMarker = ".whereami-catalog.json"

	// maxCatalogBytes caps one download, so a wrong URL or a wrong mirror cannot
	// fill the disk.
	maxCatalogBytes = 64 << 20

	// maxManifestBytes caps one manifest, which in practice is a few kilobytes.
	maxManifestBytes = 4 << 20

	// maxCatalogAttempts bounds the requests one fetch makes.
	maxCatalogAttempts = 4

	// defaultRetryBase is the first backoff: doubled per attempt, then jittered.
	defaultRetryBase = 600 * time.Millisecond

	// maxRetryWait caps one wait, whether chosen here or asked for by
	// Retry-After, so a bad header cannot park a call for an hour.
	maxRetryWait = 30 * time.Second

	// minRequestGap is the least time between two catalog requests from one
	// process, so a burst of tool calls does not become a burst of traffic.
	minRequestGap = 2 * time.Second

	// fetchTimeout bounds one whole download.
	fetchTimeout = 3 * time.Minute
)

// catalogStamp is the marker file's content.
type catalogStamp struct {
	// Source is "codeload" for a fetched archive, or "" for a directory made
	// some other way (an older git clone, a hand-made copy).
	Source string `json:"source"`
	// Ref is the branch the archive came from.
	Ref string `json:"ref,omitempty"`
	// ETag lets the next check be conditional: unchanged answers 304.
	ETag string `json:"etag,omitempty"`
	// Fetched is when the bytes last arrived, or last proved unchanged.
	Fetched time.Time `json:"fetched"`
	// Manifests is how many manifest files the archive held.
	Manifests int `json:"manifests,omitempty"`
}

var (
	// catalogFetchMu keeps one process to one fetch at a time, whichever
	// goroutine, tool or MCP client asked. A Catalog is cheap and is made per
	// call, so the lock cannot live on it.
	catalogFetchMu sync.Mutex

	// catalogLastNet is when this process last sent a request to GitHub. Guarded
	// by catalogFetchMu.
	catalogLastNet time.Time

	// defaultClient is shared so connections are reused across fetches.
	defaultClient = &http.Client{Timeout: fetchTimeout}
)

// Ensure makes the catalog readable. It fetches the archive when there is no
// catalog on disk, and asks GitHub whether there is a newer one when refresh is
// set or when the copy on disk is older than CatalogMaxAge. It is the only
// network call the agency search makes; everything else reads the files.
//
// A failure never costs an answer that a working copy on disk could give: the
// fetch error is returned only when refresh was asked for outright, or when
// there is nothing to answer from.
func (c *Catalog) Ensure(ctx context.Context, refresh bool) error {
	if c.Dir == "" {
		return fmt.Errorf("transit: no catalog directory configured")
	}
	catalogFetchMu.Lock()
	defer catalogFetchMu.Unlock()

	stamped, haveStamp := c.readStamp()
	if !c.usable() {
		if err := c.fetch(ctx, ""); err != nil {
			return err
		}
		return nil
	}
	if !haveStamp {
		// A catalog made some other way — a git clone from an older build, or a
		// copy carried between machines. Take the archive once so refreshes stop
		// needing git, but keep the tree if GitHub cannot be reached.
		if err := c.fetch(ctx, ""); err != nil {
			c.debugf("transit: keeping the catalog on disk: %v", err)
		}
		return nil
	}
	if !refresh {
		if age := c.now().Sub(stamped.Fetched); age < c.maxAge() {
			return nil
		}
	}
	if err := c.fetch(ctx, stamped.ETag); err != nil {
		if refresh {
			// Asked for outright, so say so: the caller's request to see a newer
			// catalog did not happen, even though the one on disk still answers.
			return err
		}
		c.debugf("transit: keeping the catalog on disk: %v", err)
	}
	return nil
}

// fetch downloads the catalog archive and swaps it in for Dir. etag, when set,
// makes the request conditional: a 304 leaves the files alone and only moves the
// stamp's Fetched forward. Everything worth retrying is retried here, whether it
// failed before the headers (a connection, a 5xx, a 429) or during the body (a
// transfer cut off mid-archive).
func (c *Catalog) fetch(ctx context.Context, etag string) error {
	// The swap renames into place, so the parent has to exist before the first
	// byte lands: <cache>/transit is not there on a cold machine.
	if err := os.MkdirAll(filepath.Dir(c.Dir), 0o755); err != nil {
		return fmt.Errorf("transit: %w", err)
	}
	base := c.retryBase()
	var lastErr error
	var wait time.Duration
	for attempt := 1; attempt <= maxCatalogAttempts; attempt++ {
		if wait > 0 {
			if err := sleepCtx(ctx, wait); err != nil {
				return err
			}
		}
		if err := c.throttle(ctx); err != nil {
			return err
		}
		resp, err := c.request(ctx, etag)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lastErr, wait = err, jitter(backoff(attempt, base))
			c.debugf("catalog: attempt %d/%d failed: %v", attempt, maxCatalogAttempts, err)
			continue
		}
		switch resp.StatusCode {
		case http.StatusNotModified:
			resp.Body.Close()
			return c.revalidated(resp)
		case http.StatusOK:
		default:
			lastErr = fmt.Errorf("transit: fetching the feed catalog: %s: %s",
				resp.Status, bodyLine(resp))
			if !retryableStatus(resp.StatusCode) {
				return lastErr
			}
			c.debugf("catalog: attempt %d/%d: %v", attempt, maxCatalogAttempts, lastErr)
			if ra, ok := retryAfter(resp); ok {
				wait = min(ra, maxRetryWait)
			} else {
				wait = jitter(backoff(attempt, base))
			}
			continue
		}

		st := catalogStamp{
			Source:  "codeload",
			Ref:     CatalogRef,
			ETag:    resp.Header.Get("ETag"),
			Fetched: c.now(),
		}
		st.Manifests, err = c.extract(resp.Body)
		resp.Body.Close()
		if err != nil {
			if !errors.Is(err, errTransfer) || ctx.Err() != nil {
				return err
			}
			// The bytes stopped early. The next try starts over from zero and
			// writes nothing until it has a whole archive.
			lastErr, wait = err, jitter(backoff(attempt, base))
			c.debugf("catalog: attempt %d/%d: %v", attempt, maxCatalogAttempts, err)
			continue
		}
		if err := c.writeStamp(st); err != nil {
			return err
		}
		c.debugf("catalog: %d manifests into %s (etag %q)", st.Manifests, c.Dir, st.ETag)
		return nil
	}
	return fmt.Errorf("%w (gave up after %d attempts)", lastErr, maxCatalogAttempts)
}

// revalidated records a 304: the files on disk are still what GitHub has, so
// only the stamp's Fetched moves.
func (c *Catalog) revalidated(resp *http.Response) error {
	st, ok := c.readStamp()
	if !ok {
		st = catalogStamp{Source: "codeload", Ref: CatalogRef}
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		st.ETag = etag
	}
	st.Fetched = c.now()
	c.debugf("catalog: unchanged (304), %s", c.Dir)
	return c.writeStamp(st)
}

// request is one GET of the archive. The User-Agent names this tool, as GitHub's
// API asks: anonymous traffic is otherwise unattributable, and unattributable
// traffic is what gets throttled.
func (c *Catalog) request(ctx context.Context, etag string) (*http.Response, error) {
	url := c.URL
	if url == "" {
		url = CatalogTarball
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "whereami (+https://github.com/jasonbot/where-am-i)")
	req.Header.Set("Accept", "application/x-gzip, application/octet-stream")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	c.debugf("catalog: GET %s (etag %q)", url, etag)
	return c.client().Do(req)
}

// throttle holds a request back until minRequestGap has passed since the last
// one this process sent.
func (c *Catalog) throttle(ctx context.Context) error {
	gap := c.MinGap
	if gap == 0 {
		gap = minRequestGap
	}
	if !catalogLastNet.IsZero() {
		if d := gap - time.Since(catalogLastNet); d > 0 {
			if err := sleepCtx(ctx, d); err != nil {
				return err
			}
		}
	}
	catalogLastNet = time.Now()
	return nil
}

// extract unpacks the manifests from the archive and swaps the result in for
// Dir. Only catalogs/sources/gtfs/schedule/*.json is written: the repository's
// README, taxonomy, issue templates and the rest are not read by anything here.
// The swap is a rename, so a reader either sees the old catalog or the new one.
func (c *Catalog) extract(body io.Reader) (int, error) {
	zr, err := gzip.NewReader(io.LimitReader(body, maxCatalogBytes))
	if err != nil {
		return 0, fmt.Errorf("%w: transit: reading the catalog archive: %w", errTransfer, err)
	}
	defer zr.Close()

	tmp, err := os.MkdirTemp(filepath.Dir(c.Dir), filepath.Base(c.Dir)+".tmp-")
	if err != nil {
		return 0, fmt.Errorf("transit: %w", err)
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, CatalogManifestDir)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return 0, fmt.Errorf("transit: %w", err)
	}

	tr := tar.NewReader(zr)
	n := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("%w: transit: reading the catalog archive: %w", errTransfer, err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name, ok := manifestName(h.Name)
		if !ok {
			continue
		}
		if h.Size > maxManifestBytes {
			return 0, fmt.Errorf("transit: %s in the catalog archive is %d bytes, too big to be a manifest", h.Name, h.Size)
		}
		b, err := io.ReadAll(io.LimitReader(tr, maxManifestBytes))
		if err != nil {
			return 0, fmt.Errorf("%w: transit: reading %s from the catalog archive: %w", errTransfer, h.Name, err)
		}
		if err := os.WriteFile(filepath.Join(dest, name), b, 0o644); err != nil {
			return 0, fmt.Errorf("transit: %w", err)
		}
		n++
	}
	if n == 0 {
		return 0, fmt.Errorf("transit: the catalog archive held no manifests under %s", CatalogManifestDir)
	}

	// Swap: the old tree is moved aside, never deleted first, so a failure here
	// leaves the catalog that was working where it was. Two processes that both
	// fetch at once are rare (a process fetches one catalog at a time); the
	// rename is what settles it, and the loser keeps the winner's tree.
	old := c.Dir + ".old"
	if err := os.RemoveAll(old); err != nil {
		return 0, fmt.Errorf("transit: %w", err)
	}
	if _, err := os.Stat(c.Dir); err == nil {
		if err := os.Rename(c.Dir, old); err != nil {
			return 0, fmt.Errorf("transit: %w", err)
		}
	}
	if err := os.Rename(tmp, c.Dir); err != nil {
		// Another process — the MCP server and a CLI run, say — may have swapped
		// its own copy in first. A catalog that reads is as good as ours, so keep
		// theirs rather than fail.
		if c.usable() {
			c.debugf("catalog: another writer replaced %s; keeping it (%v)", c.Dir, err)
			return n, nil
		}
		if rerr := os.Rename(old, c.Dir); rerr != nil {
			c.debugf("catalog: could not put %s back: %v", c.Dir, rerr)
		}
		return 0, fmt.Errorf("transit: %w", err)
	}
	if err := os.RemoveAll(old); err != nil {
		c.debugf("catalog: leaving %s behind: %v", old, err)
	}
	return n, nil
}

// errTransfer marks a failure that happened on the wire rather than in the
// archive itself, so a retry is worth making: the download was cut off, not the
// repository corrupt.
var errTransfer = errors.New("transfer failed")

// manifestName takes one archive entry and returns the manifest file name when
// the entry is one of the catalog's manifests: the archive's leading directory
// is stripped, the rest must sit exactly in CatalogManifestDir, and a name that
// climbs out of the tree is refused.
func manifestName(entry string) (string, bool) {
	clean := path.Clean(strings.TrimPrefix(entry, "/"))
	if clean == "." || strings.Contains(clean, "..") {
		return "", false
	}
	parts := strings.SplitN(clean, "/", 2)
	if len(parts) != 2 {
		return "", false
	}
	rest := parts[1] // the archive's top directory is GitHub's "<repo>-<ref>"
	dir, file := path.Split(rest)
	if strings.TrimSuffix(dir, "/") != CatalogManifestDir {
		return "", false
	}
	if file == "" || !strings.HasSuffix(file, ".json") {
		return "", false
	}
	return file, true
}

// usable reports whether Dir already holds a catalog that Sources can read.
func (c *Catalog) usable() bool {
	ents, err := os.ReadDir(filepath.Join(c.Dir, CatalogManifestDir))
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			return true
		}
	}
	return false
}

// readStamp reads the marker file. A catalog written by an older build has none:
// it is still usable, it just has no ETag to revalidate with.
func (c *Catalog) readStamp() (catalogStamp, bool) {
	b, err := os.ReadFile(filepath.Join(c.Dir, catalogMarker))
	if err != nil {
		return catalogStamp{}, false
	}
	var st catalogStamp
	if err := json.Unmarshal(b, &st); err != nil {
		c.debugf("catalog: %s is unreadable, fetching afresh: %v", catalogMarker, err)
		return catalogStamp{}, false
	}
	return st, true
}

// writeStamp records the catalog's provenance. Failing to write it is not worth
// failing a fetch over: the manifests are what the answers come from.
func (c *Catalog) writeStamp(st catalogStamp) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.Dir, catalogMarker), append(b, '\n'), 0o644); err != nil {
		c.debugf("catalog: could not write %s: %v", catalogMarker, err)
	}
	return nil
}

// retryableStatus reports whether asking again could plausibly work. Being
// blocked (403) or pointed at nothing (404) does not become true on a retry.
func retryableStatus(code int) bool {
	switch {
	case code == http.StatusRequestTimeout, code == http.StatusTooManyRequests:
		return true
	case code >= 500:
		return true
	}
	return false
}

// retryAfter reads a Retry-After header, as seconds or as an HTTP date.
func retryAfter(resp *http.Response) (time.Duration, bool) {
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			secs = 0
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d, true
		}
		return 0, true
	}
	return 0, false
}

// bodyLine reads a little of a failed response's body, so the error says what
// GitHub objected to rather than only the status code.
func bodyLine(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	resp.Body.Close()
	return strings.Join(strings.Fields(string(b)), " ")
}

// backoff is the delay before attempt n+1: base doubled per attempt, capped.
func backoff(attempt int, base time.Duration) time.Duration {
	if base <= 0 {
		base = defaultRetryBase
	}
	d := float64(base) * math.Pow(2, float64(attempt-1))
	return time.Duration(math.Min(d, float64(maxRetryWait)))
}

// jitter spreads a wait uniformly over [d/2, d]: many clients that failed
// together then do not come back together.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return d
	}
	var v uint64
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	half := int64(d / 2)
	span := int64(d) - half
	return time.Duration(half + int64(v%uint64(span+1)))
}

// sleepCtx waits, and gives up when the caller does.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// The knobs below all have defaults, so a zero Catalog is a working one.

func (c *Catalog) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return defaultClient
}

func (c *Catalog) retryBase() time.Duration {
	if c.RetryBase > 0 {
		return c.RetryBase
	}
	return defaultRetryBase
}

func (c *Catalog) maxAge() time.Duration {
	if c.MaxAge > 0 {
		return c.MaxAge
	}
	return CatalogMaxAge
}

func (c *Catalog) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
