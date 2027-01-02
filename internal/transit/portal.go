package transit

// Publisher portals that serve a GTFS feed as loose tables.
//
// Most publishers hand out one zip, and the Mobility Database mirrors it. A few
// give the same feed away on their own open-data portal (CKAN) as one resource
// per table, and for them the mirror is the worse source: it is a snapshot, so
// its calendar can be a release or two behind what the publisher is running,
// and the mdb-latest object for it sometimes answers 404 or wants a key. AC
// Transit is the case in hand —
//
//	https://opendata.actransit.org/dataset/general-transit-feed-specification-gtfs
//
// — which answers with no key, eleven tables and the current release, while
// mdb-2455's snapshot URL 404s.
//
// So a source listed in portalFeeds is asked at its portal first: the resource
// list comes back as JSON from CKAN's package_show, the loose .txt tables are
// downloaded and zipped into the usual feed.zip. Everything downstream sees an
// ordinary GTFS archive — Build, the index and the queries know no difference —
// and the catalog's URLs stay as the fallback for the day the portal changes
// shape.

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

const (
	// userAgent is what every transit download announces itself as.
	userAgent = "whereami (+https://github.com/jasonbot/where-am-i)"

	// portalJSONBytes caps one CKAN document, which in practice is tens of
	// kilobytes for a dataset with a few dozen resources.
	portalJSONBytes = 4 << 20

	// portalMaxBytes caps the tables one portal feed may download, so a portal
	// that starts listing something enormous cannot fill the disk.
	portalMaxBytes = 512 << 20
)

// portalFeed is one publisher's own GTFS, published as separate tables, and the
// identity of the source it stands for.
type portalFeed struct {
	// ID is the Mobility Database id this entry stands in for. It stays a
	// synthetic entry — nothing is written into the catalog — because what it
	// adds is the feed's area and its portal, not a manifest.
	ID string
	// Provider, Name, License and the location fields are what the catalog
	// would have said about the feed, so a search by name or by place finds it
	// even when the catalog's own entry has gone.
	Provider     string
	Name         string
	Country      string
	Subdivision  string
	Municipality string
	License      string
	// BBox is the area the feed covers, read off its own stops. It is what lets
	// a search answer without pulling anything: the feed is downloaded only when
	// a query asks for its stops or its schedule.
	BBox geo.Rect
	// API is the portal's CKAN root, without a trailing slash.
	API string
	// Dataset is the CKAN package id the tables are published under.
	Dataset string
	// Page is the dataset's human page, for errors and for the record.
	Page string
	// Need lists the tables a feed cannot be built without. Only the loose .txt
	// resources are read: the monthly zips published beside them go stale
	// between uploads, so the tables are the current release.
	Need []string
}

// portalFeeds is keyed by Mobility Database source id, because that is what a
// request names and what the cache directory is named after.
var portalFeeds = map[string]portalFeed{
	// Alameda-Contra Costa Transit District (AC Transit). Its catalog entry
	// mdb-2455 points at an mdb-latest object that answers 404, and the portal
	// above carries the current release with no key.
	"mdb-2455": {
		ID:           "mdb-2455",
		Provider:     "Alameda-Contra Costa Transit District (AC Transit)",
		Name:         "AC Transit",
		Country:      "US",
		Subdivision:  "California",
		Municipality: "Oakland",
		License:      "https://www.actransit.org/data-terms-and-conditions/",
		BBox:         geo.Rect{XMin: -122.421947, YMin: 37.409768, XMax: -121.886829, YMax: 38.017813},
		API:          "https://opendata.actransit.org",
		Dataset:      "general-transit-feed-specification-gtfs",
		Page:         "https://opendata.actransit.org/dataset/general-transit-feed-specification-gtfs",
		Need:         []string{"agency.txt", "stops.txt", "routes.txt", "trips.txt", "stop_times.txt"},
	},
}

// source renders an entry as the catalog Source it stands in for. Both download
// URLs are left empty on purpose: the feed is assembled from the portal's
// tables, so nothing should try to fetch the dataset page as if it were a zip.
func (p portalFeed) source() Source {
	mdbid, _ := strconv.Atoi(strings.TrimPrefix(p.ID, "mdb-"))
	return Source{
		ID: p.ID, MDBID: mdbid, Provider: p.Provider, Name: p.Name,
		Country: p.Country, Subdivision: p.Subdivision, Municipality: p.Municipality,
		BBox: p.BBox, License: p.License, Status: "active", Official: true,
		PortalPage: p.Page,
	}
}

// SyntheticSources lists the portal entries as sources, in id order.
func SyntheticSources() []Source {
	ids := make([]string, 0, len(portalFeeds))
	for id := range portalFeeds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Source, 0, len(ids))
	for _, id := range ids {
		out = append(out, portalFeeds[id].source())
	}
	return out
}

// SyntheticSource finds the portal entry standing in for id, which may be
// written as mdb-2455, 2455 or the bare id.
func SyntheticSource(id string) (Source, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	bare := strings.TrimPrefix(want, "mdb-")
	for key, p := range portalFeeds {
		if strings.ToLower(key) == want || strings.TrimPrefix(key, "mdb-") == bare {
			return p.source(), true
		}
	}
	return Source{}, false
}

// PortalPageFor is where a feed is published when its source is one of the
// portal feeds: the publisher's own page, "" for every other source.
func PortalPageFor(id string) string {
	if p, ok := portalFeeds[strings.ToLower(strings.TrimSpace(id))]; ok {
		return p.Page
	}
	return ""
}

// apiURL is the CKAN call that lists a dataset's resources.
func (p portalFeed) apiURL() string {
	return strings.TrimSuffix(p.API, "/") + "/api/3/action/package_show?id=" + url.QueryEscape(p.Dataset)
}

// note is what the feed records about where it came from.
func (p portalFeed) note() string {
	return "assembled from the publisher's open-data portal, " + p.Page +
		" (the Mobility Database snapshot of this feed is stale or gone)"
}

// ckanPackage is the part of package_show this reads.
type ckanPackage struct {
	Success bool `json:"success"`
	Result  struct {
		Title     string `json:"title"`
		Resources []struct {
			Name   string `json:"name"`
			Format string `json:"format"`
			URL    string `json:"url"`
		} `json:"resources"`
	} `json:"result"`
}

// downloadPortal assembles a GTFS zip from a portal's tables at path, and
// returns the URL it read them from.
func downloadPortal(ctx context.Context, p portalFeed, path string) (string, error) {
	api := p.apiURL()
	body, err := readURL(ctx, api, portalJSONBytes)
	if err != nil {
		return "", err
	}
	var pkg ckanPackage
	if err := json.Unmarshal(body, &pkg); err != nil {
		return "", fmt.Errorf("transit: reading %s: %w", api, err)
	}
	if !pkg.Success {
		return "", fmt.Errorf("transit: %s: the portal reports failure", api)
	}

	urls := make(map[string]string, len(pkg.Result.Resources))
	for _, r := range pkg.Result.Resources {
		name := strings.ToLower(strings.TrimSpace(r.Name))
		if !strings.HasSuffix(name, ".txt") || r.URL == "" {
			continue
		}
		if _, seen := urls[name]; !seen {
			urls[name] = r.URL
		}
	}
	for _, name := range p.Need {
		if urls[name] == "" {
			return "", fmt.Errorf("transit: %s: the portal lists no %s", p.Page, name)
		}
	}

	names := make([]string, 0, len(urls))
	for name := range urls {
		names = append(names, name)
	}
	sort.Strings(names)

	tmp := path + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(f)
	var total int64
	for _, name := range names {
		if err := zipTable(ctx, zw, name, urls[name], &total); err != nil {
			zw.Close()
			f.Close()
			os.Remove(tmp)
			return "", err
		}
	}
	err = zw.Close()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	return api, nil
}

// zipTable streams one table from u into the archive as name.
func zipTable(ctx context.Context, zw *zip.Writer, name, u string, total *int64) error {
	rc, err := openURL(ctx, u)
	if err != nil {
		return err
	}
	defer rc.Close()
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
	if err != nil {
		return err
	}
	n, err := io.Copy(w, io.LimitReader(rc, portalMaxBytes-*total+1))
	*total += n
	if *total > portalMaxBytes {
		return fmt.Errorf("transit: %s: the portal's tables pass %d MB", name, portalMaxBytes>>20)
	}
	if err != nil {
		return fmt.Errorf("transit: downloading %s: %w", u, err)
	}
	return nil
}

// openURL starts a GET and insists on a 200.
func openURL(ctx context.Context, u string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("transit: downloading %s: %w", u, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("transit: downloading %s: %s", u, resp.Status)
	}
	return resp.Body, nil
}

// readURL reads a whole document of at most max bytes.
func readURL(ctx context.Context, u string, max int64) ([]byte, error) {
	rc, err := openURL(ctx, u)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, max))
}
