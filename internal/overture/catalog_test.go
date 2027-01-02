package overture

import (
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

// stac is a stand-in for stac.overturemaps.org: it answers the root catalog and
// counts the requests for each path.
type stac struct {
	srv  *httptest.Server
	hits map[string]*int64
}

func newSTAC(t *testing.T, routes map[string]string) *stac {
	t.Helper()
	s := &stac{hits: map[string]*int64{}}
	for p := range routes {
		var n int64
		s.hits[p] = &n
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n, ok := s.hits[r.URL.Path]; ok {
			atomic.AddInt64(n, 1)
		}
		body, ok := routes[r.URL.Path]
		switch {
		case ok && strings.HasPrefix(body, "!gone"):
			w.WriteHeader(http.StatusGone)
		case ok:
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stac) count(path string) int64 {
	if n, ok := s.hits[path]; ok {
		return atomic.LoadInt64(n)
	}
	return 0
}

func rootDoc(latest string, children ...string) string {
	var b strings.Builder
	b.WriteString(`{"latest":"` + latest + `","links":[{"rel":"root","href":"https://x/catalog.json"}`)
	for _, c := range children {
		b.WriteString(`,{"rel":"child","href":"https://x/` + c + `/catalog.json","title":"` + c + ` Overture Release"}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

func releaseDoc(id string) string {
	return `{"type":"Catalog","id":"` + id + `","links":[{"rel":"root","href":"https://x/catalog.json"}]}`
}

func themeDoc(href string) string {
	return `{"type":"Catalog","links":[{"rel":"pmtiles","href":"` + href + `","type":"application/vnd.pmtiles"}]}`
}

func testCatalog(t *testing.T, s *stac, release string) *Catalog {
	t.Helper()
	return &Catalog{
		Client:   s.srv.Client(),
		Base:     s.srv.URL,
		Release:  release,
		CacheDir: t.TempDir(),
		Logf:     func(string, ...any) {},
	}
}

// A latest release whose documents are gone must not pin the run: the older
// release the catalog still lists is the answer.
func TestLatestWalksToAReleaseThatAnswers(t *testing.T) {
	s := newSTAC(t, map[string]string{
		"/catalog.json":              rootDoc("2026-12-16.0", "2026-12-16.0", "2026-11-18.0"),
		"/2026-12-16.0/catalog.json": "!gone",
		"/2026-11-18.0/catalog.json": releaseDoc("2026-11-18.0"),
	})
	cat := testCatalog(t, s, "")

	rel, err := cat.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if rel != "2026-11-18.0" {
		t.Fatalf("Latest = %q, want 2026-11-18.0", rel)
	}
	// Newest first means the dead release is asked about exactly once and the
	// live one right after it.
	if got := s.count("/2026-12-16.0/catalog.json"); got != 1 {
		t.Errorf("asked the dead release %d times, want 1", got)
	}
}

func TestLatestPrefersTheNewestRelease(t *testing.T) {
	s := newSTAC(t, map[string]string{
		"/catalog.json":              rootDoc("2026-12-16.0", "2026-11-18.0", "2026-12-16.0"),
		"/2026-12-16.0/catalog.json": releaseDoc("2026-12-16.0"),
		"/2026-11-18.0/catalog.json": releaseDoc("2026-11-18.0"),
	})
	cat := testCatalog(t, s, "")
	rel, err := cat.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if rel != "2026-12-16.0" {
		t.Fatalf("Latest = %q, want 2026-12-16.0", rel)
	}
	if got := s.count("/2026-11-18.0/catalog.json"); got != 0 {
		t.Errorf("looked at the older release %d times while the newest answered", got)
	}
}

// A pin is a pin: it is returned without checking, so a pinned run either uses
// that release or fails out loud. It never quietly becomes another release.
func TestPinnedReleaseIsNotWalked(t *testing.T) {
	s := newSTAC(t, map[string]string{
		"/catalog.json":              rootDoc("2026-12-16.0", "2026-11-18.0"),
		"/2026-12-16.0/catalog.json": "!gone",
		"/2026-11-18.0/catalog.json": releaseDoc("2026-11-18.0"),
	})
	cat := testCatalog(t, s, "2026-12-16.0")
	rel, err := cat.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if rel != "2026-12-16.0" {
		t.Fatalf("pinned Latest = %q, want 2026-12-16.0", rel)
	}
	if got := s.count("/catalog.json"); got != 0 {
		t.Errorf("a pinned catalog fetched the root document %d times", got)
	}
}

// A host can 410 every document it publishes while the objects under them
// still serve. That is not a reason to refuse the newest release: the walk has
// nothing better to offer, and the item fetch reports what is really gone.
func TestEveryReleaseGoneStillTriesTheNewest(t *testing.T) {
	s := newSTAC(t, map[string]string{
		"/catalog.json":              rootDoc("2026-12-16.0", "2026-11-18.0"),
		"/2026-12-16.0/catalog.json": "!gone",
		"/2026-11-18.0/catalog.json": "!gone",
		"/item.json":                 `{"id":"00000","bbox":[0,0,1,1],"assets":{"aws":{"href":"https://s3/part.parquet"}}}`,
	})
	cat := testCatalog(t, s, "")
	rel, err := cat.Latest()
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if rel != "2026-12-16.0" {
		t.Fatalf("Latest = %q, want the newest release", rel)
	}
	// Lay the collection down the way a warm run would have it.
	col := `{"links":[{"rel":"item","href":"` + s.srv.URL + `/item.json"}]}`
	path := filepath.Join(cat.CacheDir, strings.NewReplacer("/", "_", ":", "_").Replace(
		s.srv.URL+"/2026-12-16.0/places/place/collection.json"))
	if err := os.WriteFile(path, []byte(col), 0o644); err != nil {
		t.Fatal(err)
	}
	items, err := cat.Items("places", "place")
	if err != nil {
		t.Fatalf("Items: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items", len(items))
	}
	// Both releases were asked about, newest first, before giving up on the
	// documents and using the newest release anyway.
	if s.count("/2026-12-16.0/catalog.json") != 1 || s.count("/2026-11-18.0/catalog.json") != 1 {
		t.Errorf("walked %d/%d times", s.count("/2026-12-16.0/catalog.json"), s.count("/2026-11-18.0/catalog.json"))
	}
}

// A document that answered once and is 410 now is still the right answer from
// disk; without this the whole catalog goes dark when the host withdraws a
// document it has not changed.
func TestGoneDocumentServedFromDisk(t *testing.T) {
	var gone atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/2026-12-16.0/places/place/collection.json":
			if gone.Load() {
				w.WriteHeader(http.StatusGone)
				return
			}
			w.Write([]byte(`{"links":[{"rel":"item","href":"http://` + r.Host + `/item.json"}]}`))
		case r.URL.Path == "/item.json":
			w.Write([]byte(`{"id":"00000","bbox":[0,0,1,1],"assets":{"aws":{"href":"https://s3/part.parquet"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cat := &Catalog{Client: srv.Client(), Base: srv.URL, Release: "2026-12-16.0", CacheDir: t.TempDir(),
		Logf: func(string, ...any) {}}

	items, err := cat.Items("places", "place")
	if err != nil {
		t.Fatalf("Items: %v", err)
	}
	if len(items) != 1 || items[0].URL != "https://s3/part.parquet" {
		t.Fatalf("item = %+v", items)
	}

	gone.Store(true)
	items, err = cat.Items("places", "place")
	if err != nil {
		t.Fatalf("Items with the document gone: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("cached document gave %d items, want 1", len(items))
	}
}

// A gone document that was never cached is an error, not an empty answer.
func TestGoneDocumentWithoutACopyIsAnError(t *testing.T) {
	s := newSTAC(t, map[string]string{"/2026-12-16.0/places/place/collection.json": "!gone"})
	cat := &Catalog{Client: s.srv.Client(), Base: s.srv.URL, Release: "2026-12-16.0", CacheDir: t.TempDir()}
	_, err := cat.Items("places", "place")
	if err == nil {
		t.Fatal("Items succeeded on a 410 with nothing cached")
	}
	if !strings.Contains(err.Error(), "410") {
		t.Errorf("error %q does not say 410", err)
	}
}

// The theme document names the archive, so it is not immutable: once it ages
// out it is read again and a moved archive is picked up.
func TestThemeArchiveRefreshesAfterTTL(t *testing.T) {
	var href atomic.Value
	href.Store("https://tiles/2026-12-16.0/divisions.pmtiles")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2026-12-16.0/divisions/catalog.json" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(themeDoc(href.Load().(string))))
	}))
	defer srv.Close()
	cfg := time.Now()
	cat := &Catalog{Client: srv.Client(), Base: srv.URL, Release: "2026-12-16.0", CacheDir: t.TempDir(),
		now: func() time.Time { return cfg }}

	arc, err := cat.ThemeArchive("divisions")
	if err != nil {
		t.Fatalf("ThemeArchive: %v", err)
	}
	if arc.URL != "https://tiles/2026-12-16.0/divisions.pmtiles" || arc.Release != "2026-12-16.0" || arc.Theme != "divisions" {
		t.Fatalf("archive = %+v", arc)
	}

	href.Store("https://tiles/2026-12-16.0/divisions-v2.pmtiles")
	arc, err = cat.ThemeArchive("divisions")
	if err != nil {
		t.Fatalf("ThemeArchive inside the TTL: %v", err)
	}
	if arc.URL != "https://tiles/2026-12-16.0/divisions.pmtiles" {
		t.Fatalf("inside the TTL the archive moved anyway: %s", arc.URL)
	}

	cfg = cfg.Add(themeDocTTL + time.Minute)
	arc, err = cat.ThemeArchive("divisions")
	if err != nil {
		t.Fatalf("ThemeArchive after the TTL: %v", err)
	}
	if arc.URL != "https://tiles/2026-12-16.0/divisions-v2.pmtiles" {
		t.Fatalf("after the TTL the archive is still %s", arc.URL)
	}
}

// A moved archive is picked up by an explicit refresh, ahead of the TTL.
func TestRefreshRewritesTheThemeDocument(t *testing.T) {
	var href atomic.Value
	href.Store("https://tiles/a.pmtiles")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2026-12-16.0/divisions/catalog.json" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(themeDoc(href.Load().(string))))
	}))
	defer srv.Close()
	cat := &Catalog{Client: srv.Client(), Base: srv.URL, Release: "2026-12-16.0", CacheDir: t.TempDir(),
		Logf: func(string, ...any) {}}

	if _, err := cat.ThemeArchive("divisions"); err != nil {
		t.Fatalf("ThemeArchive: %v", err)
	}
	href.Store("https://tiles/b.pmtiles")
	if err := cat.Refresh("divisions"); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	arc, err := cat.ThemeArchive("divisions")
	if err != nil {
		t.Fatalf("ThemeArchive after Refresh: %v", err)
	}
	if arc.URL != "https://tiles/b.pmtiles" {
		t.Fatalf("archive = %s, want the moved one", arc.URL)
	}
	// The refreshed document is on disk, not just in memory.
	disk, err := os.ReadFile(cat.docPath(cat.Base + cat.themeDocPath("2026-12-16.0", "divisions")))
	if err != nil {
		t.Fatalf("read the cached document: %v", err)
	}
	if !strings.Contains(string(disk), "b.pmtiles") {
		t.Fatalf("cached document = %s, want the refreshed one", disk)
	}
}

// A refresh that fails must not cost the run the document it already had: a
// host that has withdrawn everything is exactly when the copy matters.
func TestFailedRefreshKeepsTheCachedDocument(t *testing.T) {
	var gone atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gone.Load() {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Write([]byte(themeDoc("https://tiles/a.pmtiles")))
	}))
	defer srv.Close()
	cat := &Catalog{Client: srv.Client(), Base: srv.URL, Release: "2026-12-16.0", CacheDir: t.TempDir(),
		Logf: func(string, ...any) {}}

	if _, err := cat.ThemeArchive("divisions"); err != nil {
		t.Fatalf("ThemeArchive: %v", err)
	}
	gone.Store(true)
	if err := cat.Refresh("divisions"); err == nil {
		t.Fatal("Refresh succeeded with the host answering 410")
	}
	arc, err := cat.ThemeArchive("divisions")
	if err != nil {
		t.Fatalf("ThemeArchive after a failed Refresh: %v", err)
	}
	if arc.URL != "https://tiles/a.pmtiles" {
		t.Fatalf("archive = %s, want the cached document", arc.URL)
	}
}

// The fallback is not silent: a skipped release and a document served from disk
// each say so.
func TestFallbacksAreReported(t *testing.T) {
	var lines []string
	s := newSTAC(t, map[string]string{
		"/catalog.json":              rootDoc("2026-12-16.0", "2026-11-18.0"),
		"/2026-12-16.0/catalog.json": "!gone",
		"/2026-11-18.0/catalog.json": releaseDoc("2026-11-18.0"),
	})
	cat := testCatalog(t, s, "")
	cat.Logf = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }

	if _, err := cat.Latest(); err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "2026-12-16.0") || !strings.Contains(lines[0], "2026-11-18.0") {
		t.Fatalf("notes = %q, want one line naming both releases", lines)
	}
}

func TestReleaseFromHref(t *testing.T) {
	cases := map[string]string{
		"https://stac.overturemaps.org/2026-12-16.0/catalog.json": "2026-12-16.0",
		"https://stac.overturemaps.org/2026-12-16.0/":             "2026-12-16.0",
		"2026-11-18.0/catalog.json":                               "2026-11-18.0",
		"https://stac.overturemaps.org/catalog.json":              "",
		"": "",
	}
	for href, want := range cases {
		if got := releaseFromHref(href); got != want {
			t.Errorf("releaseFromHref(%q) = %q, want %q", href, got, want)
		}
	}
}

// stac.overturemaps.org answers 410 to everything, and the mirror serves the
// same catalog. The query must go through the mirror, and the item hrefs the
// mirrored collection names absolutely on the dead host must be rewritten onto
// the base that answered, or the walk dies one document later.
func TestMirrorAnswersWhenTheBaseIsGone(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer dead.Close()

	var itemHits int64
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			w.Write([]byte(rootDoc("2026-12-16.0", "2026-12-16.0")))
		case "/2026-12-16.0/catalog.json":
			w.Write([]byte(releaseDoc("2026-12-16.0")))
		case "/2026-12-16.0/places/place/collection.json":
			// The copy keeps the absolute hrefs of the host it copied.
			w.Write([]byte(`{"links":[{"rel":"item","href":"` + DefaultBase + `/2026-12-16.0/places/place/00000.json"}]}`))
		case "/2026-12-16.0/places/place/00000.json":
			atomic.AddInt64(&itemHits, 1)
			w.Write([]byte(`{"id":"p0","bbox":[-1,-1,1,1],"assets":{"aws":{"href":"https://s3.example/p0.parquet"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer live.Close()

	cat := &Catalog{Client: live.Client(), Base: dead.URL, Mirrors: []string{live.URL},
		Release: "2026-12-16.0", CacheDir: t.TempDir(), Logf: func(string, ...any) {}}
	items, err := cat.Items("places", "place")
	if err != nil {
		t.Fatalf("Items through the mirror: %v", err)
	}
	if len(items) != 1 || items[0].URL != "https://s3.example/p0.parquet" {
		t.Fatalf("items = %+v", items)
	}
	if atomic.LoadInt64(&itemHits) != 1 {
		t.Fatalf("the item was fetched %d times, want 1: the href was not rewritten onto the mirror", itemHits)
	}
}

// A theme document still names tiles.overturemaps.org, which serves 410. The
// archive's real home is under the tiles base, and that is what is handed back.
func TestThemeArchiveResolvesTheDeadTilesHost(t *testing.T) {
	s := newSTAC(t, map[string]string{
		"/2026-12-16.0/divisions/catalog.json": themeDoc(tilesHost + "/2026-12-16.0/divisions.pmtiles"),
	})
	cat := testCatalog(t, s, "2026-12-16.0")

	arc, err := cat.ThemeArchive("divisions")
	if err != nil {
		t.Fatalf("ThemeArchive: %v", err)
	}
	want := DefaultTilesBase + "/tiles/2026-12-16.0/divisions.pmtiles"
	if arc.URL != want {
		t.Fatalf("archive = %s, want %s", arc.URL, want)
	}
	// The document and the derived location agree, so there is one candidate.
	if got := arc.Candidates(); len(got) != 1 || got[0] != want {
		t.Fatalf("candidates = %v, want just %s", got, want)
	}
}

// An href on a host we do not know is left alone and has nothing derived behind
// it: a wrong second URL would only turn one error into two.
func TestUnknownArchiveHostGetsNoFallback(t *testing.T) {
	s := newSTAC(t, map[string]string{
		"/2026-12-16.0/divisions/catalog.json": themeDoc("https://example.invalid/a.pmtiles"),
	})
	cat := testCatalog(t, s, "2026-12-16.0")

	arc, err := cat.ThemeArchive("divisions")
	if err != nil {
		t.Fatalf("ThemeArchive: %v", err)
	}
	if arc.URL != "https://example.invalid/a.pmtiles" || arc.Fallback != "" {
		t.Fatalf("archive = %+v, want the href as written and no fallback", arc)
	}
}
