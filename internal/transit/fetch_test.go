package transit

// The catalog is fetched over HTTPS, so these tests stand a test server in for
// GitHub: no network, no git binary, and the shapes a flaky GitHub answers with
// (5xx, 429, a broken connection, a 304) can be produced on demand.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTestCatalog returns a catalog pointed at url that never sleeps for the
// request gap and retries a millisecond apart.
func newTestCatalog(dir, url string) *Catalog {
	c := NewCatalog(dir)
	c.URL = url
	c.MinGap = -1
	c.RetryBase = time.Millisecond
	return c
}

// manifestJSON is one catalog manifest, small but shaped like the real ones.
func manifestJSON(id int, provider, name string) string {
	return fmt.Sprintf(`{"mdb_source_id":%d,"data_type":"gtfs","provider":%q,"name":%q,
	"location":{"country_code":"US","subdivision_name":"California",
	"bounding_box":{"minimum_latitude":33.7,"maximum_latitude":34.3,
	"minimum_longitude":-118.9,"maximum_longitude":-117.9}},
	"urls":{"direct_download":"https://example.com/feed.zip"}}`, id, provider, name)
}

// archive builds a gzipped tar shaped like GitHub's source archive: everything
// under one "<repo>-<ref>/" directory.
func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		h := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// catalogFiles is a plausible archive: manifests, plus the repository's other
// files, which must not be unpacked.
func catalogFiles() map[string]string {
	return map[string]string{
		"mobility-database-catalogs-main/catalogs/sources/gtfs/schedule/lm.json":   manifestJSON(29, "LA Metro", "Bus"),
		"mobility-database-catalogs-main/catalogs/sources/gtfs/schedule/bart.json": manifestJSON(53, "Bay Area Rapid Transit (BART)", ""),
		"mobility-database-catalogs-main/README.md":                                "not a manifest",
		"mobility-database-catalogs-main/catalogs/sources/gtfs/realtime/x.json":    manifestJSON(99, "Somewhere", "Realtime"),
	}
}

// serve answers with the archive, counts the requests, and records what the
// client sent.
func serve(t *testing.T, body []byte) (*httptest.Server, *int32, *[]http.Header) {
	t.Helper()
	var n int32
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		seen = append(seen, r.Header.Clone())
		w.Header().Set("ETag", `"abc123"`)
		w.Header().Set("Content-Type", "application/x-gzip")
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n, &seen
}

func TestCatalogFetchExtractsManifests(t *testing.T) {
	// Two levels of directory that do not exist yet: on a cold machine neither
	// <cache>/transit nor the catalog inside it is there.
	dir := filepath.Join(t.TempDir(), "transit", "mobility-database-catalogs")
	srv, hits, seen := serve(t, archive(t, catalogFiles()))
	c := newTestCatalog(dir, srv.URL)

	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	if ua := (*seen)[0].Get("User-Agent"); !strings.Contains(ua, "whereami") {
		t.Fatalf("user agent = %q, want it to name this tool", ua)
	}

	all, err := c.Sources()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("sources = %d, want 2 (only gtfs/schedule manifests)", len(all))
	}
	if all[0].ID != "mdb-53" && all[1].ID != "mdb-53" {
		t.Fatalf("sources = %+v", all)
	}

	// Only the manifests land on disk: the README and the realtime manifests of
	// another data type are not written, and nothing else from the repository is.
	ents, err := os.ReadDir(filepath.Join(dir, CatalogManifestDir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "bart.json,lm.json" {
		t.Fatalf("manifest dir = %v", names)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
		t.Fatal("README.md was unpacked; only manifests should be")
	}
	if _, err := os.Stat(filepath.Join(dir, "catalogs/sources/gtfs/realtime")); err == nil {
		t.Fatal("the realtime manifests were unpacked; only gtfs/schedule should be")
	}

	// The marker records where the tree came from and when.
	st, ok := c.readStamp()
	if !ok {
		t.Fatal("no marker file after a fetch")
	}
	if st.Source != "codeload" || st.ETag != `"abc123"` || st.Manifests != 2 || st.Fetched.IsZero() {
		t.Fatalf("stamp = %+v", st)
	}

	// A second Ensure inside CatalogMaxAge does not go near the network.
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("requests = %d after a warm Ensure, want 1", got)
	}
}

func TestCatalogFetchRetriesServerErrors(t *testing.T) {
	body := archive(t, catalogFiles())
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte("upstream is unwell"))
			return
		}
		w.Header().Set("ETag", `"abc123"`)
		w.Write(body)
	}))
	defer srv.Close()

	c := newTestCatalog(filepath.Join(t.TempDir(), "cat"), srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatalf("two 502s should be retried, got %v", err)
	}
	if got := atomic.LoadInt32(&n); got != 3 {
		t.Fatalf("requests = %d, want 3", got)
	}
	if _, err := c.Sources(); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogFetchHonoursRetryAfter(t *testing.T) {
	body := archive(t, catalogFiles())
	var n int32
	var firstAt, secondAt time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			firstAt = time.Now()
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		secondAt = time.Now()
		w.Write(body)
	}))
	defer srv.Close()

	c := newTestCatalog(filepath.Join(t.TempDir(), "cat"), srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatalf("a 429 should be retried, got %v", err)
	}
	if got := atomic.LoadInt32(&n); got != 2 {
		t.Fatalf("requests = %d, want 2", got)
	}
	if secondAt.Before(firstAt) {
		t.Fatal("the retry went out before the 429")
	}
}

func TestCatalogFetchGivesUpOnPermanentError(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		http.Error(w, "no such ref", http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestCatalog(filepath.Join(t.TempDir(), "cat"), srv.URL)
	err := c.Ensure(context.Background(), false)
	if err == nil {
		t.Fatal("a 404 should fail")
	}
	if !strings.Contains(err.Error(), "no such ref") {
		t.Fatalf("error should carry the server's words: %v", err)
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("requests = %d, want 1 (a 404 is not worth retrying)", got)
	}
}

func TestCatalogFetchBoundsRetries(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := newTestCatalog(filepath.Join(t.TempDir(), "cat"), srv.URL)
	if err := c.Ensure(context.Background(), false); err == nil {
		t.Fatal("a server that never recovers should fail")
	}
	if got := atomic.LoadInt32(&n); got != maxCatalogAttempts {
		t.Fatalf("requests = %d, want %d", got, maxCatalogAttempts)
	}
}

func TestCatalogRevalidatesWithETag(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cat")
	body := archive(t, catalogFiles())
	var n int32
	var inm []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		inm = append(inm, r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"abc123"` {
			w.Header().Set("ETag", `"abc123"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"abc123"`)
		w.Write(body)
	}))
	defer srv.Close()

	c := newTestCatalog(dir, srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	// Age the stamp past MaxAge: the next Ensure asks, and a 304 means the files
	// stay exactly as they were.
	before, err := os.ReadFile(filepath.Join(dir, CatalogManifestDir, "lm.json"))
	if err != nil {
		t.Fatal(err)
	}
	st, _ := c.readStamp()
	st.Fetched = time.Now().Add(-2 * CatalogMaxAge)
	if err := c.writeStamp(st); err != nil {
		t.Fatal(err)
	}

	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&n); got != 2 {
		t.Fatalf("requests = %d, want 2", got)
	}
	if inm[1] != `"abc123"` {
		t.Fatalf("second request sent If-None-Match %q, want the stored etag", inm[1])
	}
	after, err := os.ReadFile(filepath.Join(dir, CatalogManifestDir, "lm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a 304 changed the files on disk")
	}
	st2, _ := c.readStamp()
	if !st2.Fetched.After(st.Fetched) {
		t.Fatalf("a 304 should move Fetched forward: %v then %v", st.Fetched, st2.Fetched)
	}

	// refresh asks even when the stamp is fresh.
	if err := c.Ensure(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&n); got != 3 {
		t.Fatalf("requests = %d after refresh, want 3", got)
	}
}

func TestCatalogKeepsWorkingCopyOnOutage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cat")
	body := archive(t, catalogFiles())
	var down atomic.Bool
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write(body)
	}))
	defer srv.Close()

	c := newTestCatalog(dir, srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	down.Store(true)

	// A background revalidation that fails is not an error: the copy on disk
	// still answers, which is the whole point of having it.
	c.MaxAge = time.Nanosecond
	time.Sleep(time.Millisecond)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatalf("a failed revalidation should be survivable, got %v", err)
	}
	all, err := c.Sources()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("sources = %d after a failed revalidation, want 2", len(all))
	}

	// An explicit refresh does report the failure, since that is what was asked.
	if err := c.Ensure(context.Background(), true); err == nil {
		t.Fatal("refresh against a broken server should fail")
	}
	if _, err := c.Sources(); err != nil {
		t.Fatalf("the catalog should still be readable after a failed refresh: %v", err)
	}
}

func TestCatalogAdoptsOlderClone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mobility-database-catalogs")
	// A cache written by an older build: a git clone, no marker.
	manifests := filepath.Join(dir, CatalogManifestDir)
	if err := os.MkdirAll(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manifests, "old.json"), []byte(manifestJSON(1, "Old", "")), 0o644); err != nil {
		t.Fatal(err)
	}

	srv, hits, _ := serve(t, archive(t, catalogFiles()))
	c := newTestCatalog(dir, srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("requests = %d, want 1 (the archive is taken once)", got)
	}
	if _, ok := c.readStamp(); !ok {
		t.Fatal("an adopted clone should get a marker so later refreshes need no git")
	}
	all, err := c.Sources()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("sources = %d, want the fetched 2", len(all))
	}
}

func TestCatalogAdoptsCloneWithNoNetwork(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mobility-database-catalogs")
	manifests := filepath.Join(dir, CatalogManifestDir)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(manifests, 0o755); err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("x"), 10000)
	_ = body
	if err := os.WriteFile(filepath.Join(manifests, "old.json"), []byte(manifestJSON(1, "Old", "")), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestCatalog(dir, srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatalf("an unreachable GitHub must not break a catalog already on disk: %v", err)
	}
	all, err := c.Sources()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Provider != "Old" {
		t.Fatalf("sources = %+v, want the one already on disk", all)
	}
}

func TestCatalogRefusesEmptyArchive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cat")
	// Nothing but files outside the manifest directory.
	srv, _, _ := serve(t, archive(t, map[string]string{
		"mobility-database-catalogs-main/README.md": "no manifests here",
	}))
	c := newTestCatalog(dir, srv.URL)
	err := c.Ensure(context.Background(), false)
	if err == nil {
		t.Fatal("an archive with no manifests should fail rather than leave an empty catalog")
	}
	if _, statErr := os.Stat(filepath.Join(dir, CatalogManifestDir)); statErr == nil {
		t.Fatal("an empty archive should not replace the catalog directory")
	}
}

func TestCatalogFetchCutsOff(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		// Headers and a partial body, then the connection goes away, as a flaky
		// GitHub does.
		w.Header().Set("Content-Length", "100000")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte{0x1f, 0x8b, 0x08})
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()

	c := newTestCatalog(filepath.Join(t.TempDir(), "cat"), srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Ensure(ctx, false); err == nil {
		t.Fatal("a truncated archive should fail")
	}
	if got := atomic.LoadInt32(&n); got < 2 {
		t.Fatalf("requests = %d, want at least 2 (a broken download is retried)", got)
	}
}

func TestCatalogGivesUpWhenCancelled(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := newTestCatalog(filepath.Join(t.TempDir(), "cat"), srv.URL)
	c.RetryBase = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.Ensure(ctx, false); err == nil {
		t.Fatal("a cancelled fetch should fail")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the backoff ignored the deadline: %v", elapsed)
	}
}

func TestManifestName(t *testing.T) {
	cases := []struct {
		entry string
		want  string
		ok    bool
	}{
		{"mobility-database-catalogs-main/catalogs/sources/gtfs/schedule/29.json", "29.json", true},
		{"mobility-database-catalogs-main/catalogs/sources/gtfs/realtime/29.json", "", false},
		{"mobility-database-catalogs-main/README.md", "", false},
		{"mobility-database-catalogs-main/catalogs/sources/gtfs/schedule/notes.txt", "", false},
		{"mobility-database-catalogs-main/catalogs/sources/gtfs/schedule/", "", false},
		{"mobility-database-catalogs-main/catalogs/sources/gtfs/schedule/../../../../etc/passwd.json", "", false},
		{"../evil.json", "", false},
		{"/etc/passwd.json", "", false},
		{"", "", false},
		{".", "", false},
		{"29.json", "", false}, // no top directory: not this archive's shape
	}
	for _, tc := range cases {
		got, ok := manifestName(tc.entry)
		if ok != tc.ok || got != tc.want {
			t.Errorf("manifestName(%q) = %q, %v; want %q, %v", tc.entry, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBackoffAndJitter(t *testing.T) {
	base := 100 * time.Millisecond
	if d := backoff(1, base); d != base {
		t.Fatalf("backoff(1) = %v, want %v", d, base)
	}
	if d := backoff(2, base); d != 2*base {
		t.Fatalf("backoff(2) = %v, want %v", d, 2*base)
	}
	if d := backoff(20, base); d != maxRetryWait {
		t.Fatalf("backoff(20) = %v, want the cap %v", d, maxRetryWait)
	}
	for i := 0; i < 50; i++ {
		if d := jitter(base); d < base/2 || d > base {
			t.Fatalf("jitter(%v) = %v, want it within half..full", base, d)
		}
	}
}

func TestRetryAfterParsesBothForms(t *testing.T) {
	resp := &http.Response{Header: http.Header{}}
	if _, ok := retryAfter(resp); ok {
		t.Fatal("an absent Retry-After should not be reported")
	}
	resp.Header.Set("Retry-After", "7")
	if d, ok := retryAfter(resp); !ok || d != 7*time.Second {
		t.Fatalf("seconds: %v %v", d, ok)
	}
	resp.Header.Set("Retry-After", time.Now().Add(5*time.Second).UTC().Format(http.TimeFormat))
	if d, ok := retryAfter(resp); !ok || d <= 0 || d > 6*time.Second {
		t.Fatalf("http date: %v %v", d, ok)
	}
	resp.Header.Set("Retry-After", "later please")
	if _, ok := retryAfter(resp); ok {
		t.Fatal("garbage should be ignored, not turned into a wait")
	}
}

func TestCatalogStampSurvivesBadJSON(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cat")
	if err := os.MkdirAll(filepath.Join(dir, CatalogManifestDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, catalogMarker), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, CatalogManifestDir, "a.json"),
		[]byte(manifestJSON(1, "A", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, hits, _ := serve(t, archive(t, catalogFiles()))
	c := newTestCatalog(dir, srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	// An unreadable marker means "no stamp": the tree is adopted, not discarded.
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	if _, ok := c.readStamp(); !ok {
		t.Fatal("the marker should be rewritten after a fetch")
	}
}

func TestCatalogFetchWritesNoOtherFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cat")
	srv, _, _ := serve(t, archive(t, catalogFiles()))
	c := newTestCatalog(dir, srv.URL)
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	var found []string
	err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			found = append(found, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		catalogMarker: true,
		filepath.Join(CatalogManifestDir, "lm.json"):   true,
		filepath.Join(CatalogManifestDir, "bart.json"): true,
	}
	for _, f := range found {
		if !want[f] {
			t.Errorf("unexpected file %s", f)
		}
		delete(want, f)
	}
	for f := range want {
		t.Errorf("missing file %s", f)
	}
	// The temp directory used for the swap is gone.
	if ents, _ := os.ReadDir(filepath.Dir(dir)); len(ents) != 1 {
		t.Errorf("left something beside the catalog: %v", ents)
	}
}

func TestCatalogStampRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := NewCatalog(dir)
	st := catalogStamp{Source: "codeload", Ref: CatalogRef, ETag: `"e"`, Fetched: time.Now().Truncate(time.Second), Manifests: 2650}
	if err := c.writeStamp(st); err != nil {
		t.Fatal(err)
	}
	got, ok := c.readStamp()
	if !ok {
		t.Fatal("no stamp")
	}
	if got.Source != st.Source || got.ETag != st.ETag || got.Manifests != st.Manifests || !got.Fetched.Equal(st.Fetched) {
		b, _ := json.Marshal(got)
		t.Fatalf("round trip = %s", b)
	}
}
