package transit

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// routeFixture is a small two-line network: an east-west bus (R1, two trips) and
// a north-south rail (R2, one trip) that meet at a 55 m walk between A5 and C1.
// Every day carries service in 2026, so a test only has to pick a time.
func routeFixture(t *testing.T) *Feed {
	t.Helper()
	return zipFeed(t, map[string]string{
		"agency.txt": "agency_id,agency_name,agency_url,agency_timezone\n" +
			"LM,Test Metro,https://example.com,America/Los_Angeles\n",
		"stops.txt": "stop_id,stop_code,stop_name,stop_lat,stop_lon,location_type,parent_station\n" +
			"A1,,First Ave,34.0500,-118.3000,0,\n" +
			"A2,,Second Ave,34.0500,-118.2900,0,\n" +
			"A3,,Third Ave,34.0500,-118.2800,0,\n" +
			"A4,,Fourth Ave,34.0500,-118.2700,0,\n" +
			"A5,,Fifth Ave,34.0500,-118.2600,0,\n" +
			"C1,,First North,34.0505,-118.2600,0,\n" +
			"C2,,Second North,34.0600,-118.2600,0,\n" +
			"C3,,Third North,34.0700,-118.2600,0,\n" +
			"C4,,Fourth North,34.0800,-118.2600,0,\n" +
			"C5,,Fifth North,34.0900,-118.2600,0,\n",
		"routes.txt": "route_id,agency_id,route_short_name,route_long_name,route_type,route_color\n" +
			"R1,LM,20,East West Bus,3,FF0000\n" +
			"R2,LM,A,North Rail,1,0000FF\n",
		"trips.txt": "route_id,service_id,trip_id,trip_headsign,direction_id\n" +
			"R1,WK,T1,East,0\n" +
			"R1,WK,T2,East,0\n" +
			"R2,WK,T3,North,0\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,08:00:00,08:00:00,A1,1\n" +
			"T1,08:05:00,08:05:00,A2,2\n" +
			"T1,08:10:00,08:10:00,A3,3\n" +
			"T1,08:15:00,08:15:00,A4,4\n" +
			"T1,08:20:00,08:20:00,A5,5\n" +
			"T2,08:40:00,08:40:00,A1,1\n" +
			"T2,08:45:00,08:45:00,A2,2\n" +
			"T2,08:50:00,08:50:00,A3,3\n" +
			"T2,08:55:00,08:55:00,A4,4\n" +
			"T2,09:00:00,09:00:00,A5,5\n" +
			"T3,08:30:00,08:30:00,C1,1\n" +
			"T3,08:38:00,08:38:00,C2,2\n" +
			"T3,08:46:00,08:46:00,C3,3\n" +
			"T3,08:54:00,08:54:00,C4,4\n" +
			"T3,09:02:00,09:02:00,C5,5\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\n" +
			"WK,1,1,1,1,1,1,1,20260101,20261231\n",
	})
}

// zipFeed writes the given GTFS files into a zip, builds the index and opens it.
func zipFeed(t *testing.T, files map[string]string) *Feed {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, fileZip)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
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
	if _, err := Build(dir, true); err != nil {
		t.Fatalf("Build: %v", err)
	}
	feed, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { feed.Close() })
	return feed
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestPatterns checks the index grouped the two bus trips under one pattern and
// kept the rail on its own.
func TestPatterns(t *testing.T) {
	f := routeFixture(t)
	pats, err := f.Patterns()
	if err != nil {
		t.Fatal(err)
	}
	if len(pats) != 2 {
		t.Fatalf("patterns = %d, want 2 (%+v)", len(pats), pats)
	}
	var bus, rail int
	for i := range pats {
		switch f.Routes[pats[i].Route].ShortName {
		case "20":
			bus = i
			if len(pats[i].Stops) != 5 {
				t.Fatalf("bus pattern has %d stops, want 5", len(pats[i].Stops))
			}
			if got := len(f.patternTrips(i)); got != 2 {
				t.Fatalf("bus pattern trips = %d, want 2", got)
			}
		case "A":
			rail = i
			if got := len(f.patternTrips(i)); got != 1 {
				t.Fatalf("rail pattern trips = %d, want 1", got)
			}
		}
	}
	if bus == rail {
		t.Fatal("bus and rail share a pattern")
	}
	// The bus pattern's trips come back in departure order.
	trips := f.patternTrips(bus)
	if f.headsignOf(trips[0]) != "East" || len(trips) != 2 {
		t.Fatalf("unexpected bus trips %v", trips)
	}
	first, err := f.TripTimes(trips[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 5 || first[0].Departure != 8*3600 {
		t.Fatalf("trip 1 calls = %+v", first)
	}
	if _, ok := f.PatternOf(trips[0]); !ok {
		t.Fatal("trip has no pattern")
	}
}

// TestTransfers checks the walk between the two lines is in the footpath table,
// and that it is the close pair only.
func TestTransfers(t *testing.T) {
	f := routeFixture(t)
	a5, _ := f.StopIndex("A5")
	trs, err := f.Transfers(a5)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tr := range trs {
		if f.Stops[tr.Stop].ID == "C1" {
			found = true
			if tr.Metres < 40 || tr.Metres > 70 {
				t.Fatalf("A5 to C1 = %.0f m, want about 55", tr.Metres)
			}
		}
	}
	if !found {
		t.Fatalf("A5 has no footpath to C1: %+v", trs)
	}
}

// TestPlanDirectRide: one bus, no waiting beyond the first stop.
func TestPlanDirectRide(t *testing.T) {
	f := routeFixture(t)
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2800, 34.0500},
		Start:        at(t, "2026-03-02T07:55:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !j.Found || j.Rides != 1 || j.Transfers != 0 {
		t.Fatalf("journey = found %v rides %d transfers %d (%s)", j.Found, j.Rides, j.Transfers, j.Note)
	}
	if got := j.Arrive.Format("15:04"); got != "08:10" {
		t.Fatalf("arrive %s, want 08:10", got)
	}
	var ride *Leg
	for i := range j.Legs {
		if j.Legs[i].Kind == LegRide {
			ride = &j.Legs[i]
		}
	}
	if ride == nil || ride.RouteShort != "20" || ride.FromStopID != "A1" || ride.ToStopID != "A3" {
		t.Fatalf("ride leg = %+v", ride)
	}
	if ride.Stops != 2 {
		t.Fatalf("rode %d stops, want 2", ride.Stops)
	}
}

// TestPlanOneTransfer: bus to rail, with the 55 m walk between them.
func TestPlanOneTransfer(t *testing.T) {
	f := routeFixture(t)
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2600, 34.0800},
		Start:        at(t, "2026-03-02T07:55:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !j.Found || j.Rides != 2 || j.Transfers != 1 {
		t.Fatalf("journey = found %v rides %d transfers %d (%s)", j.Found, j.Rides, j.Transfers, j.Note)
	}
	if got := j.Arrive.Format("15:04"); got != "08:54" {
		t.Fatalf("arrive %s, want 08:54", got)
	}
	// bus, walk, rail, walk.
	var kinds []string
	for _, leg := range j.Legs {
		kinds = append(kinds, leg.Kind)
	}
	want := []string{LegWalk, LegRide, LegWalk, LegRide, LegWalk}
	if len(kinds) != len(want) {
		t.Fatalf("legs = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("legs = %v, want %v", kinds, want)
		}
	}
	if j.Legs[2].Metres <= 0 || j.Legs[2].FromStopID != "A5" || j.Legs[2].ToStopID != "C1" {
		t.Fatalf("transfer walk = %+v", j.Legs[2])
	}
	// The labels must chain: the rail leaves after the walk arrives.
	if j.Legs[3].Start.Before(j.Legs[2].Arrive) {
		t.Fatalf("rail starts %s before the walk ends %s", j.Legs[3].Start, j.Legs[2].Arrive)
	}
	if j.Legs[3].WaitSeconds < 0 {
		t.Fatalf("negative wait %d", j.Legs[3].WaitSeconds)
	}
}

// TestPlanWalkBeatsWaiting: the next bus is twenty minutes out and the walk is
// shorter, so the answer is to walk.
func TestPlanWalkBeatsWaiting(t *testing.T) {
	f := routeFixture(t)
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2895, 34.0500},
		Start:        at(t, "2026-03-02T08:21:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if j.Rides != 0 {
		t.Fatalf("expected to walk, got %d rides arriving %s", j.Rides, j.Arrive)
	}
	if j.Note == "" {
		t.Fatal("a walk-only answer should say why")
	}
}

// TestPlanAccessDefaultReachesStopOverOneKm: the default access walk is 1600 m,
// so an origin a kilometre and a bit from the nearest stop still rides. At
// 800 m it would find nothing, and the trip is too far to walk, so there would
// be no route at all.
func TestPlanAccessDefaultReachesStopOverOneKm(t *testing.T) {
	f := routeFixture(t)
	// 1.16 km west of A1, and 4.9 km from the destination at A5.
	q := RouteQuery{
		From:         [2]float64{-118.3125, 34.0500},
		To:           [2]float64{-118.2600, 34.0500},
		Start:        at(t, "2026-03-02T07:30:00-08:00"),
		MaxTransfers: 2,
	}
	j, err := f.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	if !j.Found || j.Rides != 1 {
		t.Fatalf("default access walk: found %v rides %d (%s)", j.Found, j.Rides, j.Note)
	}
	if got := j.Arrive.Format("15:04"); got != "08:20" {
		t.Fatalf("arrive %s, want 08:20 on the 08:00 bus", got)
	}
	q.AccessM = 800
	j, err = f.Plan(q)
	if err != nil {
		t.Fatal(err)
	}
	if j.Found || len(j.Legs) != 0 {
		t.Fatalf("800 m access walk: found %v with %d legs, want no route", j.Found, len(j.Legs))
	}
	if !strings.Contains(j.Note, "no route") {
		t.Fatalf("note %q should say there is no route", j.Note)
	}
}

// TestPlanNoWalkOnlyPastFourKm: a walk-only answer longer than 4 km is no
// answer: the result carries no legs, and it says why.
func TestPlanNoWalkOnlyPastFourKm(t *testing.T) {
	f := routeFixture(t)
	// Both ends are on stops, but the feed runs out of calendar.
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2600, 34.0900},
		Start:        at(t, "2028-03-02T08:00:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if j.Found || len(j.Legs) != 0 {
		t.Fatalf("want no route, got found %v, %d legs (%s)", j.Found, len(j.Legs), j.Note)
	}
	if !strings.Contains(j.Note, "past the 4 km") {
		t.Fatalf("note %q should say the walk is past the limit", j.Note)
	}
}

// TestPlanDepartAfter: leaving at 08:21 misses the 08:20 bus and the 08:40 one
// still gets there.
func TestPlanDepartAfter(t *testing.T) {
	f := routeFixture(t)
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2600, 34.0500},
		Start:        at(t, "2026-03-02T08:21:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !j.Found || j.Rides != 1 {
		t.Fatalf("journey = found %v rides %d (%s)", j.Found, j.Rides, j.Note)
	}
	if got := j.Arrive.Format("15:04"); got != "09:00" {
		t.Fatalf("arrive %s, want 09:00 on the second bus", got)
	}
	var ride Leg
	for _, leg := range j.Legs {
		if leg.Kind == LegRide {
			ride = leg
		}
	}
	if ride.TripID != "T2" {
		t.Fatalf("rode %s, want T2", ride.TripID)
	}
}

// TestPlanNoServiceOutsideCalendar: a date the feed does not cover finds no
// itinerary and says so, rather than inventing one.
func TestPlanNoServiceOutsideCalendar(t *testing.T) {
	f := routeFixture(t)
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2600, 34.0800},
		Start:        at(t, "2027-03-02T08:00:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if j.Rides != 0 {
		t.Fatalf("expected no vehicle, got %+v", j)
	}
	if !strings.Contains(j.Note, "no itinerary") {
		t.Fatalf("note %q should say there is no itinerary", j.Note)
	}
}

// TestPlanMaxTransfersZero: one vehicle only, so the rail is out of reach but
// the bus alone still answers a bus-route destination.
func TestPlanMaxTransfersZero(t *testing.T) {
	f := routeFixture(t)
	j, err := f.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2600, 34.0500},
		Start:        at(t, "2026-03-02T07:55:00-08:00"),
		MaxTransfers: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if j.Rides != 1 {
		t.Fatalf("rides = %d, want 1", j.Rides)
	}
}

// TestPlanTransferPenalty: a wait shorter than the penalty is not boardable, so
// the search takes the later trip instead of a hair's-breadth connection.
func TestPlanTransferPenalty(t *testing.T) {
	f := routeFixture(t)
	// The bus reaches A5 at 08:20 and the rail leaves C1 at 08:30, so a 15
	// minute penalty still makes it; a two hour one does not.
	tight, err := f.Plan(RouteQuery{
		From:            [2]float64{-118.3000, 34.0500},
		To:              [2]float64{-118.2600, 34.0800},
		Start:           at(t, "2026-03-02T07:55:00-08:00"),
		MaxTransfers:    2,
		TransferPenalty: 2 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tight.Rides == 2 {
		t.Fatalf("a two hour transfer penalty still made the rail: %+v", tight.Legs)
	}
}

// busFeed and railFeed are the same corner split across two publishers, the way
// LA Metro ships its buses and its rail: no feed knows about the other, and the
// stops that meet are 280 m apart.
func busFeed(t *testing.T) *Feed {
	t.Helper()
	return zipFeed(t, map[string]string{
		"agency.txt": "agency_id,agency_name,agency_url,agency_timezone\n" +
			"BUS,Test Bus,https://example.com,America/Los_Angeles\n",
		"stops.txt": "stop_id,stop_code,stop_name,stop_lat,stop_lon\n" +
			"B1,,Bus First,34.0500,-118.3000\n" +
			"B2,,Bus Second,34.0500,-118.2900\n" +
			"B3,,Bus Third,34.0500,-118.2800\n" +
			"B4,,Bus Fourth,34.0500,-118.2700\n" +
			"B5,,Bus Fifth,34.0500,-118.2600\n",
		"routes.txt": "route_id,agency_id,route_short_name,route_long_name,route_type\n" +
			"R1,BUS,20,East West Bus,3\n",
		"trips.txt": "route_id,service_id,trip_id,trip_headsign\n" +
			"R1,WK,BUS1,East\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"BUS1,08:00:00,08:00:00,B1,1\n" +
			"BUS1,08:05:00,08:05:00,B2,2\n" +
			"BUS1,08:10:00,08:10:00,B3,3\n" +
			"BUS1,08:15:00,08:15:00,B4,4\n" +
			"BUS1,08:20:00,08:20:00,B5,5\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\n" +
			"WK,1,1,1,1,1,1,1,20260101,20261231\n",
	})
}

func railFeed(t *testing.T) *Feed {
	t.Helper()
	return zipFeed(t, map[string]string{
		"agency.txt": "agency_id,agency_name,agency_url,agency_timezone\n" +
			"RAIL,Test Rail,https://example.com,America/Los_Angeles\n",
		"stops.txt": "stop_id,stop_code,stop_name,stop_lat,stop_lon\n" +
			"X1,,Rail First,34.0525,-118.2600\n" +
			"X2,,Rail Second,34.0625,-118.2600\n" +
			"X3,,Rail Third,34.0725,-118.2600\n" +
			"X4,,Rail Fourth,34.0825,-118.2600\n",
		"routes.txt": "route_id,agency_id,route_short_name,route_long_name,route_type\n" +
			"R9,RAIL,C,North Rail,1\n",
		"trips.txt": "route_id,service_id,trip_id,trip_headsign\n" +
			"R9,WK,RAIL1,North\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"RAIL1,08:30:00,08:30:00,X1,1\n" +
			"RAIL1,08:40:00,08:40:00,X2,2\n" +
			"RAIL1,08:50:00,08:50:00,X3,3\n" +
			"RAIL1,09:00:00,09:00:00,X4,4\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\n" +
			"WK,1,1,1,1,1,1,1,20260101,20261231\n",
	})
}

// TestNetworkBusAndRail: two feeds, one journey. The bus ends across the street
// from the rail, and neither feed's own footpath table knows about it.
func TestNetworkBusAndRail(t *testing.T) {
	bus, rail := busFeed(t), railFeed(t)
	// The catalog's ids, which are what a ride leg names its feed by. The
	// fixtures carry no GTFS agency name, so without these two legs would be
	// indistinguishable in the journey JSON.
	bus.Meta.SourceID, rail.Meta.SourceID = "mdb-bus", "mdb-rail"
	n, err := NewNetwork([]*Feed{bus, rail})
	if err != nil {
		t.Fatal(err)
	}
	if n.Stops() != 9 {
		t.Fatalf("network has %d stops, want 9", n.Stops())
	}
	j, err := n.Plan(RouteQuery{
		From:         [2]float64{-118.3000, 34.0500},
		To:           [2]float64{-118.2600, 34.0825},
		Start:        at(t, "2026-03-02T07:55:00-08:00"),
		MaxTransfers: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !j.Found || j.Rides != 2 || j.Transfers != 1 {
		t.Fatalf("journey = found %v rides %d transfers %d (%s)", j.Found, j.Rides, j.Transfers, j.Note)
	}
	if got := j.Arrive.Format("15:04"); got != "09:00" {
		t.Fatalf("arrive %s, want 09:00 on the rail", got)
	}
	var rides []Leg
	for _, leg := range j.Legs {
		if leg.Kind == LegRide {
			rides = append(rides, leg)
		}
	}
	if len(rides) != 2 {
		t.Fatalf("rides = %d, want 2", len(rides))
	}
	if rides[0].RouteShort != "20" || rides[1].RouteShort != "C" {
		t.Fatalf("rode %q then %q, want 20 then C", rides[0].RouteShort, rides[1].RouteShort)
	}
	if rides[1].ToStopID != "X4" {
		t.Fatalf("alighted at %s, want X4", rides[1].ToStopID)
	}
	// Each ride says which feed it belongs to, even when both feeds' agency.txt
	// is unnamed.
	if rides[0].SourceID != "mdb-bus" || rides[1].SourceID != "mdb-rail" {
		t.Fatalf("ride source ids = %q then %q, want mdb-bus then mdb-rail", rides[0].SourceID, rides[1].SourceID)
	}
	// The change is a walk between the two feeds' stops.
	var walk Leg
	for _, leg := range j.Legs {
		if leg.Kind == LegWalk && leg.FromStopID == "B5" && leg.ToStopID == "X1" {
			walk = leg
		}
	}
	if walk.Kind == "" {
		t.Fatalf("no cross-feed walk in %+v", j.Legs)
	}
	if walk.Metres < 250 || walk.Metres > 320 {
		t.Fatalf("cross-feed walk = %.0f m, want about 280", walk.Metres)
	}
}

// TestCoalesceWalks: two walks in a row are one stretch on foot, keeping the
// first leg's start and the last one's destination, and a footpath from a stop
// to itself is not a leg at all.
func TestCoalesceWalks(t *testing.T) {
	start := at(t, "2027-01-05T08:00:00-08:00")
	legs := []Leg{
		{Kind: LegWalk, FromName: "origin", ToName: "B3 Market & Fremont entrance", ToStopID: "B3",
			Start: start, Arrive: start.Add(5 * time.Minute), Seconds: 300, Metres: 242},
		{Kind: LegWalk, FromName: "B3 Market & Fremont entrance", ToName: "destination", FromStopID: "B3",
			Start: start.Add(5 * time.Minute), Arrive: start.Add(11 * time.Minute), Seconds: 360, Metres: 536},
		{Kind: LegRide, FromName: "Fremont", ToName: "Eastmont TC", Start: start.Add(12 * time.Minute),
			Arrive: start.Add(30 * time.Minute), Seconds: 1080},
		{Kind: LegWalk, FromName: "Eastmont TC", ToName: "Eastmont TC", FromStopID: "E1", ToStopID: "E1",
			Start: start.Add(30 * time.Minute), Arrive: start.Add(31 * time.Minute), Seconds: 60},
	}

	got := coalesceWalks(legs)
	if len(got) != 2 {
		t.Fatalf("legs = %d, want 2: %+v", len(got), got)
	}
	if got[0].Kind != LegWalk || got[1].Kind != LegRide {
		t.Fatalf("kinds = %q then %q", got[0].Kind, got[1].Kind)
	}
	walk := got[0]
	if walk.FromName != "origin" || walk.ToName != "destination" {
		t.Fatalf("walk runs %q -> %q", walk.FromName, walk.ToName)
	}
	if walk.Metres != 778 {
		t.Fatalf("walk = %.1f m, want 778", walk.Metres)
	}
	if walk.Seconds != 660 || !walk.Arrive.Equal(start.Add(11*time.Minute)) {
		t.Fatalf("walk = %ds, arriving %s", walk.Seconds, walk.Arrive)
	}
}

// TestPlanLegsNeverWalkTwiceInARow is the same rule at the journey's own scale:
// whatever the search finds, no two legs walk back to back and no walk covers
// nothing.
func TestPlanLegsNeverWalkTwiceInARow(t *testing.T) {
	f := routeFixture(t)
	for _, q := range []RouteQuery{
		{From: [2]float64{-118.3000, 34.0500}, To: [2]float64{-118.2600, 34.0800}, Start: at(t, "2026-03-02T07:55:00-08:00"), MaxTransfers: 2},
		{From: [2]float64{-118.3000, 34.0500}, To: [2]float64{-118.2895, 34.0500}, Start: at(t, "2026-03-02T08:21:00-08:00"), MaxTransfers: 2},
	} {
		j, err := f.Plan(q)
		if err != nil {
			t.Fatal(err)
		}
		for i, leg := range j.Legs {
			if leg.Kind != LegWalk {
				continue
			}
			if i > 0 && j.Legs[i-1].Kind == LegWalk {
				t.Fatalf("%v: legs %d and %d both walk", q.To, i-1, i)
			}
			if leg.Metres == 0 && leg.FromStopID == leg.ToStopID && leg.FromName == leg.ToName {
				t.Fatalf("%v: leg %d walks from %s to itself", q.To, i, leg.FromName)
			}
		}
	}
}
