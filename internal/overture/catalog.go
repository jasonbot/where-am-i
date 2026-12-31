package overture

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// DefaultBase is Overture's STAC catalog.
const DefaultBase = "https://stac.overturemaps.org"

// Catalog answers "which parquet files hold this theme and type?" and pins the
// release so results stay reproducible.
type Catalog struct {
	Client   *http.Client
	Base     string
	Release  string // "" means track latest
	CacheDir string // immutable catalog documents are cached here
	now      func() time.Time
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

func (c *Catalog) client() *http.Client {
	if c.Client == nil {
		return &http.Client{Timeout: 30 * time.Second}
	}
	return c.Client
}

// Latest returns the newest release id, dated-document style ("2026-12-16.0").
func (c *Catalog) Latest() (string, error) {
	if c.Release != "" {
		return c.Release, nil
	}
	body, err := c.get(c.base()+"/catalog.json", time.Hour)
	if err != nil {
		return "", err
	}
	var doc catalogDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	if doc.Latest == "" {
		for _, l := range doc.Links {
			if b, ok := strings.CutSuffix(l.Title, " Overture Release"); ok {
				doc.Latest = b
			}
		}
	}
	if doc.Latest == "" {
		return "", fmt.Errorf("overture: catalog has no latest release")
	}
	return doc.Latest, nil
}

// Items lists the parquet files for a theme/type in the pinned release.
func (c *Catalog) Items(theme, typ string) ([]Item, error) {
	rel, err := c.Latest()
	if err != nil {
		return nil, err
	}
	body, err := c.get(fmt.Sprintf("%s/%s/%s/%s/collection.json", c.base(), rel, theme, typ), 0)
	if err != nil {
		return nil, err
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
		ib, err := c.get(l.Href, 0)
		if err != nil {
			return nil, err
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

// ThemeArchive returns the PMTiles URL for a theme, if the release publishes one.
func (c *Catalog) ThemeArchive(theme string) (string, error) {
	rel, err := c.Latest()
	if err != nil {
		return "", err
	}
	body, err := c.get(fmt.Sprintf("%s/%s/%s/catalog.json", c.base(), rel, theme), 0)
	if err != nil {
		return "", err
	}
	var doc catalogDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	for _, l := range doc.Links {
		if l.Rel == "pmtiles" && l.Href != "" {
			return l.Href, nil
		}
	}
	return "", fmt.Errorf("overture: release %s has no PMTiles archive for %s", rel, theme)
}

// get fetches a catalog document, optionally caching it on disk for ttl (zero
// ttl means "this document is immutable, keep it forever").
func (c *Catalog) get(url string, ttl time.Duration) ([]byte, error) {
	var path string
	if c.CacheDir != "" {
		h := strings.NewReplacer("/", "_", ":", "_", "?", "_").Replace(url)
		path = filepath.Join(c.CacheDir, h)
		if b, err := os.ReadFile(path); err == nil && (ttl == 0 || c.age(path) < ttl) {
			return b, nil
		}
	}
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	resp, err := c.client().Do(req)
	if err != nil {
		if path != "" {
			if b, ferr := os.ReadFile(path); ferr == nil {
				return b, nil // stale beats broken
			}
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("overture: GET %s: status %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if path != "" {
		_ = os.MkdirAll(c.CacheDir, 0o755)
		_ = os.WriteFile(path+".tmp", b, 0o644)
		_ = os.Rename(path+".tmp", path)
	}
	return b, nil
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
