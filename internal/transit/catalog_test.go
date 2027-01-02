package transit

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

func TestCatalogParsesFakeClone(t *testing.T) {
	root := t.TempDir()
	dir := root + "/" + CatalogManifestDir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := func(id int, provider, name string, minLat, minLon, maxLat, maxLon float64) string {
		return `{"mdb_source_id":` + itoa(id) + `,"data_type":"gtfs","provider":"` + provider + `","name":"` + name + `",
		"location":{"country_code":"US","subdivision_name":"California","municipality":"Los Angeles",
		"bounding_box":{"minimum_latitude":` + ftoa(minLat) + `,"maximum_latitude":` + ftoa(maxLat) + `,
		"minimum_longitude":` + ftoa(minLon) + `,"maximum_longitude":` + ftoa(maxLon) + `}},
		"urls":{"direct_download":"https://example.com/feed.zip","latest":"https://example.com/latest.zip"}}`
	}
	if err := os.WriteFile(dir+"/lm.json", []byte(body(29, "LA Metro", "Bus", 33.7, -118.9, 34.3, -117.9)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/bart.json", []byte(body(53, "Bay Area Rapid Transit (BART)", "", 37.3, -122.5, 38.0, -121.7)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root+"/.git", 0o755); err != nil {
		t.Fatal(err)
	}
	c := NewCatalog(root)
	all, err := c.Sources()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("sources = %d", len(all))
	}
	// A point in downtown LA finds LA Metro and not BART.
	pt := [2]float64{-118.25, 34.05}
	hits, err := c.Find(Query{Point: &pt})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != "mdb-29" {
		t.Fatalf("point hits = %+v", hits)
	}
	// A text search for BART works without a point.
	hits, _ = c.Find(Query{Text: "bart"})
	if len(hits) != 1 || hits[0].MDBID != 53 {
		t.Fatalf("text hits = %+v", hits)
	}
	// An area overlapping both returns both.
	box := geo.Rect{XMin: -122.5, YMin: 33.7, XMax: -117.9, YMax: 38.0}
	hits, _ = c.Find(Query{BBox: &box})
	if len(hits) != 2 {
		t.Fatalf("bbox hits = %+v", hits)
	}
	// Get takes the id with or without the mdb- prefix.
	for _, id := range []string{"mdb-29", "29", "lm"} {
		if _, err := c.Get(id); err != nil {
			t.Fatalf("Get(%q): %v", id, err)
		}
	}
	if _, err := c.Get("nope"); err == nil {
		t.Fatal("Get(nope) should fail")
	}
}

// TestLiveFeeds fetches and indexes real feeds when WHEREAMI_LIVE is set. It is
// opt-in because it downloads tens of megabytes per feed.
func TestLiveFeeds(t *testing.T) {
	if os.Getenv("WHEREAMI_LIVE") == "" {
		t.Skip("set WHEREAMI_LIVE=1 to fetch real feeds")
	}
	root := os.Getenv("WHEREAMI_TRANSIT_DIR")
	if root == "" {
		root = os.Getenv("HOME") + "/.cache/whereami/transit"
	}
	c := NewCatalog(root + "/mobility-database-catalogs")
	if err := c.Ensure(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"29", "53", "1244", "3696", "516"} {
		id := id
		t.Run(id, func(t *testing.T) {
			src, err := c.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %s | %s", src.ID, src.Label(), src.FeedURL())
			dir := FeedDir(root, src.ID)
			start := time.Now()
			meta, _, err := EnsureFeed(context.Background(), src, dir, false, false, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("build %v: stops=%d routes=%d trips=%d stop_times=%d services=%d tz=%s",
				time.Since(start).Round(time.Millisecond), meta.Counts.Stops, meta.Counts.Routes,
				meta.Counts.Trips, meta.Counts.StopTimes, meta.Counts.Services, meta.Timezone)
			f, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			// The first stop in the feed answers a departures query.
			var stop Stop
			for _, s := range f.Stops {
				if s.Type == 0 || s.Type == 1 {
					stop = s
					break
				}
			}
			at := time.Now().In(f.Location())
			evs, err := f.Departures(DepartureQuery{StopID: stop.ID, At: at, Window: 8 * time.Hour, Limit: 3})
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range evs {
				t.Logf("  %s %s -> %s at %s (%dm, pickup=%v dropoff=%v)",
					e.RouteShortName, stop.Name, e.Headsign, e.Departure.Format("Mon 15:04"), e.MinutesAway, e.Pickup, e.Dropoff)
			}
			lines, err := f.Lines(0)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("  %d lines at stop 0", len(lines))
		})
	}
}

func itoa(v int) string { return strconv.Itoa(v) }
func ftoa(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
