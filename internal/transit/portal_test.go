package transit

// A portal feed is not in the catalog: its tables are listed by CKAN and zipped
// here. These tests stand a CKAN portal up on a test server, so the resource
// list, a missing table and a dead resource all behave the way the real one can.

import (
	"archive/zip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ckanServer serves one dataset whose resources are the given tables, all under
// its own URL. drop removes a table from the listing; dead makes every table
// answer 500.
func ckanServer(t *testing.T, tables map[string]string, drop string, dead bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/3/action/package_show") {
			var res []string
			for name := range tables {
				if name == drop {
					continue
				}
				res = append(res, fmt.Sprintf(`{"name":%q,"format":"TXT","url":"%s/files/%s"}`,
					name, srv.URL, name))
			}
			// A monthly zip beside the tables, which must be ignored.
			res = append(res, fmt.Sprintf(`{"name":"Aug2026.zip","format":"ZIP","url":"%s/files/Aug2026.zip"}`, srv.URL))
			fmt.Fprintf(w, `{"success":true,"result":{"title":"GTFS","resources":[%s]}}`, strings.Join(res, ","))
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/files/")
		body, ok := tables[name]
		if dead || !ok {
			http.Error(w, "gone", http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// gtfsTables is the loose form of the test fixture: the same feed the fixture
// zip holds, one table per resource.
func gtfsTables() map[string]string {
	return map[string]string{
		"agency.txt": "agency_id,agency_name,agency_url,agency_timezone\n" +
			"LM,Test Metro,https://example.com,America/Los_Angeles\n",
		"stops.txt": "stop_id,stop_code,stop_name,stop_lat,stop_lon,location_type,parent_station\n" +
			"S1,100,First St,34.05,-118.25,0,\n" +
			"S2,200,Second St,34.06,-118.24,0,\n",
		"routes.txt": "route_id,agency_id,route_short_name,route_long_name,route_type,route_color\n" +
			"R1,LM,10,Downtown Loop,3,FF0000\n",
		"trips.txt": "route_id,service_id,trip_id,trip_headsign,direction_id\n" +
			"R1,WK,T1,Downtown,0\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,08:00:00,08:00:00,S1,1\n" +
			"T1,08:10:00,08:10:00,S2,2\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\n" +
			"WK,1,1,1,1,1,0,0,20260101,20261231\n",
	}
}

// TestDownloadPortalZipsTheTables checks that the tables come back as a GTFS
// zip this package can build an index from, and that the monthly zip beside them
// is not mistaken for the feed.
func TestDownloadPortalZipsTheTables(t *testing.T) {
	srv := ckanServer(t, gtfsTables(), "", false)
	dir := t.TempDir()
	path := filepath.Join(dir, fileZip)
	p := portalFeed{API: srv.URL, Dataset: "gtfs", Page: srv.URL + "/dataset/gtfs"}
	url, err := downloadPortal(context.Background(), p, path)
	if err != nil {
		t.Fatalf("downloadPortal: %v", err)
	}
	if !strings.Contains(url, "package_show") {
		t.Fatalf("url = %q, want the CKAN call", url)
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("the portal did not produce a zip: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	zr.Close()
	if !names["stop_times.txt"] || !names["stops.txt"] {
		t.Fatalf("tables missing from the zip: %v", names)
	}
	if names["Aug2026.zip"] {
		t.Fatalf("the monthly archive was zipped along with the tables")
	}

	meta, err := Build(dir, true)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if meta.Counts.Stops != 2 || meta.Counts.Trips != 1 || meta.Counts.StopTimes != 2 {
		t.Fatalf("counts = %+v", meta.Counts)
	}
}

// TestDownloadPortalNeedsItsTables checks that a portal missing a table a feed
// cannot be built without is a failure, not a zip that Build then chokes on.
func TestDownloadPortalNeedsItsTables(t *testing.T) {
	srv := ckanServer(t, gtfsTables(), "stop_times.txt", false)
	dir := t.TempDir()
	p := portalFeed{API: srv.URL, Dataset: "gtfs", Page: srv.URL, Need: []string{"stop_times.txt"}}
	if _, err := downloadPortal(context.Background(), p, filepath.Join(dir, fileZip)); err == nil {
		t.Fatal("a portal with no stop_times.txt was accepted")
	}
}

// TestDownloadPortalDeadTableLeavesNoZip checks that a failed table leaves no
// half-written zip behind for the next run to trust.
func TestDownloadPortalDeadTableLeavesNoZip(t *testing.T) {
	srv := ckanServer(t, gtfsTables(), "", true)
	dir := t.TempDir()
	path := filepath.Join(dir, fileZip)
	p := portalFeed{API: srv.URL, Dataset: "gtfs", Page: srv.URL}
	if _, err := downloadPortal(context.Background(), p, path); err == nil {
		t.Fatal("a portal serving 500s produced a zip")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s survived a failed download", path)
	}
}

// TestSyntheticSourceCarriesTheBox checks the entry that stands in for a feed the
// catalog does not list: it answers with the area it covers and no download URL,
// so a search costs nothing and a feed is pulled only when it is asked for.
func TestSyntheticSourceCarriesTheBox(t *testing.T) {
	src, ok := SyntheticSource("mdb-2455")
	if !ok {
		t.Fatal("mdb-2455 is not a known portal feed")
	}
	if src.Provider == "" || src.Municipality == "" || src.License == "" {
		t.Fatalf("the entry is thin: %+v", src)
	}
	if src.BBox.XMin == 0 || src.BBox.XMax == 0 {
		t.Fatalf("no bounding box: %+v", src.BBox)
	}
	if src.FeedURL() != "" || src.NeedsKey() {
		t.Fatalf("a synthetic entry must not offer a download URL: %q", src.FeedURL())
	}
	if !strings.Contains(src.PortalPage, "opendata.actransit.org") {
		t.Fatalf("portal page = %q", src.PortalPage)
	}
	// The bare number resolves too, as the catalog's own lookup allows.
	if _, ok := SyntheticSource("2455"); !ok {
		t.Fatal("2455 does not resolve")
	}
	if len(SyntheticSources()) != len(portalFeeds) {
		t.Fatalf("SyntheticSources returned %d of %d", len(SyntheticSources()), len(portalFeeds))
	}
}

// TestAttemptsAskThePortalFirst checks the order: the publisher's portal before
// the catalog's URLs, which for a stale snapshot is what keeps the schedule
// inside its calendar.
func TestAttemptsAskThePortalFirst(t *testing.T) {
	src, _ := SyntheticSource("mdb-2455")
	src.Latest = "https://example.com/mdb-latest.zip"
	src.DirectDownload = "https://api.actransit.org/transit/gtfs/download"
	all := attempts(src)
	if len(all) != 3 {
		t.Fatalf("got %d attempts, want the portal then two URLs", len(all))
	}
	if !strings.Contains(all[0].url, "package_show") {
		t.Fatalf("first attempt is %q, want the portal", all[0].url)
	}
}
