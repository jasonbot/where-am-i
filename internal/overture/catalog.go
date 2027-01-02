package overture

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// DefaultBase is Overture's STAC catalog.
const DefaultBase = "https://stac.overturemaps.org"

// MirrorBase is the bucket that holds what the STAC host no longer serves: the
// same catalog under /stac and every PMTiles archive under /tiles/<release>/.
// stac.overturemaps.org and tiles.overturemaps.org answer 410 for every
// release-scoped path, so this is where a document that has moved points.
const MirrorBase = "https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com"

// MirrorCatalog is MirrorBase's copy of the STAC catalog.
const MirrorCatalog = MirrorBase + "/stac"

// DefaultTilesBase is where PMTiles archives are read from: the archives are at
// <tiles base>/tiles/<release>/<theme>.pmtiles under it.
const DefaultTilesBase = MirrorBase

// tilesHost is the host Overture's theme documents name for their archives. It
// serves 410; the same object is under DefaultTilesBase.
const tilesHost = "https://tiles.overturemaps.org"

// themeDocTTL is how long the document that names a theme's PMTiles archive is
// trusted. Unlike a collection or item document it is not immutable: a release
// can move or withdraw its archives without changing the release id, so this
// one is fetched again rather than kept forever.
const themeDocTTL = 24 * time.Hour

// Catalog answers "which parquet files hold this theme and type?" and pins the
// release so results stay reproducible.
type Catalog struct {
	Client   *http.Client
	Base     string   // "" means DefaultBase
	Mirrors  []string // catalog bases tried, in order, when Base does not answer
	Tiles    string   // PMTiles base; "" means DefaultTilesBase
	Release  string   // "" means track latest; set means pin it hard
	CacheDir string   // immutable catalog documents are cached here
	now      func() time.Time

	// Logf receives one line when a release is skipped, a document is served
	// from disk against a 410, or an archive is re-resolved. Nil writes to
	// stderr, which is safe over MCP: stdout carries JSON-RPC only.
	Logf func(format string, args ...any)

	mu       sync.Mutex
	resolved string          // release the walk settled on, for the life of the process
	noted    map[string]bool // fallbacks already reported, so none repeats
}

// Item is one GeoParquet part of a theme/type.
type Item struct {
	Theme   string   `json:"-"`
	Type    string   `json:"-"`
	ID      string   `json:"id"`
	URL     string   `json:"-"`
	BBox    geo.Rect `json:"-"`
	Country string   `json:"-"`
}

// Archive is one theme's PMTiles archive, and the release that publishes it.
//
// URL is the href the theme document names, rewritten onto the bases in use.
// Fallback is where the archive lives when that href has gone: archives follow
// the layout <tiles base>/tiles/<release>/<theme>.pmtiles, so a document that
// was copied from another host can still be turned into a live URL.
type Archive struct {
	Theme    string
	Release  string
	URL      string
	Fallback string
}

// Candidates lists the URLs to try for this archive, the document's href first,
// then the derived location. Duplicates are dropped.
func (a Archive) Candidates() []string {
	var out []string
	for _, u := range []string{a.URL, a.Fallback} {
		if u == "" || (len(out) > 0 && out[0] == u) {
			continue
		}
		out = append(out, u)
	}
	return out
}

type catalogDoc struct {
	Latest string           `json:"latest"`
	Links  []catalogLinkOut `json:"links"`
}

type catalogLinkOut struct {
	Rel   string `json:"rel"`
	Href  string `json:"href"`
	Title string `json:"title"`
}

type collectionDoc struct {
	ID    string
	Links []catalogLinkOut `json:"links"`
}

type itemDoc struct {
	ID     string `json:"id"`
	BBox   []float64
	Assets map[string]struct{ Href string } `json:"assets"`
	Props  map[string]any                   `json:"properties"`
}

func (c *Catalog) base() string {
	if c.Base == "" {
		return DefaultBase
	}
	return c.Base
}

// bases lists the catalog hosts to try, in order: Base, then the mirrors.
func (c *Catalog) bases() []string {
	out := []string{c.base()}
	for _, m := range c.Mirrors {
		m = strings.TrimSuffix(strings.TrimSpace(m), "/")
		if m == "" || m == out[0] {
			continue
		}
		dup := false
		for _, seen := range out {
			if seen == m {
				dup = true
			}
		}
		if !dup {
			out = append(out, m)
		}
	}
	return out
}

// tilesBase is where the PMTiles archives are read from.
func (c *Catalog) tilesBase() string {
	if c.Tiles == "" {
		return DefaultTilesBase
	}
	return strings.TrimSuffix(c.Tiles, "/")
}

func (c *Catalog) client() *http.Client {
	if c.Client == nil {
		return &http.Client{Timeout: 30 * time.Second}
	}
	return c.Client
}

// Latest returns the newest release id, dated-document style ("2026-12-16.0").
//
// The root catalog's "latest" is not taken on trust: Overture has advertised a
// latest release whose own documents were withdrawn (HTTP 410) while the older
// release still answered, and the root document is not updated in step. So the
// release document is fetched, and if it is gone the other releases the catalog
// lists are tried newest first. A pinned release is returned as-is, because a
// pin that silently moved would defeat its purpose.
func (c *Catalog) Latest() (string, error) {
	if c.Release != "" {
		return c.Release, nil
	}
	if rel := c.settled(); rel != "" {
		return rel, nil
	}
	root, err := c.root()
	if err != nil {
		return "", err
	}
	latest := root.Latest
	if latest == "" {
		for _, l := range root.Links {
			if b, ok := strings.CutSuffix(l.Title, " Overture Release"); ok {
				latest = b
			}
		}
	}
	if latest == "" {
		return "", fmt.Errorf("overture: catalog has no latest release")
	}
	if c.hasRelease(latest) {
		return c.settle(latest), nil
	}
	for _, rel := range releaseOrder(latest, root.Links) {
		if rel == latest {
			continue
		}
		if c.hasRelease(rel) {
			c.note("release %s is gone, using %s", latest, rel)
			return c.settle(rel), nil
		}
	}
	// No release document answers. That says nothing about the data: the host
	// has 410'd every document it publishes while the objects under it still
	// served, so the newest release is still the one to try and the item or
	// archive fetch is what reports the truth.
	return c.settle(latest), nil
}

// note reports a fallback: silently using another release, or a copy on disk,
// would hide why the data is what it is.
func (c *Catalog) note(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
		return
	}
	fmt.Fprintf(os.Stderr, "overture: "+format+"\n", args...)
}

// noteOnce reports a fallback the first time it is seen and never again: every
// query walks the same bases, and a line per query would bury the result.
func (c *Catalog) noteOnce(key, format string, args ...any) {
	c.mu.Lock()
	if c.noted == nil {
		c.noted = map[string]bool{}
	}
	seen := c.noted[key]
	c.noted[key] = true
	c.mu.Unlock()
	if !seen {
		c.note(format, args...)
	}
}

// settled and settle remember the release the walk picked: every query asks
// again, and a walk that visits three releases must not be paid for per query.
func (c *Catalog) settled() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolved
}

func (c *Catalog) settle(rel string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolved = rel
	return rel
}

// root fetches the catalog's root document.
func (c *Catalog) root() (catalogDoc, error) {
	body, _, err := c.doc("/catalog.json", time.Hour)
	if err != nil {
		return catalogDoc{}, err
	}
	var doc catalogDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return catalogDoc{}, err
	}
	return doc, nil
}

// hasRelease reports whether a release's own document still answers, or is
// still on disk from when it did.
func (c *Catalog) hasRelease(rel string) bool {
	_, _, err := c.doc(fmt.Sprintf("/%s/catalog.json", rel), 0)
	return err == nil
}

// doc fetches a catalog document by its path inside the catalog, e.g.
// "/2026-12-16.0/divisions/catalog.json", and returns the body together with
// the base that answered. Base is tried first and each mirror after it: a host
// that has moved its catalog leaves the documents 410 while the objects they
// name are served elsewhere, so one base refusing is not the end of the query.
//
// Hrefs inside the body are not rewritten here; callers pass the answering base
// to resolve.
func (c *Catalog) doc(relpath string, ttl time.Duration) ([]byte, string, error) {
	var firstErr error
	bases := c.bases()
	for i, b := range bases {
		body, err := c.get(b+relpath, ttl)
		if err == nil {
			if i > 0 {
				c.noteOnce("mirror:"+b, "catalog %s did not answer, using %s", bases[0], b)
			}
			return body, b, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("overture: no catalog base to ask for %s", relpath)
	}
	return nil, "", firstErr
}

// resolve rewrites an href a document names onto the bases in use. Documents are
// published with absolute hrefs, and the copy on the mirror keeps them: a
// divided catalog still points at stac.overturemaps.org, and every theme
// document still points at tiles.overturemaps.org, both of which answer 410.
// Anything else is left exactly as the document wrote it.
func (c *Catalog) resolve(href, base string) string {
	if rest, ok := cutHost(href, DefaultBase); ok {
		return base + rest
	}
	if rest, ok := cutHost(href, tilesHost); ok {
		return c.tilesBase() + "/tiles" + rest
	}
	return href
}

// cutHost splits "https://host/path" into "/path" when host matches.
func cutHost(href, host string) (string, bool) {
	if !strings.HasPrefix(href, host) {
		return "", false
	}
	rest := href[len(host):]
	if rest != "" && rest[0] != '/' {
		return "", false
	}
	return rest, true
}

// archiveURL is where a theme's archive lives under the tiles base, following
// the layout <tiles base>/tiles/<release>/<theme>.pmtiles.
func (c *Catalog) archiveURL(rel, theme string) string {
	return fmt.Sprintf("%s/tiles/%s/%s.pmtiles", c.tilesBase(), rel, theme)
}

// onOvertureHost reports whether an archive URL is one of Overture's own, where
// archiveURL means something. A host we do not know has no /tiles layout to
// derive, so a fallback there would only be a wrong URL, unless -tiles named the
// base and so asked for the layout.
func onOvertureHost(url string) bool {
	for _, h := range []string{DefaultTilesBase, MirrorBase, MirrorCatalog, tilesHost, DefaultBase} {
		if _, ok := cutHost(url, h); ok {
			return true
		}
	}
	return false
}

// releaseOrder lists the release ids a root document links, newest first, with
// the named latest release kept at the front.
func releaseOrder(latest string, links []catalogLinkOut) []string {
	seen := map[string]bool{latest: true}
	out := []string{latest}
	for _, l := range links {
		if l.Rel != "child" {
			continue
		}
		rel := releaseFromHref(l.Href)
		if rel == "" {
			rel = strings.TrimSuffix(strings.TrimSpace(l.Title), " Overture Release")
		}
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	rest := out[1:]
	sort.Sort(sort.Reverse(sort.StringSlice(rest)))
	ordered := make([]string, 0, len(out))
	ordered = append(ordered, out[0])
	return append(ordered, rest...)
}

// releaseFromHref pulls "2026-12-16.0" out of
// "https://stac.overturemaps.org/2026-12-16.0/catalog.json".
func releaseFromHref(href string) string {
	h := strings.TrimSuffix(href, "/")
	h = strings.TrimSuffix(h, "/catalog.json")
	if i := strings.LastIndex(h, "/"); i >= 0 {
		h = h[i+1:]
	}
	if h == "" || h == "catalog.json" || !strings.Contains(h, ".") {
		return ""
	}
	if h[0] < '0' || h[0] > '9' {
		return ""
	}
	return h
}

// Items lists the parquet files for a theme/type in the pinned release.
func (c *Catalog) Items(theme, typ string) ([]Item, error) {
	rel, err := c.Latest()
	if err != nil {
		return nil, err
	}
	body, base, err := c.doc(fmt.Sprintf("/%s/%s/%s/collection.json", rel, theme, typ), 0)
	if err != nil {
		return nil, fmt.Errorf("overture: release %s: %s/%s: %w", rel, theme, typ, err)
	}
	var col collectionDoc
	if err := json.Unmarshal(body, &col); err != nil {
		return nil, err
	}
	var out []Item
	for _, l := range col.Links {
		if l.Rel != "item" {
			continue
		}
		ib, err := c.get(c.resolve(l.Href, base), 0)
		if err != nil {
			return nil, fmt.Errorf("overture: release %s: %s/%s: %w", rel, theme, typ, err)
		}
		var it itemDoc
		if err := json.Unmarshal(ib, &it); err != nil {
			return nil, err
		}
		href := ""
		if a, ok := it.Assets["aws"]; ok {
			href = a.Href
		} else if a, ok := it.Assets["azure"]; ok {
			href = a.Href
		}
		if href == "" {
			continue
		}
		item := Item{Theme: theme, Type: typ, ID: it.ID, URL: href}
		if len(it.BBox) == 4 {
			item.BBox = geo.Rect{XMin: it.BBox[0], YMin: it.BBox[1], XMax: it.BBox[2], YMax: it.BBox[3]}
		}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("overture: no items for %s/%s", theme, typ)
	}
	return out, nil
}

// ThemeArchive returns the PMTiles archive for a theme, if the release
// publishes one. The theme document is re-read every themeDocTTL, so an archive
// that moved is picked up; call Refresh when the archive it names turns out to
// be gone now.
func (c *Catalog) ThemeArchive(theme string) (Archive, error) {
	rel, err := c.Latest()
	if err != nil {
		return Archive{}, err
	}
	body, base, err := c.doc(c.themeDocPath(rel, theme), themeDocTTL)
	if err != nil {
		return Archive{}, fmt.Errorf("overture: release %s: %s archive: %w", rel, theme, err)
	}
	var doc catalogDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return Archive{}, fmt.Errorf("overture: release %s: %s archive: %w", rel, theme, err)
	}
	for _, l := range doc.Links {
		if l.Rel == "pmtiles" && l.Href != "" {
			arc := Archive{Theme: theme, Release: rel, URL: c.resolve(l.Href, base)}
			// The href is what the document says; Fallback is where the
			// archive lives now when that href has gone. Only Overture's own
			// buckets are known to follow the /tiles layout, so nothing is
			// derived there unless the tiles base was set on purpose.
			if onOvertureHost(arc.URL) || c.Tiles != "" {
				arc.Fallback = c.archiveURL(rel, theme)
			}
			return arc, nil
		}
	}
	return Archive{}, fmt.Errorf("overture: release %s has no PMTiles archive for %s", rel, theme)
}

// Refresh re-reads a theme document now, ahead of its TTL. Call it when the
// archive the document named has gone: the document is not immutable, the
// archive can move under a fixed release id. A failed refresh keeps the copy on
// disk, so a host that has withdrawn everything does not take the cache with it.
func (c *Catalog) Refresh(theme string) error {
	rel, err := c.Latest()
	if err != nil {
		return err
	}
	var firstErr error
	for _, base := range c.bases() {
		url := base + c.themeDocPath(rel, theme)
		b, code, err := c.fetch(url)
		if err == nil && code == http.StatusOK {
			c.writeDoc(c.docPath(url), b)
			return nil
		}
		if firstErr == nil {
			if err != nil {
				firstErr = err
			} else {
				firstErr = fmt.Errorf("overture: GET %s: status %d", url, code)
			}
		}
	}
	return firstErr
}

// themeDocPath is where a theme's document sits inside a catalog base.
func (c *Catalog) themeDocPath(rel, theme string) string {
	return fmt.Sprintf("/%s/%s/catalog.json", rel, theme)
}

// get fetches a catalog document, optionally caching it on disk for ttl (zero
// ttl means "this document is immutable, keep it forever"). A copy on disk is
// the answer whenever the network says the document is gone (410, 404) or
// cannot be reached at all: a document that answered once is usually still the
// right answer, and it is the only thing that keeps a warm cache working when
// the host withdraws what it publishes.
func (c *Catalog) get(url string, ttl time.Duration) ([]byte, error) {
	path := c.docPath(url)
	if path != "" {
		if b, err := os.ReadFile(path); err == nil && (ttl == 0 || c.age(path) < ttl) {
			return b, nil
		}
	}
	b, code, err := c.fetch(url)
	if err == nil && code == http.StatusOK {
		c.writeDoc(path, b)
		return b, nil
	}
	if path != "" && (err != nil || goneCode(code)) {
		if stale, ferr := os.ReadFile(path); ferr == nil {
			if err != nil {
				c.note("%s: %v, using the copy on disk", url, err)
			} else {
				c.note("%s: status %d, using the copy on disk", url, code)
			}
			return stale, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("overture: GET %s: status %d", url, code)
}

// fetch does one GET with no cache in front of it, and reports the status.
func (c *Catalog) fetch(url string) ([]byte, int, error) {
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return b, resp.StatusCode, nil
}

func (c *Catalog) writeDoc(path string, b []byte) {
	if path == "" {
		return
	}
	_ = os.MkdirAll(c.CacheDir, 0o755)
	_ = os.WriteFile(path+".tmp", b, 0o644)
	_ = os.Rename(path+".tmp", path)
}

func goneCode(code int) bool {
	return code == http.StatusGone || code == http.StatusNotFound
}

// docPath is where one catalog document is cached, or "" for no cache.
func (c *Catalog) docPath(url string) string {
	if c.CacheDir == "" {
		return ""
	}
	h := strings.NewReplacer("/", "_", ":", "_", "?", "_").Replace(url)
	return filepath.Join(c.CacheDir, h)
}

func (c *Catalog) age(path string) time.Duration {
	st, err := os.Stat(path)
	if err != nil {
		return time.Duration(1<<62 - 1)
	}
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	return now.Sub(st.ModTime())
}
