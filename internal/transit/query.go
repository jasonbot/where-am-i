package transit

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// Feed is a cached, indexed GTFS feed open for queries.
type Feed struct {
	Dir  string
	Meta Meta

	Stops     []Stop
	Routes    []Route
	Services  []Service
	Headsigns []string

	// Stamp is the index's build stamp (meta.json's mtime), so a caller can
	// tell whether an open feed is still current.
	Stamp time.Time

	trips []Trip
	// idx is the raw stop_times.idx table: per stop, a uint64 offset and a
	// uint32 count into stop_times.bin.
	idx []byte
	bin *os.File
	loc *time.Location

	mu      sync.Mutex
	stopBy  map[string]int32
	tripIDs []string
	loaded  bool

	// The route-planning tables, loaded on first use: patterns is every stop
	// sequence a route runs, tripPattern says which one a trip takes, and the
	// trip and transfer tables are opened as files and read by offset.
	patMu       sync.Mutex
	patterns    []Pattern
	patIdx      []byte
	patTrips    []byte
	tripPattern []uint32
	tripAtIdx   []byte
	tripAt      *os.File
	trIdx       []byte
	trFile      *os.File
}

// Open loads a built index. It fails if the feed has not been fetched and built
// yet, which is what tells the caller to Fetch and Build first.
func Open(dir string) (*Feed, error) {
	meta, err := readMeta(filepath.Join(dir, fileMeta))
	if err != nil {
		return nil, err
	}
	f := &Feed{Dir: dir, Meta: meta}
	if st, err := os.Stat(filepath.Join(dir, fileMeta)); err == nil {
		f.Stamp = st.ModTime()
	}
	if err := readJSONFile(filepath.Join(dir, fileStops), &f.Stops); err != nil {
		return nil, err
	}
	if err := readJSONFile(filepath.Join(dir, fileRoutes), &f.Routes); err != nil {
		return nil, err
	}
	if err := readJSONFile(filepath.Join(dir, fileServices), &f.Services); err != nil {
		return nil, err
	}
	if err := readJSONFile(filepath.Join(dir, fileHeadsigns), &f.Headsigns); err != nil {
		return nil, err
	}
	tb, err := os.ReadFile(filepath.Join(dir, fileTrips))
	if err != nil {
		return nil, err
	}
	if len(tb)%tripRecordBytes != 0 {
		return nil, fmt.Errorf("transit: %s is truncated", fileTrips)
	}
	f.trips = make([]Trip, len(tb)/tripRecordBytes)
	for i := range f.trips {
		b := tb[i*tripRecordBytes:]
		f.trips[i] = Trip{
			Route:     binary.LittleEndian.Uint16(b[0:]),
			Service:   binary.LittleEndian.Uint16(b[2:]),
			Headsign:  binary.LittleEndian.Uint16(b[4:]),
			Direction: b[6],
		}
	}
	if f.idx, err = os.ReadFile(filepath.Join(dir, fileStopTimesIdx)); err != nil {
		return nil, err
	}
	if len(f.idx) != len(f.Stops)*stopIndexBytes {
		return nil, fmt.Errorf("transit: %s does not match the stop table", fileStopTimesIdx)
	}
	f.bin, err = os.Open(filepath.Join(dir, fileStopTimes))
	if err != nil {
		return nil, err
	}
	f.loc = time.UTC
	if meta.Timezone != "" {
		if l, err := time.LoadLocation(meta.Timezone); err == nil {
			f.loc = l
		}
	}
	return f, nil
}

// Close releases the files the feed holds open.
func (f *Feed) Close() error {
	var err error
	if f.bin != nil {
		err = f.bin.Close()
	}
	f.patMu.Lock()
	if f.tripAt != nil {
		if cerr := f.tripAt.Close(); err == nil {
			err = cerr
		}
		f.tripAt = nil
	}
	if f.trFile != nil {
		if cerr := f.trFile.Close(); err == nil {
			err = cerr
		}
		f.trFile = nil
	}
	f.patMu.Unlock()
	return err
}

func readJSONFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Location is the feed's timezone, which every time in it is read in.
func (f *Feed) Location() *time.Location { return f.loc }
// agencyName is how a leg names the operator it rides: the feed's own name
// where the GTFS agency.txt gave one, else the catalog's provider name. Plenty
// of feeds carry no name at all, so this is not always distinct between two
// feeds; SourceID is.
func (f *Feed) agencyName() string {
	if f.Meta.Name != "" {
		return f.Meta.Name
	}
	return f.Meta.Provider
}


// StopIndex returns a stop's position in the stop table.
func (f *Feed) StopIndex(id string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopBy == nil {
		f.stopBy = make(map[string]int32, len(f.Stops))
		for i, s := range f.Stops {
			f.stopBy[s.ID] = int32(i)
		}
	}
	i, ok := f.stopBy[id]
	return int(i), ok
}

// TripIDs loads the trip id table on first use. Only a departures query needs
// it, and only to name the trip.
func (f *Feed) TripIDs() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loaded {
		return f.tripIDs, nil
	}
	b, err := os.ReadFile(filepath.Join(f.Dir, fileTripIDs))
	if err != nil {
		return nil, err
	}
	if len(b) > 0 {
		f.tripIDs = strings.Split(string(b), "\n")
	}
	f.loaded = true
	return f.tripIDs, nil
}

// block reads one stop's rows.
func (f *Feed) block(stopIdx int) ([]StopTime, error) {
	if stopIdx < 0 || stopIdx >= len(f.Stops) {
		return nil, nil
	}
	b := f.idx[stopIdx*stopIndexBytes:]
	off := int64(binary.LittleEndian.Uint64(b[0:]))
	n := int(binary.LittleEndian.Uint32(b[8:]))
	if n == 0 {
		return nil, nil
	}
	buf := make([]byte, n*stopTimeBytes)
	if _, err := f.bin.ReadAt(buf, off); err != nil {
		return nil, err
	}
	out := make([]StopTime, n)
	for i := range out {
		r := buf[i*stopTimeBytes:]
		out[i] = StopTime{
			Trip:      binary.LittleEndian.Uint32(r[0:]),
			Arrival:   int32(binary.LittleEndian.Uint32(r[4:])),
			Departure: int32(binary.LittleEndian.Uint32(r[8:])),
			Sequence:  binary.LittleEndian.Uint16(r[12:]),
			Pickup:    r[14],
			Dropoff:   r[15],
		}
	}
	return out, nil
}

// StopQuery finds stops in a feed. Text, Point and BBox may be combined.
type StopQuery struct {
	Text    string
	Point   *[2]float64 // lon, lat
	RadiusM float64
	BBox    *geo.Rect
	Limit   int
}

// StopHit is one stop with its distance when a point was given.
type StopHit struct {
	Stop
	DistanceM float64 `json:"distance_m,omitempty"`
}

// FindStops returns the stops matching q.
func (f *Feed) FindStops(q StopQuery) []StopHit {
	terms := strings.Fields(strings.ToLower(q.Text))
	var hits []StopHit
	for i := range f.Stops {
		s := f.Stops[i]
		if len(terms) > 0 {
			hay := strings.ToLower(s.Name + " " + s.Code + " " + s.ID)
			ok := true
			for _, t := range terms {
				if !strings.Contains(hay, t) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		hit := StopHit{Stop: s}
		if q.Point != nil {
			d := geo.DistanceM(q.Point[0], q.Point[1], s.Lon, s.Lat)
			if q.RadiusM > 0 && d > q.RadiusM {
				continue
			}
			hit.DistanceM = d
		}
		if q.BBox != nil {
			if s.Lon < q.BBox.XMin || s.Lon > q.BBox.XMax || s.Lat < q.BBox.YMin || s.Lat > q.BBox.YMax {
				continue
			}
		}
		hits = append(hits, hit)
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if q.Point != nil && hits[i].DistanceM != hits[j].DistanceM {
			return hits[i].DistanceM < hits[j].DistanceM
		}
		if hits[i].Name != hits[j].Name {
			return hits[i].Name < hits[j].Name
		}
		return hits[i].ID < hits[j].ID
	})
	if q.Limit > 0 && len(hits) > q.Limit {
		hits = hits[:q.Limit]
	}
	return hits
}

// Line is one route serving a stop, with what it does there: pick up, drop off,
// or both.
type Line struct {
	RouteID   string `json:"route_id"`
	ShortName string `json:"short_name,omitempty"`
	LongName  string `json:"long_name,omitempty"`
	Label     string `json:"label"`
	Type      int    `json:"route_type"`
	TypeName  string `json:"route_type_name"`
	Color     string `json:"color,omitempty"`
	// Headsigns are the destinations this stop sees for the route.
	Headsigns []string `json:"headsigns,omitempty"`
	// Pickup and Dropoff are false when every trip of the route only drops off
	// (or only picks up) here.
	Pickup    bool `json:"pickup"`
	Dropoff   bool `json:"dropoff"`
	TripsHere int  `json:"trips_here"`
}

// Lines summarises the routes calling at a stop. Two trips of the same route are
// one line no matter how many times a day it runs.
func (f *Feed) Lines(stopIdx int) ([]Line, error) {
	block, err := f.block(stopIdx)
	if err != nil {
		return nil, err
	}
	type agg struct {
		pickup, dropoff bool
		trips           int
		heads           map[string]bool
	}
	byRoute := make(map[uint16]*agg)
	for _, st := range block {
		if int(st.Trip) >= len(f.trips) {
			continue
		}
		rt := f.trips[st.Trip].Route
		a := byRoute[rt]
		if a == nil {
			a = &agg{heads: make(map[string]bool)}
			byRoute[rt] = a
		}
		a.trips++
		if st.Pickup == 0 {
			a.pickup = true
		}
		if st.Dropoff == 0 {
			a.dropoff = true
		}
		if hs := f.headsignOf(st.Trip); hs != "" {
			a.heads[hs] = true
		}
	}
	out := make([]Line, 0, len(byRoute))
	for rt, a := range byRoute {
		if int(rt) >= len(f.Routes) {
			continue
		}
		r := f.Routes[rt]
		l := Line{
			RouteID: r.ID, ShortName: r.ShortName, LongName: r.LongName,
			Label: r.Label(), Type: r.Type, TypeName: RouteTypeName(r.Type),
			Color: r.Color, Pickup: a.pickup, Dropoff: a.dropoff, TripsHere: a.trips,
		}
		for h := range a.heads {
			l.Headsigns = append(l.Headsigns, h)
		}
		sort.Strings(l.Headsigns)
		out = append(out, l)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ShortName != out[j].ShortName {
			return naturalLess(out[i].ShortName, out[j].ShortName)
		}
		return out[i].RouteID < out[j].RouteID
	})
	return out, nil
}

func (f *Feed) headsignOf(trip uint32) string {
	if int(trip) >= len(f.trips) {
		return ""
	}
	h := f.trips[trip].Headsign
	if int(h) >= len(f.Headsigns) {
		return ""
	}
	return f.Headsigns[h]
}

// naturalLess orders "2" before "10", which is how route numbers are read.
func naturalLess(a, b string) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		da, db := a[i] >= '0' && a[i] <= '9', b[j] >= '0' && b[j] <= '9'
		if da && db {
			si, sj := i, j
			for i < len(a) && a[i] >= '0' && a[i] <= '9' {
				i++
			}
			for j < len(b) && b[j] >= '0' && b[j] <= '9' {
				j++
			}
			x := strings.TrimLeft(a[si:i], "0")
			y := strings.TrimLeft(b[sj:j], "0")
			if len(x) != len(y) {
				return len(x) < len(y)
			}
			if x != y {
				return x < y
			}
			continue
		}
		if a[i] != b[j] {
			return a[i] < b[j]
		}
		i++
		j++
	}
	if (len(a) - i) != (len(b) - j) {
		return len(a)-i < len(b)-j
	}
	return a < b
}

// DepartureQuery asks what leaves (or reaches) a stop from a moment on.
type DepartureQuery struct {
	StopID string
	// At is the moment to look from. Zero means now. It is read in the feed's
	// timezone when it carries none.
	At time.Time
	// Window is how far ahead to look; zero means 90 minutes.
	Window time.Duration
	Limit  int
	// Mode is "departures" (the default: services that pick up here),
	// "arrivals" (services that drop off here) or "all".
	Mode string
	// Route keeps only one line's calls: its route id, its short name ("38") or
	// its long name.
	Route string
}

// Event is one scheduled call at a stop.
type Event struct {
	StopID         string `json:"stop_id"`
	StopName       string `json:"stop_name"`
	RouteID        string `json:"route_id"`
	RouteShortName string `json:"route_short_name,omitempty"`
	RouteLongName  string `json:"route_long_name,omitempty"`
	RouteLabel     string `json:"route_label"`
	RouteType      int    `json:"route_type"`
	RouteTypeName  string `json:"route_type_name"`
	Color          string `json:"color,omitempty"`
	Headsign       string `json:"headsign,omitempty"`
	DirectionID    int    `json:"direction_id"`
	TripID         string `json:"trip_id,omitempty"`
	ServiceID      string `json:"service_id"`
	ServiceDate    string `json:"service_date"`
	// Arrival and Departure are absolute instants, in the feed's timezone.
	Arrival   time.Time `json:"arrival"`
	Departure time.Time `json:"departure"`
	// ArrivalSeconds and DepartureSeconds are seconds past midnight of the
	// service date, so 25:30 reads as 91800.
	ArrivalSeconds   int `json:"arrival_seconds"`
	DepartureSeconds int `json:"departure_seconds"`
	// MinutesAway is how long from the query moment to whichever of the two
	// the rider acts on.
	MinutesAway int `json:"minutes_away"`
	// Pickup and Dropoff say what a rider may do here: a drop-off-only call
	// cannot be boarded, and an app must not offer it as a departure.
	Pickup  bool `json:"pickup"`
	Dropoff bool `json:"dropoff"`
	// StopSequence is the call's position on the trip.
	StopSequence int `json:"stop_sequence"`
}

// Departures returns the scheduled calls at a stop from the query moment on,
// soonest first.
func (f *Feed) Departures(q DepartureQuery) ([]Event, error) {
	stopIdx, ok := f.StopIndex(q.StopID)
	if !ok {
		return nil, fmt.Errorf("%w: stop %q is not in this feed (feed has %d stops)", ErrNotFound, q.StopID, len(f.Stops))
	}
	at := q.At
	if at.IsZero() {
		at = time.Now()
	}
	at = at.In(f.loc)
	window := q.Window
	if window <= 0 {
		window = 90 * time.Minute
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	mode := strings.ToLower(strings.TrimSpace(q.Mode))
	if mode == "" {
		mode = "departures"
	}
	route := strings.ToLower(strings.TrimSpace(q.Route))
	block, err := f.block(stopIdx)
	if err != nil {
		return nil, err
	}
	stop := f.Stops[stopIdx]
	tripIDs, err := f.TripIDs()
	if err != nil {
		return nil, err
	}

	// A GTFS service date is a local midnight; a trip with a 25:30 time still
	// belongs to the previous date, so look at yesterday, today and tomorrow.
	midnight := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, f.loc)
	var out []Event
	for _, dayOff := range []int{-1, 0, 1} {
		date := midnight.AddDate(0, 0, dayOff)
		active := f.activeServices(date)
		if len(active) == 0 {
			continue
		}
		for _, st := range block {
			if int(st.Trip) >= len(f.trips) {
				continue
			}
			trip := f.trips[st.Trip]
			if !active[trip.Service] {
				continue
			}
			arr := date.Add(time.Duration(st.Arrival) * time.Second)
			dep := date.Add(time.Duration(st.Departure) * time.Second)
			// The rider's moment: boarding time leaving, alighting time arriving.
			when := dep
			if st.Pickup != 0 {
				when = arr
			}
			if when.Before(at) || when.After(at.Add(window)) {
				continue
			}
			pickup, dropoff := st.Pickup == 0, st.Dropoff == 0
			switch mode {
			case "departures":
				if !pickup {
					continue
				}
			case "arrivals":
				if !dropoff {
					continue
				}
			case "all":
				if !pickup && !dropoff {
					continue
				}
			}
			if int(trip.Route) >= len(f.Routes) {
				continue
			}
			rt := f.Routes[trip.Route]
			if route != "" && !routeMatches(rt, route) {
				continue
			}
			svc := ""
			if int(trip.Service) < len(f.Services) {
				svc = f.Services[trip.Service].ID
			}
			ev := Event{
				StopID: stop.ID, StopName: stop.Name,
				RouteID: rt.ID, RouteShortName: rt.ShortName, RouteLongName: rt.LongName,
				RouteLabel: rt.Label(), RouteType: rt.Type, RouteTypeName: RouteTypeName(rt.Type),
				Color:       rt.Color,
				Headsign:    f.headsignOf(st.Trip),
				DirectionID: int(trip.Direction),
				ServiceID:   svc,
				ServiceDate: date.Format("2006-01-02"),
				Arrival:     arr, Departure: dep,
				ArrivalSeconds: int(st.Arrival), DepartureSeconds: int(st.Departure),
				MinutesAway: int(math.Round(when.Sub(at).Minutes())),
				Pickup:      pickup, Dropoff: dropoff,
				StopSequence: int(st.Sequence),
			}
			if int(st.Trip) < len(tripIDs) {
				ev.TripID = tripIDs[st.Trip]
			}
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		ta, tb := a.Departure, b.Departure
		if a.Arrival.Before(ta) {
			ta = a.Arrival
		}
		if b.Arrival.Before(tb) {
			tb = b.Arrival
		}
		if !ta.Equal(tb) {
			return ta.Before(tb)
		}
		if a.RouteShortName != b.RouteShortName {
			return naturalLess(a.RouteShortName, b.RouteShortName)
		}
		return a.TripID < b.TripID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// routeMatches reports whether a route is the one a query named, by id, short
// name, long name, or the label the stop listing shows.
func routeMatches(r Route, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" {
		return true
	}
	for _, v := range []string{r.ID, r.ShortName, r.LongName, r.Label()} {
		if v != "" && strings.ToLower(v) == want {
			return true
		}
	}
	return false
}

// activeServices is the set of service ids running on one date, calendar.txt
// pattern plus calendar_dates.txt exceptions.
func (f *Feed) activeServices(date time.Time) map[uint16]bool {
	day := date.Year()*10000 + int(date.Month())*100 + date.Day()
	weekday := (int(date.Weekday()) + 6) % 7 // Monday = 0
	active := make(map[uint16]bool, 16)
	for i := range f.Services {
		s := &f.Services[i]
		runs := s.Start != 0 && day >= s.Start && day <= s.End && s.Days[weekday]
		if !runs {
			for _, d := range s.Added {
				if d == day {
					runs = true
					break
				}
			}
		}
		if runs {
			for _, d := range s.Removed {
				if d == day {
					runs = false
					break
				}
			}
		}
		if runs {
			active[uint16(i)] = true
		}
	}
	return active
}
