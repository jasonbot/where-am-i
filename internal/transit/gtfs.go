package transit

import (
	"archive/zip"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// The GTFS subset this index keeps. Feeds vary: calendar.txt may be missing
// (some publishers ship only calendar_dates), agency_timezone may be wrong, and
// times may run past midnight ("25:12:00" is 01:12 the next day, on the
// previous service date), so both are handled rather than assumed.

// Agency is one row of agency.txt.
type Agency struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	URL      string `json:"url,omitempty"`
	Timezone string `json:"timezone"`
	Lang     string `json:"lang,omitempty"`
}

// Stop is one row of stops.txt, kept only for location_type 0 (a stop or
// platform) and 1 (a station).
type Stop struct {
	ID         string  `json:"id"`
	Code       string  `json:"code,omitempty"`
	Name       string  `json:"name"`
	Lat        float64 `json:"lat"`
	Lon        float64 `json:"lon"`
	Type       int     `json:"location_type,omitempty"`
	Parent     string  `json:"parent,omitempty"`
	Platform   string  `json:"platform,omitempty"`
	Wheelchair int     `json:"wheelchair,omitempty"`
}

// Route is one row of routes.txt.
type Route struct {
	ID        string `json:"id"`
	AgencyID  string `json:"agency_id,omitempty"`
	ShortName string `json:"short_name,omitempty"`
	LongName  string `json:"long_name,omitempty"`
	Type      int    `json:"route_type"`
	Color     string `json:"color,omitempty"`
	SortOrder int    `json:"sort_order,omitempty"`
}

// Label names a route the way a rider reads it: "38" or "38 - Geary".
func (r Route) Label() string {
	switch {
	case r.ShortName != "" && r.LongName != "":
		return r.ShortName + " - " + r.LongName
	case r.ShortName != "":
		return r.ShortName
	case r.LongName != "":
		return r.LongName
	}
	return r.ID
}

// Service is one row of calendar.txt with the calendar_dates.txt exceptions
// folded in. Dates are YYYYMMDD integers.
type Service struct {
	ID    string `json:"id"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	// Days are Monday..Sunday, the calendar.txt weekly pattern.
	Days [7]bool `json:"days"`
	// Added and Removed are the calendar_dates exceptions, date -> 1 or 2.
	Added   []int `json:"added,omitempty"`
	Removed []int `json:"removed,omitempty"`
}

// Trip is one row of trips.txt, stored compactly because feeds have hundreds of
// thousands of them.
type Trip struct {
	Route     uint16
	Service   uint16
	Headsign  uint16 // index into the headsign table
	Direction uint8
}

// StopTime is one arrival/departure at one stop. Seconds past midnight on the
// service date; over 86400 means the small hours of the next day.
type StopTime struct {
	Trip      uint32
	Arrival   int32
	Departure int32
	Sequence  uint16
	Pickup    uint8 // 0 regular, 1 none, 2 phone, 3 driver
	Dropoff   uint8
}

// routeTypeNames is the GTFS route_type enum, for display.
var routeTypeNames = map[int]string{
	0: "tram", 1: "subway", 2: "rail", 3: "bus", 4: "ferry",
	5: "cable_tram", 6: "aerial_lift", 7: "funicular", 11: "trolleybus",
	12: "monorail",
}

// RouteTypeName names a GTFS route type.
func RouteTypeName(t int) string {
	if n, ok := routeTypeNames[t]; ok {
		return n
	}
	return fmt.Sprintf("type_%d", t)
}

// csvReader opens one member of the feed zip as a CSV reader, skipping the
// UTF-8 BOM some publishers leave and any blank leading lines.
func csvReader(files map[string]*zip.File, name string) (*csv.Reader, func(), bool) {
	f, ok := files[name]
	if !ok {
		return nil, func() {}, false
	}
	rc, err := f.Open()
	if err != nil {
		return nil, func() {}, false
	}
	return csv.NewReader(stripBOM(rc)), func() { rc.Close() }, true
}

// stripBOM drops a UTF-8 byte order mark if the stream starts with one.
func stripBOM(r io.Reader) io.Reader {
	br := &peekReader{r: r}
	return br
}

type peekReader struct {
	r    io.Reader
	done bool
	buf  []byte
}

func (p *peekReader) Read(b []byte) (int, error) {
	if !p.done {
		p.done = true
		var head [3]byte
		n, err := io.ReadFull(p.r, head[:])
		if n == 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF {
			// BOM: drop it.
		} else if n > 0 {
			p.buf = append(p.buf, head[:n]...)
		}
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return 0, err
		}
	}
	if len(p.buf) > 0 {
		n := copy(b, p.buf)
		p.buf = p.buf[n:]
		return n, nil
	}
	return p.r.Read(b)
}

// columns maps header names to their index, so a feeder's column order does not
// matter and a missing column reads as empty.
func columns(r *csv.Reader) (map[string]int, error) {
	head, err := r.Read()
	if err != nil {
		return nil, err
	}
	idx := make(map[string]int, len(head))
	for i, h := range head {
		idx[strings.TrimSpace(strings.ToLower(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	return idx, nil
}

// get returns a field by column name, or "" when the column or row is short.
func get(row []string, idx map[string]int, name string) string {
	i, ok := idx[name]
	if !ok || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}

func atof(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}

func atoi(s string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(s))
	return v
}

// gtfsTime parses a GTFS "H:MM:SS" time into seconds past midnight. Times above
// 24:00 are real: they belong to the previous service day.
func gtfsTime(s string) (int32, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	sec, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, false
	}
	return int32(h*3600 + m*60 + sec), true
}

// gtfsDate parses a GTFS YYYYMMDD date into an integer.
func gtfsDate(s string) int {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return v
}
