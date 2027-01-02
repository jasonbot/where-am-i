// Package transit serves public transport from two open data sources: the
// Mobility Database catalogs (which publish GTFS feed manifests, one JSON file
// per feed, each with the authority, the feed URLs and a bounding box) and the
// GTFS feeds themselves.
//
// The flow is: find the authorities whose box covers a point or an area, fetch
// one authority's feed on first use, index its stops and stop_times on disk, and
// answer stop searches and stop-departure queries from that index. Nothing here
// talks to Overture; it is a second data source beside it.
package transit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// CatalogManifestDir is the directory of the catalog that holds the manifests,
// relative to the catalog root: one JSON file per GTFS feed.
const CatalogManifestDir = "catalogs/sources/gtfs/schedule"

// Source is one GTFS feed as the catalog describes it: an authority, a feed,
// and the box the feed claims to cover.
type Source struct {
	// ID is the Mobility Database source id prefixed with "mdb-", e.g. "mdb-29".
	ID string `json:"id"`
	// MDBID is the bare numeric id the catalog uses.
	MDBID        int    `json:"mdb_id"`
	Provider     string `json:"provider"`
	Name         string `json:"name,omitempty"`
	Country      string `json:"country,omitempty"`
	Subdivision  string `json:"subdivision,omitempty"`
	Municipality string `json:"municipality,omitempty"`
	// BBox is the feed's coverage: minlon, minlat, maxlon, maxlat.
	BBox geo.Rect `json:"bounding_box"`
	// DirectDownload is the publisher's own URL, Latest the Mobility Database's
	// snapshot of it (no auth, stable), License the terms.
	DirectDownload string `json:"direct_download,omitempty"`
	Latest         string `json:"latest,omitempty"`
	License        string `json:"license,omitempty"`
	// AuthParam and AuthInfo are set when the publisher's own URL wants an API
	// key: AuthParam is the query parameter it goes in, AuthInfo the page that
	// issues one.
	AuthParam    string   `json:"auth_param,omitempty"`
	AuthInfo     string   `json:"auth_info,omitempty"`
	Status       string   `json:"status,omitempty"`
	Official     bool     `json:"official,omitempty"`
	RealtimeURLs []string `json:"realtime_urls,omitempty"`
	// PortalPage is where the publisher serves the feed itself, for the sources
	// that are not in the catalog at all (see portalFeeds). It is not a download
	// URL: the tables behind it are assembled into a zip when the feed is asked
	// for.
	PortalPage string `json:"portal_page,omitempty"`
	// Manifest is the path of the JSON file this came from.
	Manifest string `json:"manifest,omitempty"`
}

// NeedsKey reports whether the publisher's own URL wants an API key.
func (s Source) NeedsKey() bool { return s.AuthParam != "" }

// FeedURL is the URL to download this feed from: the Mobility Database snapshot
// when there is one, because some publishers require an API key on their own
// URL and the snapshot needs none.
func (s Source) FeedURL() string {
	if s.Latest != "" {
		return s.Latest
	}
	return s.DirectDownload
}

// Label names the source the way a person would, e.g.
// "Los Angeles County Metropolitan Transportation Authority (LA Metro) Bus".
func (s Source) Label() string {
	if s.Name == "" {
		return s.Provider
	}
	return s.Provider + " " + s.Name
}

// manifest is the on-disk JSON shape of one catalog manifest. Only the fields
// we use are named; the rest are ignored.
type manifest struct {
	MDBID    int    `json:"mdb_source_id"`
	DataType string `json:"data_type"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Official string `json:"is_official"`
	Location struct {
		CountryCode     string `json:"country_code"`
		SubdivisionName string `json:"subdivision_name"`
		Municipality    string `json:"municipality"`
		BBox            *struct {
			MinLat float64 `json:"minimum_latitude"`
			MaxLat float64 `json:"maximum_latitude"`
			MinLon float64 `json:"minimum_longitude"`
			MaxLon float64 `json:"maximum_longitude"`
		} `json:"bounding_box"`
	} `json:"location"`
	URLs struct {
		DirectDownload     string `json:"direct_download"`
		Latest             string `json:"latest"`
		License            string `json:"license"`
		AuthenticationInfo string `json:"authentication_info"`
		APIKeyParamName    string `json:"api_key_parameter_name"`
		AuthenticationType int    `json:"authentication_type"`
	} `json:"urls"`
	RealtimeURLs []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"realtime_urls"`
}

// Catalog is a local copy of the Mobility Database catalogs repository. The
// copy is the repository's source archive unpacked: the manifests are files, and
// nothing here reads git history, so no git binary is needed to make or update
// one (see fetch.go).
type Catalog struct {
	// Dir is the catalog root, e.g. <cache>/transit/mobility-database-catalogs.
	Dir string
	// URL overrides the archive URL; empty uses CatalogTarball. It is what a
	// mirror, a proxy or a test server is pointed at.
	URL string
	// Client overrides the HTTP client; empty uses one with a fetchTimeout.
	Client *http.Client
	// RetryBase is the first backoff before a retry; empty uses
	// defaultRetryBase. Tests set it small.
	RetryBase time.Duration
	// MaxAge is how long a fetched catalog answers without revalidating; empty
	// uses CatalogMaxAge.
	MaxAge time.Duration
	// MinGap is the least time between two requests this process sends; empty
	// uses minRequestGap, and a negative value disables the gap.
	MinGap time.Duration
	// Now overrides the clock, for tests.
	Now func() time.Time
	// Debug, when set, receives one line per phase.
	Debug func(format string, args ...any)

	mu      sync.Mutex
	sources []Source
	stamp   string
}

// NewCatalog returns a catalog rooted at dir.
func NewCatalog(dir string) *Catalog { return &Catalog{Dir: dir} }

func (c *Catalog) debugf(format string, args ...any) {
	if c.Debug != nil {
		c.Debug(format, args...)
	}
}

// Sources returns every GTFS feed manifest in the catalog, sorted by provider and
// name. The manifests are small and there are a few thousand, so they are
// parsed once per catalog state and then kept in memory.
func (c *Catalog) Sources() ([]Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	root := filepath.Join(c.Dir, CatalogManifestDir)
	stamp, err := dirStamp(root)
	if err != nil {
		return nil, err
	}
	if c.sources != nil && c.stamp == stamp {
		return c.sources, nil
	}
	files, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("transit: reading %s (run with refresh to fetch the catalog): %w", root, err)
	}
	out := make([]Source, 0, len(files))
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		path := filepath.Join(root, f.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var m manifest
		if err := json.Unmarshal(b, &m); err != nil {
			c.debugf("skipping %s: %v", f.Name(), err)
			continue
		}
		if m.DataType != "" && m.DataType != "gtfs" {
			continue
		}
		if m.Location.BBox == nil {
			continue
		}
		src := Source{
			ID:             fmt.Sprintf("mdb-%d", m.MDBID),
			MDBID:          m.MDBID,
			Provider:       m.Provider,
			Name:           m.Name,
			Country:        m.Location.CountryCode,
			Subdivision:    m.Location.SubdivisionName,
			Municipality:   m.Location.Municipality,
			DirectDownload: m.URLs.DirectDownload,
			Latest:         m.URLs.Latest,
			License:        m.URLs.License,
			AuthParam:      m.URLs.APIKeyParamName,
			AuthInfo:       m.URLs.AuthenticationInfo,
			Status:         m.Status,
			Official:       strings.EqualFold(m.Official, "true"),
			Manifest:       f.Name(),
			BBox: geo.Rect{
				XMin: m.Location.BBox.MinLon, YMin: m.Location.BBox.MinLat,
				XMax: m.Location.BBox.MaxLon, YMax: m.Location.BBox.MaxLat,
			},
		}
		for _, rt := range m.RealtimeURLs {
			if rt.URL != "" {
				src.RealtimeURLs = append(src.RealtimeURLs, rt.URL)
			}
		}
		if src.FeedURL() == "" {
			continue
		}
		out = append(out, src)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Name < out[j].Name
	})
	c.sources, c.stamp = out, stamp
	return out, nil
}

// dirStamp is a cheap fingerprint of a directory's contents, so the parsed
// manifests are reused until the catalog changes.
func dirStamp(root string) (string, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if fi, err := e.Info(); err == nil {
			fmt.Fprintf(&b, "%s:%d;", e.Name(), fi.ModTime().UnixNano())
		}
	}
	return fmt.Sprintf("%d:%d", len(ents), hashString(b.String())), nil
}

// hashString is FNV-1a, enough to tell one catalog state from another.
func hashString(s string) uint64 {
	var h uint64 = 1469598103934665603
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

// Query is a search for the authorities covering a place.
type Query struct {
	// Point, when set, keeps the sources whose box contains it.
	Point *[2]float64 // lon, lat
	// BBox, when set, keeps the sources whose box intersects it.
	BBox *geo.Rect
	// Text matches the provider, the feed name and the municipality, ignoring
	// case; "la metro", "bart", "AC Transit", "PATH", "MTA subway" all work.
	Text string
	// IncludeDeprecated keeps sources the catalog marks deprecated or inactive;
	// they are dropped by default because a dead feed answers nothing.
	IncludeDeprecated bool
	// Limit caps the answer.
	Limit int
}

// Find returns the sources matching q, best first: a source whose box contains
// the point before one that merely overlaps, then by text score, then by name.
func (c *Catalog) Find(q Query) ([]Source, error) {
	all, err := c.Sources()
	if err != nil {
		return nil, err
	}
	type hit struct {
		src   Source
		score int
		// away is how far the query point sits from the box's centre, as a
		// fraction of the box's half extent: 0 in the middle, 1 at the edge.
		away float64
	}
	var hits []hit
	terms := strings.Fields(strings.ToLower(q.Text))
	for _, s := range all {
		if !q.IncludeDeprecated && deadStatus(s.Status) {
			continue
		}
		score := 0
		away := 2.0
		if q.Point != nil {
			if !s.BBox.Contains(q.Point[0], q.Point[1]) {
				continue
			}
			score += 4
			w := s.BBox.XMax - s.BBox.XMin
			h := s.BBox.YMax - s.BBox.YMin
			if w > 0 && h > 0 {
				cx := (s.BBox.XMin + s.BBox.XMax) / 2
				cy := (s.BBox.YMin + s.BBox.YMax) / 2
				away = (abs(q.Point[0]-cx)/(w/2) + abs(q.Point[1]-cy)/(h/2)) / 2
			}
		}
		if q.BBox != nil {
			if !s.BBox.Intersects(*q.BBox) {
				continue
			}
			// A box that contains the query box is a better fit than one that
			// clips it.
			if s.BBox.XMin <= q.BBox.XMin && s.BBox.XMax >= q.BBox.XMax &&
				s.BBox.YMin <= q.BBox.YMin && s.BBox.YMax >= q.BBox.YMax {
				score += 2
			} else {
				score++
			}
		}
		if len(terms) > 0 {
			hay := strings.ToLower(strings.Join([]string{
				s.Provider, s.Name, s.Municipality, s.Subdivision, s.Country, s.ID,
			}, " "))
			matched := 0
			for _, t := range terms {
				if strings.Contains(hay, t) {
					matched++
				}
			}
			if matched < len(terms) {
				continue
			}
			score += 2 * matched
			// The whole phrase in the provider is a strong sign.
			if p := strings.ToLower(q.Text); strings.Contains(strings.ToLower(s.Provider), p) {
				score += 5
			}
		}
		if s.Official {
			score++
		}
		hits = append(hits, hit{src: s, score: score, away: away})
	}
	// A tight, well-centred box is a better fit than a national one: a point in
	// downtown Los Angeles is covered by Amtrak and by LA Metro alike, and only
	// one of them runs the buses there.
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].away != hits[j].away {
			return hits[i].away < hits[j].away
		}
		return hits[i].src.Label() < hits[j].src.Label()
	})
	limit := q.Limit
	if limit <= 0 || limit > len(hits) {
		limit = len(hits)
	}
	out := make([]Source, 0, limit)
	for _, h := range hits[:limit] {
		out = append(out, h.src)
	}
	return out, nil
}

// Get returns one source by id ("mdb-29", or a bare "29") or by its manifest
// file name.
func (c *Catalog) Get(id string) (Source, error) {
	all, err := c.Sources()
	if err != nil {
		return Source{}, err
	}
	want := strings.TrimSpace(strings.ToLower(id))
	bare := strings.TrimPrefix(want, "mdb-")
	for _, s := range all {
		if strings.ToLower(s.ID) == want || fmt.Sprint(s.MDBID) == bare ||
			strings.ToLower(strings.TrimSuffix(s.Manifest, ".json")) == want {
			return s, nil
		}
	}
	return Source{}, fmt.Errorf("%w: no transit source %q in the catalog", ErrNotFound, id)
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// deadStatus reports a feed the catalog says has stopped or never started.
func deadStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "deprecated", "inactive":
		return true
	}
	return false
}

// ErrNotFound marks a missing referent, so the transport layers can answer 404.
var ErrNotFound = fmt.Errorf("transit: not found")
