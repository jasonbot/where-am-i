package where

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jasonbot/where-am-i/internal/overture"
)

// A theme archive that the release no longer publishes must say so in a way
// that names the theme and the release: the bare URL in the fetcher's error is
// not enough to know what to pin, warm or report.
func TestOpenArchiveNamesReleaseAndThemeOnGone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2026-12-16.0/divisions/catalog.json":
			w.Write([]byte(`{"links":[{"rel":"pmtiles","href":"http://` + r.Host + `/tiles/divisions.pmtiles"}]}`))
		case "/tiles/divisions.pmtiles":
			w.WriteHeader(http.StatusGone)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cat := &overture.Catalog{Client: srv.Client(), Base: srv.URL, Release: "2026-12-16.0", CacheDir: t.TempDir()}
	f := overture.NewFetcher(overture.FetchOptions{Client: srv.Client()})

	_, _, _, err := OpenArchive(cat, f, "divisions")
	if err == nil {
		t.Fatal("OpenArchive succeeded on a gone archive")
	}
	for _, want := range []string{"divisions", "2026-12-16.0", "410"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// The document goes on naming the old archive after it moves, so an archive
// that is gone is resolved a second time before the run fails. The second
// document names the live object, and the run gets as far as opening it.
func TestOpenArchiveReResolvesWhenTheArchiveMoved(t *testing.T) {
	var docs, v2 int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2026-12-16.0/divisions/catalog.json":
			// The first document is the stale one; every one after it has the
			// archive's new home.
			name := "divisions.pmtiles"
			if atomic.AddInt64(&docs, 1) > 1 {
				name = "divisions-v2.pmtiles"
			}
			w.Write([]byte(`{"links":[{"rel":"pmtiles","href":"http://` + r.Host + `/tiles/` + name + `"}]}`))
		case "/tiles/divisions.pmtiles":
			w.WriteHeader(http.StatusGone)
		case "/tiles/divisions-v2.pmtiles":
			atomic.AddInt64(&v2, 1)
			// Not a real PMTiles archive: OpenArchive gets as far as opening it,
			// which is all this test needs to see the retry happen.
			w.Header().Set("Content-Length", "24")
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusPartialContent)
				w.Write([]byte{0})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cat := &overture.Catalog{Client: srv.Client(), Base: srv.URL, Release: "2026-12-16.0", CacheDir: t.TempDir()}
	f := overture.NewFetcher(overture.FetchOptions{Client: srv.Client()})

	_, _, arc, err := OpenArchive(cat, f, "divisions")
	if atomic.LoadInt64(&v2) == 0 {
		t.Fatalf("the moved archive was never tried; err = %v", err)
	}
	if !strings.HasSuffix(arc.URL, "/tiles/divisions-v2.pmtiles") {
		t.Fatalf("resolved archive = %s, want the v2 object", arc.URL)
	}
	// The v2 bytes are not a PMTiles header, so opening still fails, but with
	// the theme and release in the message.
	if err == nil {
		t.Fatal("OpenArchive accepted a garbage archive")
	}
	for _, want := range []string{"divisions", "2026-12-16.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// The document names an archive that has gone and keeps naming it after the
// refresh, because the host behind it has withdrawn the object for good. The
// archive is then tried where the tiles base keeps it: /tiles/<release>/
// <theme>.pmtiles. The bytes are not a PMTiles archive, so opening still fails,
// but the derived URL is the one that was read.
func TestOpenArchiveFallsBackToTheTilesBase(t *testing.T) {
	var fallbackHits int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2026-12-16.0/divisions/catalog.json":
			w.Write([]byte(`{"links":[{"rel":"pmtiles","href":"http://` + r.Host + `/tiles/divisions.pmtiles"}]}`))
		case "/tiles/2026-12-16.0/divisions.pmtiles":
			atomic.AddInt64(&fallbackHits, 1)
			w.Header().Set("Content-Length", "24")
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusPartialContent)
				w.Write([]byte{0})
			}
		default:
			w.WriteHeader(http.StatusGone)
		}
	}))
	defer srv.Close()
	// The tiles base is set on purpose, which is what asks for the layout.
	cat := &overture.Catalog{Client: srv.Client(), Base: srv.URL, Tiles: srv.URL,
		Release: "2026-12-16.0", CacheDir: t.TempDir(), Logf: func(string, ...any) {}}
	f := overture.NewFetcher(overture.FetchOptions{Client: srv.Client()})

	_, _, arc, err := OpenArchive(cat, f, "divisions")
	if atomic.LoadInt64(&fallbackHits) == 0 {
		t.Fatalf("the derived archive was never tried; err = %v", err)
	}
	if !strings.HasSuffix(arc.URL, "/tiles/2026-12-16.0/divisions.pmtiles") {
		t.Fatalf("resolved archive = %s, want the derived location", arc.URL)
	}
	if err == nil {
		t.Fatal("OpenArchive accepted a garbage archive")
	}
}
