package transit

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// fixture writes a small GTFS zip into a temp dir and returns it. It is a
// two-route metro area: a weekday bus and a weekend rail, with a drop-off-only
// call, a pickup-only call and a trip that runs past midnight.
func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, fileZip)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	files := map[string]string{
		"agency.txt": "agency_id,agency_name,agency_url,agency_timezone\n" +
			"LM,Test Metro,https://example.com,America/Los_Angeles\n",
		"stops.txt": "stop_id,stop_code,stop_name,stop_lat,stop_lon,location_type,parent_station\n" +
			"S1,100,First St,34.05,-118.25,0,\n" +
			"S2,200,Second St,34.06,-118.24,0,\n" +
			"S3,300,Third St,34.07,-118.23,0,\n" +
			"ST,900,Union Station,34.055,-118.235,1,\n",
		"routes.txt": "route_id,agency_id,route_short_name,route_long_name,route_type,route_color\n" +
			"R1,LM,10,Downtown Loop,3,FF0000\n" +
			"R2,LM,A,Airport Line,1,0000FF\n",
		"trips.txt": "route_id,service_id,trip_id, trip_headsign,direction_id\n" +
			"R1,WK,T1,Downtown,0\n" +
			"R2,WE,T2,Airport,1\n" +
			"R1,WK,T3,Uptown,1\n",
		// T1 picks up at S1, drops off only at S2 (pickup_type=1), and calls S3
		// at 25:30, which is 01:30 the next morning on the service date.
		// T3 picks up only at S2 (dropoff_type=1).
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence,pickup_type,dropoff_type\n" +
			"T1,08:00:00,08:00:00,S1,1,0,0\n" +
			"T1,08:10:00,08:10:00,S2,2,1,0\n" +
			"T1,25:30:00,25:30:00,S3,3,0,0\n" +
			"T3,08:20:00,08:20:00,S2,1,0,1\n" +
			"T3,08:40:00,08:40:00,S3,2,0,0\n" +
			"T2,09:00:00,09:00:00,S1,1,0,0\n" +
			"T2,09:30:00,09:30:00,S2,2,0,0\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\n" +
			"WK,1,1,1,1,1,0,0,20260101,20261231\n" +
			"WE,0,0,0,0,0,1,1,20260101,20261231\n",
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func buildFixture(t *testing.T) *Feed {
	t.Helper()
	dir := fixture(t)
	meta, err := Build(dir, true)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if meta.Counts.Stops != 4 || meta.Counts.Trips != 3 || meta.Counts.StopTimes != 7 {
		t.Fatalf("unexpected counts %+v", meta.Counts)
	}
	f, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestBuildAndStops(t *testing.T) {
	f := buildFixture(t)
	if got := len(f.FindStops(StopQuery{})); got != 4 {
		t.Fatalf("stops = %d, want 4", got)
	}
	hits := f.FindStops(StopQuery{Text: "second"})
	if len(hits) != 1 || hits[0].ID != "S2" {
		t.Fatalf("text search: %+v", hits)
	}
	hits = f.FindStops(StopQuery{Text: "200"})
	if len(hits) != 1 || hits[0].ID != "S2" {
		t.Fatalf("code search: %+v", hits)
	}
	pt := [2]float64{-118.25, 34.05}
	hits = f.FindStops(StopQuery{Point: &pt, RadiusM: 500})
	if len(hits) != 1 || hits[0].ID != "S1" || hits[0].DistanceM > 1 {
		t.Fatalf("point search: %+v", hits)
	}
	box := geo.Around(-118.24, 34.06, 500)
	hits = f.FindStops(StopQuery{BBox: &box})
	if len(hits) != 1 || hits[0].ID != "S2" {
		t.Fatalf("bbox search: %+v", hits)
	}
}

func TestLinesAtStop(t *testing.T) {
	f := buildFixture(t)
	i, ok := f.StopIndex("S2")
	if !ok {
		t.Fatal("no S2")
	}
	lines, err := f.Lines(i)
	if err != nil {
		t.Fatal(err)
	}
	// S2 is served by R1 (T1 drop-off only, T3 pickup only) and R2 (both).
	if len(lines) != 2 {
		t.Fatalf("lines = %+v", lines)
	}
	for _, l := range lines {
		if l.RouteID == "R1" {
			if !l.Pickup || !l.Dropoff {
				t.Fatalf("R1 should pick up (via T3) and drop off (via T1): %+v", l)
			}
			if len(l.Headsigns) != 2 {
				t.Fatalf("R1 headsigns = %v", l.Headsigns)
			}
		}
	}
}

func TestDeparturesWeekday(t *testing.T) {
	f := buildFixture(t)
	// Monday 2026-03-02, 07:50 in the feed's zone.
	loc := f.Location()
	at := time.Date(2026, 3, 2, 7, 50, 0, 0, loc)
	evs, err := f.Departures(DepartureQuery{StopID: "S1", At: at, Window: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	// S1 on a Monday: T1 at 08:00 only. T2 is weekend-only.
	if len(evs) != 1 || evs[0].TripID != "T1" || evs[0].MinutesAway != 10 {
		t.Fatalf("departures = %+v", evs)
	}
	if !evs[0].Pickup || !evs[0].Dropoff {
		t.Fatalf("S1 call should be both: %+v", evs[0])
	}
	if evs[0].RouteShortName != "10" || evs[0].RouteTypeName != "bus" {
		t.Fatalf("route naming: %+v", evs[0])
	}
}

func TestDropOffOnlyIsNotADeparture(t *testing.T) {
	f := buildFixture(t)
	loc := f.Location()
	at := time.Date(2026, 3, 2, 8, 0, 0, 0, loc)
	evs, err := f.Departures(DepartureQuery{StopID: "S2", At: at, Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	// T1's 08:10 call at S2 is drop-off only, so it is not a departure; T3's
	// 08:20 is pickup only and is.
	if len(evs) != 1 || evs[0].TripID != "T3" {
		t.Fatalf("departures = %+v", evs)
	}
	// As arrivals, the drop-off-only call appears and the pickup-only one does not.
	evs, err = f.Departures(DepartureQuery{StopID: "S2", At: at, Window: time.Hour, Mode: "arrivals"})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].TripID != "T1" || evs[0].Pickup {
		t.Fatalf("arrivals = %+v", evs)
	}
	evs, err = f.Departures(DepartureQuery{StopID: "S2", At: at, Window: time.Hour, Mode: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("all = %+v", evs)
	}
}

func TestAfterMidnightBelongsToPreviousServiceDate(t *testing.T) {
	f := buildFixture(t)
	loc := f.Location()
	// Tuesday 2026-03-03 at 01:20: T1's 25:30 call at S3 on Monday's service.
	at := time.Date(2026, 3, 3, 1, 20, 0, 0, loc)
	evs, err := f.Departures(DepartureQuery{StopID: "S3", At: at, Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 {
		t.Fatalf("departures = %+v", evs)
	}
	e := evs[0]
	if e.ServiceDate != "2026-03-02" || e.DepartureSeconds != 25*3600+30*60 {
		t.Fatalf("service date/seconds = %s %d", e.ServiceDate, e.DepartureSeconds)
	}
	if e.MinutesAway != 10 {
		t.Fatalf("minutes away = %d", e.MinutesAway)
	}
}

func TestRouteFilter(t *testing.T) {
	f := buildFixture(t)
	loc := f.Location()
	at := time.Date(2026, 3, 2, 8, 0, 0, 0, loc)
	// S2 is served by R1 (10) and R2 (A); ask only for R2's calls. R2 is
	// weekend-only, so Monday gives nothing unless the ask is for arrivals...
	evs, err := f.Departures(DepartureQuery{StopID: "S2", At: at, Window: time.Hour, Route: "10", Mode: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("route 10 calls = %+v", evs)
	}
	for _, e := range evs {
		if e.RouteShortName != "10" {
			t.Fatalf("route filter let %q through", e.RouteShortName)
		}
	}
	evs, err = f.Departures(DepartureQuery{StopID: "S2", At: at, Window: time.Hour, Route: "A", Mode: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 {
		t.Fatalf("weekend route on a monday = %+v", evs)
	}
}

func TestWeekendService(t *testing.T) {
	f := buildFixture(t)
	loc := f.Location()
	// Saturday 2026-03-07 at 08:50: only the weekend rail runs.
	at := time.Date(2026, 3, 7, 8, 50, 0, 0, loc)
	evs, err := f.Departures(DepartureQuery{StopID: "S1", At: at, Window: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].TripID != "T2" || evs[0].RouteTypeName != "subway" {
		t.Fatalf("weekend departures = %+v", evs)
	}
	// A Monday at the same hour has the bus instead.
	at = time.Date(2026, 3, 2, 8, 50, 0, 0, loc)
	evs, err = f.Departures(DepartureQuery{StopID: "S1", At: at, Window: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 {
		t.Fatalf("monday after the last bus = %+v", evs)
	}
}

func TestCalendarDatesException(t *testing.T) {
	dir := t.TempDir()
	// Reuse the fixture, then add a holiday exception that cancels WK and adds
	// a one-off service.
	src := fixture(t)
	zr, err := zip.OpenReader(filepath.Join(src, fileZip))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out, err := os.Create(filepath.Join(dir, fileZip))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "calendar_dates.txt" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, f.UncompressedSize64)
		if _, err := rc.Read(buf); err != nil && err.Error() != "EOF" {
			t.Fatal(err)
		}
		rc.Close()
		if _, err := w.Write(buf); err != nil {
			t.Fatal(err)
		}
	}
	// 2026-03-02 is a Monday in the fixture's calendar; cancel it and run the
	// weekend service instead, as a holiday timetable would.
	w, _ := zw.Create("calendar_dates.txt")
	if _, err := w.Write([]byte("service_id,date,exception_type\nWK,20260302,2\nWE,20260302,1\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(dir, true); err != nil {
		t.Fatal(err)
	}
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	at := time.Date(2026, 3, 2, 8, 50, 0, 0, f.Location())
	evs, err := f.Departures(DepartureQuery{StopID: "S1", At: at, Window: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].TripID != "T2" {
		t.Fatalf("holiday departures = %+v", evs)
	}
}

func TestFeedTimezoneFromAgency(t *testing.T) {
	f := buildFixture(t)
	if f.Meta.Timezone != "America/Los_Angeles" {
		t.Fatalf("timezone = %q", f.Meta.Timezone)
	}
	if f.Location().String() != "America/Los_Angeles" {
		t.Fatalf("location = %s", f.Location())
	}
}

func TestNaturalLess(t *testing.T) {
	cases := [][2]string{{"2", "10"}, {"9", "10"}, {"10", "10A"}, {"1", "2"}}
	for _, c := range cases {
		if !naturalLess(c[0], c[1]) {
			t.Fatalf("%q should sort before %q", c[0], c[1])
		}
	}
	if naturalLess("10", "2") {
		t.Fatal("10 should not sort before 2")
	}
}
