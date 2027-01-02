package transit

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// On-disk layout of a cached feed, under <cache>/transit/feeds/mdb-<id>/:
//
//	feed.zip        the GTFS archive as downloaded
//	meta.json       feed metadata, counts and build state
//	stops.json      []Stop
//	routes.json     []Route
//	services.json   []Service, calendar.txt with calendar_dates folded in
//	headsigns.json  []string, the interned trip headsigns
//	trips.bin       per trip: route, service, headsign, direction (8 bytes)
//	stop_times.bin  per stop, contiguous and sorted by departure (16 bytes each)
//	stop_times.idx  per stop: file offset and record count (12 bytes each)
//	trips_at.bin    the same calls, per trip and in stop_sequence order (16 bytes each)
//	trips_at.idx    per trip: file offset and record count (12 bytes each)
//	patterns.json   []Pattern: the ordered stop sequences each route runs
//	patterns.idx    per pattern: where its trips start in pattern_trips.bin (12 bytes)
//	pattern_trips.bin  per pattern, its trips in departure order (4 bytes each)
//	transfers.bin   per stop, the stops a rider may walk to (8 bytes each)
//	transfers.idx   per stop: file offset and count in transfers.bin (12 bytes each)
//
// The index is built once and then read-only, so a departures query loads a few
// megabytes and seeks into stop_times.bin for one stop's rows. A feed with ten
// million stop_times therefore costs a few milliseconds per query, not a scan.
const (
	fileMeta         = "meta.json"
	fileStops        = "stops.json"
	fileRoutes       = "routes.json"
	fileServices     = "services.json"
	fileHeadsigns    = "headsigns.json"
	fileTrips        = "trips.bin"
	fileStopTimes    = "stop_times.bin"
	fileStopTimesIdx = "stop_times.idx"
	fileTripIDs      = "trip_ids.txt"
	fileTripAt       = "trips_at.bin"
	fileTripAtIdx    = "trips_at.idx"
	filePatterns     = "patterns.json"
	filePatternsIdx  = "patterns.idx"
	filePatternTrips = "pattern_trips.bin"
	fileTransfers    = "transfers.bin"
	fileTransfersIdx = "transfers.idx"
	fileZip          = "feed.zip"

	tripRecordBytes    = 8
	stopTimeBytes      = 16
	stopIndexBytes     = 12
	tripIndexBytes     = 12
	patternIndexBytes  = 12
	transferBytes      = 8
	transferIndexBytes = 12
	buckets            = 128

	// indexVersion is bumped when the on-disk tables change shape, so an index
	// built by an older binary is rebuilt rather than misread.
	indexVersion = 2

	// transferMaxM and transferPerStop bound the walking footpaths kept per
	// stop: near stops only, the closest few, because a rider will not walk
	// past six other stops to reach a seventh.
	transferMaxM    = 800.0
	transferPerStop = 8
)

// Meta is the feed's identity and the counts of what was indexed.
type Meta struct {
	SourceID string `json:"source_id"`
	Provider string `json:"provider"`
	Name     string `json:"name,omitempty"`
	FeedURL  string `json:"feed_url"`
	License  string `json:"license,omitempty"`
	// Note says anything surprising about where the zip came from, e.g. that it
	// was assembled from the publisher's own portal because the catalog's
	// snapshot of the feed was stale or gone.
	Note       string    `json:"note,omitempty"`
	Downloaded time.Time `json:"downloaded"`
	BuiltAt    time.Time `json:"built_at"`
	ZipBytes   int64     `json:"zip_bytes"`
	Agencies   []Agency  `json:"agencies"`
	Timezone   string    `json:"timezone"`
	// BBox is the feed's coverage as the catalog declared it, widened to what
	// the stops actually occupy.
	BBox geo.Rect `json:"bounding_box"`
	// ServiceStart and ServiceEnd are the first and last service dates that
	// carry a schedule, as YYYYMMDD.
	ServiceStart int `json:"service_start"`
	ServiceEnd   int `json:"service_end"`
	// IndexVersion is the table layout the index was built with.
	IndexVersion int `json:"index_version"`
	Counts       struct {
		Stops     int `json:"stops"`
		Routes    int `json:"routes"`
		Trips     int `json:"trips"`
		StopTimes int `json:"stop_times"`
		Services  int `json:"services"`
		Patterns  int `json:"patterns"`
	} `json:"counts"`
}

// FeedDir is where one source's feed lives under the transit cache root.
func FeedDir(root, sourceID string) string { return filepath.Join(root, "feeds", sourceID) }

// feedURLs is the download order for one source: the publisher's own URL
// first, because the Mobility Database snapshot trails it by weeks and an
// out-of-date calendar answers nothing, then the snapshot as a fallback for the
// publisher URLs that have rotted. A publisher URL that wants an API key is
// used only when a key is in the environment.
func feedURLs(src Source) []string {
	key := ""
	if src.NeedsKey() {
		key = os.Getenv("WHEREAMI_GTFS_API_KEY")
		if key == "" && src.AuthParam != "" {
			key = os.Getenv("WHEREAMI_GTFS_" + strings.ToUpper(src.AuthParam))
		}
	}
	var out []string
	add := func(u string) {
		if u == "" {
			return
		}
		for _, seen := range out {
			if seen == u {
				return
			}
		}
		out = append(out, u)
	}
	if src.DirectDownload != "" && (!src.NeedsKey() || key != "") {
		u := src.DirectDownload
		if src.NeedsKey() {
			sep := "?"
			if strings.Contains(u, "?") {
				sep = "&"
			}
			u += sep + url.QueryEscape(src.AuthParam) + "=" + url.QueryEscape(key)
		}
		add(u)
	}
	add(src.Latest)
	return out
}

// Fetch downloads the feed zip into dir when it is missing, when refresh is
// set, or when it is older than maxAge (zero means never refetch). It reports
// whether anything was downloaded.
func Fetch(ctx context.Context, src Source, dir string, refresh bool, maxAge time.Duration) (bool, error) {
	path := filepath.Join(dir, fileZip)
	if !refresh {
		if fi, err := os.Stat(path); err == nil {
			if maxAge <= 0 || time.Since(fi.ModTime()) < maxAge {
				return false, nil
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	if _, err := fetchInto(ctx, src, path, nil); err != nil {
		return false, err
	}
	// A new zip invalidates the index; Build reads the zip's mtime.
	os.Remove(filepath.Join(dir, fileMeta))
	return true, nil
}

// EnsureFeed fetches the feed zip if it is missing or stale and builds its
// index, trying each published URL until one yields a readable GTFS archive. It
// reports whether anything was downloaded.
func EnsureFeed(ctx context.Context, src Source, dir string, refresh, rebuild bool, maxAge time.Duration) (Meta, bool, error) {
	if !refresh && !rebuild {
		if meta, err := readMeta(filepath.Join(dir, fileMeta)); err == nil {
			if fi, err := os.Stat(filepath.Join(dir, fileZip)); err == nil &&
				(maxAge <= 0 || time.Since(fi.ModTime()) < maxAge) {
				if meta.IndexVersion == indexVersion {
					return meta, false, nil
				}
				// An index from an older build is rebuilt from the zip already
				// on disk, which is faster than downloading the feed again.
				if m, err := Build(dir, true); err == nil {
					m.SourceID, m.Provider, m.Name = src.ID, src.Provider, src.Name
					m.FeedURL, m.License = meta.FeedURL, meta.License
					if err := writeJSON(filepath.Join(dir, fileMeta), m); err == nil {
						return m, false, nil
					}
				}
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Meta{}, false, err
	}
	var meta Meta
	path := filepath.Join(dir, fileZip)
	feedURL, err := fetchInto(ctx, src, path, func() error {
		os.Remove(filepath.Join(dir, fileMeta))
		m, err := Build(dir, true)
		if err != nil {
			return err
		}
		meta = m
		return nil
	})
	if err != nil {
		return Meta{}, false, err
	}
	meta.SourceID, meta.Provider, meta.Name = src.ID, src.Provider, src.Name
	meta.FeedURL, meta.License = feedURL, src.License
	if p, ok := portalFeeds[src.ID]; ok && feedURL == p.apiURL() {
		meta.Note = p.note()
	}
	if err := writeJSON(filepath.Join(dir, fileMeta), meta); err != nil {
		return Meta{}, true, err
	}
	return meta, true, nil
}

// attempt is one way to get a source's GTFS zip: a URL to download it from, or
// a portal to assemble one out of.
type attempt struct {
	url string
	get func(ctx context.Context, path string) error
}

// attempts lists every way to get src's feed, best first. A portal comes before
// the catalog's URLs because there the publisher serves the current release
// itself, loose and unkeyed, while the catalog's copy of it is a snapshot.
func attempts(src Source) []attempt {
	var out []attempt
	if p, ok := portalFeeds[src.ID]; ok {
		p := p
		out = append(out, attempt{url: p.apiURL(), get: func(ctx context.Context, path string) error {
			_, err := downloadPortal(ctx, p, path)
			return err
		}})
	}
	for _, u := range feedURLs(src) {
		u := u
		out = append(out, attempt{url: u, get: func(ctx context.Context, path string) error {
			return download(ctx, u, path)
		}})
	}
	return out
}

// fetchInto writes src's GTFS zip at path from the first source that yields
// something check accepts, and returns the URL it came from. check runs after
// each download and its error moves the search on to the next source, which
// makes a URL that has rotted and a zip that will not parse the same kind of
// failure.
func fetchInto(ctx context.Context, src Source, path string, check func() error) (string, error) {
	all := attempts(src)
	if len(all) == 0 {
		if src.NeedsKey() {
			return "", fmt.Errorf("%w: transit source %s serves its feed only with an API key: set WHEREAMI_GTFS_%s (get one at %s)",
				ErrNotFound, src.ID, strings.ToUpper(src.AuthParam), src.AuthInfo)
		}
		return "", fmt.Errorf("%w: transit source %s has no feed URL", ErrNotFound, src.ID)
	}
	var lastErr error
	for _, a := range all {
		err := a.get(ctx, path)
		if err == nil && check != nil {
			err = check()
		}
		if err == nil {
			return a.url, nil
		}
		lastErr = err
	}
	return "", lastErr
}

// download writes one URL to path, atomically.
func download(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "whereami (+https://github.com/jasonbot/where-am-i)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("transit: downloading %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("transit: downloading %s: %s", url, resp.Status)
	}
	tmp := path + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("transit: downloading %s: %w", url, err)
	}
	return os.Rename(tmp, path)
}

// Build indexes the feed zip in dir. It is a no-op when an index newer than the
// zip is already there and force is not set.
func Build(dir string, force bool) (Meta, error) {
	zipPath := filepath.Join(dir, fileZip)
	zst, err := os.Stat(zipPath)
	if err != nil {
		return Meta{}, err
	}
	metaPath := filepath.Join(dir, fileMeta)
	if !force {
		if mst, err := os.Stat(metaPath); err == nil && mst.ModTime().After(zst.ModTime()) {
			if m, err := readMeta(metaPath); err == nil && m.IndexVersion == indexVersion {
				return m, nil
			}
		}
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return Meta{}, fmt.Errorf("transit: opening %s: %w", zipPath, err)
	}
	defer zr.Close()

	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[strings.ToLower(filepath.Base(f.Name))] = f
	}

	var meta Meta
	// agency.txt: name, timezone.
	agencies, err := readAgencies(files)
	if err != nil {
		return Meta{}, err
	}
	meta.Agencies = agencies
	if len(agencies) > 0 {
		meta.Timezone = agencies[0].Timezone
	}
	if meta.Timezone == "" {
		meta.Timezone = "UTC"
	}

	// calendar.txt and calendar_dates.txt first, so trips.txt can point at them.
	services, err := readServices(files)
	if err != nil {
		return Meta{}, err
	}

	stops, stopIdx, err := readStops(files)
	if err != nil {
		return Meta{}, err
	}
	routes, routeIdx, err := readRoutes(files)
	if err != nil {
		return Meta{}, err
	}
	trips, tripIDs, headsigns, tripIdx, err := readTrips(files, routeIdx, serviceIndex(services), &services)
	if err != nil {
		return Meta{}, err
	}

	meta.Counts.Stops = len(stops)
	meta.Counts.Routes = len(routes)
	meta.Counts.Trips = len(trips)
	meta.Counts.Services = len(services)

	rows, err := writeStopTimes(dir, files, len(stops), stopIdx, tripIdx)
	if err != nil {
		return Meta{}, err
	}
	if st, err := os.Stat(filepath.Join(dir, fileStopTimes)); err == nil {
		meta.Counts.StopTimes = int(st.Size() / stopTimeBytes)
	}
	// The trip-ordered copy of the same calls, the stop patterns they run on,
	// and the walking links between stops: what a depart-after search reads.
	patterns, err := writePatterns(dir, rows, trips)
	if err != nil {
		return Meta{}, err
	}
	rows = nil
	meta.Counts.Patterns = len(patterns)
	if err := writeTransfers(dir, stops); err != nil {
		return Meta{}, err
	}

	// The coverage the stops actually occupy, for stop-less feeds left alone.
	if len(stops) > 0 {
		box := geo.Rect{XMin: 180, YMin: 90, XMax: -180, YMax: -90}
		for _, s := range stops {
			if s.Lat == 0 && s.Lon == 0 {
				continue
			}
			box.XMin = min(box.XMin, s.Lon)
			box.XMax = max(box.XMax, s.Lon)
			box.YMin = min(box.YMin, s.Lat)
			box.YMax = max(box.YMax, s.Lat)
		}
		if box.XMin <= box.XMax {
			meta.BBox = box
		}
	}
	meta.ServiceStart, meta.ServiceEnd = serviceRange(services)
	meta.IndexVersion = indexVersion
	meta.BuiltAt = time.Now().UTC()
	if fi, err := os.Stat(zipPath); err == nil {
		meta.ZipBytes = fi.Size()
		meta.Downloaded = fi.ModTime().UTC()
	}

	if err := writeJSON(filepath.Join(dir, fileStops), stops); err != nil {
		return Meta{}, err
	}
	if err := writeJSON(filepath.Join(dir, fileRoutes), routes); err != nil {
		return Meta{}, err
	}
	if err := writeJSON(filepath.Join(dir, fileServices), services); err != nil {
		return Meta{}, err
	}
	if err := writeJSON(filepath.Join(dir, fileHeadsigns), headsigns); err != nil {
		return Meta{}, err
	}
	if err := writeTrips(filepath.Join(dir, fileTrips), trips); err != nil {
		return Meta{}, err
	}
	if err := writeAtomic(filepath.Join(dir, fileTripIDs), []byte(strings.Join(tripIDs, "\n"))); err != nil {
		return Meta{}, err
	}
	if err := writeJSON(metaPath, meta); err != nil {
		return Meta{}, err
	}
	return meta, nil
}

// writeJSON writes v atomically, so a half-written index is never read.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadMetaFile reads a built feed's meta.json, for a caller that only wants the
// counts rather than an open feed.
func ReadMetaFile(path string) (Meta, error) { return readMeta(path) }

func readMeta(path string) (Meta, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil {
		return Meta{}, err
	}
	return m, nil
}

func readAgencies(files map[string]*zip.File) ([]Agency, error) {
	r, closef, ok := csvReader(files, "agency.txt")
	if !ok {
		return nil, nil
	}
	defer closef()
	idx, err := columns(r)
	if err != nil {
		return nil, fmt.Errorf("transit: agency.txt: %w", err)
	}
	var out []Agency
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("transit: agency.txt: %w", err)
		}
		a := Agency{
			ID:       get(row, idx, "agency_id"),
			Name:     get(row, idx, "agency_name"),
			URL:      get(row, idx, "agency_url"),
			Timezone: get(row, idx, "agency_timezone"),
			Lang:     get(row, idx, "agency_lang"),
		}
		out = append(out, a)
	}
	return out, nil
}

// readServices folds calendar.txt and calendar_dates.txt into one table.
func readServices(files map[string]*zip.File) ([]Service, error) {
	var out []Service
	byID := make(map[string]int)
	if r, closef, ok := csvReader(files, "calendar.txt"); ok {
		idx, err := columns(r)
		if err != nil {
			closef()
			return nil, fmt.Errorf("transit: calendar.txt: %w", err)
		}
		for {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				closef()
				return nil, fmt.Errorf("transit: calendar.txt: %w", err)
			}
			id := get(row, idx, "service_id")
			if id == "" {
				continue
			}
			s := Service{
				ID:    id,
				Start: gtfsDate(get(row, idx, "start_date")),
				End:   gtfsDate(get(row, idx, "end_date")),
			}
			for i, day := range []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"} {
				s.Days[i] = get(row, idx, day) == "1"
			}
			byID[id] = len(out)
			out = append(out, s)
		}
		closef()
	}
	if r, closef, ok := csvReader(files, "calendar_dates.txt"); ok {
		idx, err := columns(r)
		if err != nil {
			closef()
			return nil, fmt.Errorf("transit: calendar_dates.txt: %w", err)
		}
		for {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				closef()
				return nil, fmt.Errorf("transit: calendar_dates.txt: %w", err)
			}
			id := get(row, idx, "service_id")
			if id == "" {
				continue
			}
			i, ok := byID[id]
			if !ok {
				i = len(out)
				byID[id] = i
				out = append(out, Service{ID: id})
			}
			date := gtfsDate(get(row, idx, "date"))
			switch get(row, idx, "exception_type") {
			case "1":
				out[i].Added = append(out[i].Added, date)
			case "2":
				out[i].Removed = append(out[i].Removed, date)
			}
		}
		closef()
	}
	return out, nil
}

// serviceIndex maps service id to its position, for the trips parse.
func serviceIndex(services []Service) map[string]int {
	m := make(map[string]int, len(services))
	for i, s := range services {
		m[s.ID] = i
	}
	return m
}

// serviceRange is the first and last date any service runs, for the "this feed
// expires" note in results.
func serviceRange(services []Service) (int, int) {
	start, end := 0, 0
	bump := func(v int) {
		if v == 0 {
			return
		}
		if start == 0 || v < start {
			start = v
		}
		if v > end {
			end = v
		}
	}
	for _, s := range services {
		bump(s.Start)
		bump(s.End)
		for _, d := range s.Added {
			bump(d)
		}
	}
	return start, end
}

func readStops(files map[string]*zip.File) ([]Stop, map[string]int32, error) {
	r, closef, ok := csvReader(files, "stops.txt")
	if !ok {
		return nil, nil, fmt.Errorf("transit: feed has no stops.txt")
	}
	defer closef()
	idx, err := columns(r)
	if err != nil {
		return nil, nil, fmt.Errorf("transit: stops.txt: %w", err)
	}
	var out []Stop
	byID := make(map[string]int32, 4096)
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("transit: stops.txt: %w", err)
		}
		id := get(row, idx, "stop_id")
		if id == "" {
			continue
		}
		s := Stop{
			ID:         id,
			Code:       get(row, idx, "stop_code"),
			Name:       get(row, idx, "stop_name"),
			Lat:        atof(get(row, idx, "stop_lat")),
			Lon:        atof(get(row, idx, "stop_lon")),
			Type:       atoi(get(row, idx, "location_type")),
			Parent:     get(row, idx, "parent_station"),
			Platform:   get(row, idx, "platform_code"),
			Wheelchair: atoi(get(row, idx, "wheelchair_boarding")),
		}
		byID[id] = int32(len(out))
		out = append(out, s)
	}
	return out, byID, nil
}

func readRoutes(files map[string]*zip.File) ([]Route, map[string]uint16, error) {
	r, closef, ok := csvReader(files, "routes.txt")
	if !ok {
		return nil, nil, fmt.Errorf("transit: feed has no routes.txt")
	}
	defer closef()
	idx, err := columns(r)
	if err != nil {
		return nil, nil, fmt.Errorf("transit: routes.txt: %w", err)
	}
	var out []Route
	byID := make(map[string]uint16, 512)
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("transit: routes.txt: %w", err)
		}
		id := get(row, idx, "route_id")
		if id == "" {
			continue
		}
		rt := Route{
			ID:        id,
			AgencyID:  get(row, idx, "agency_id"),
			ShortName: get(row, idx, "route_short_name"),
			LongName:  get(row, idx, "route_long_name"),
			Type:      atoi(get(row, idx, "route_type")),
			Color:     get(row, idx, "route_color"),
			SortOrder: atoi(get(row, idx, "route_sort_order")),
		}
		if len(out) >= 1<<16 {
			return nil, nil, fmt.Errorf("transit: %d routes exceeds the 65536 this index holds", len(out))
		}
		byID[id] = uint16(len(out))
		out = append(out, rt)
	}
	return out, byID, nil
}

func readTrips(files map[string]*zip.File, routes map[string]uint16, services map[string]int, serviceList *[]Service) ([]Trip, []string, []string, map[string]uint32, error) {
	r, closef, ok := csvReader(files, "trips.txt")
	if !ok {
		return nil, nil, nil, nil, fmt.Errorf("transit: feed has no trips.txt")
	}
	defer closef()
	idx, err := columns(r)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("transit: trips.txt: %w", err)
	}
	var out []Trip
	var ids []string
	var headsigns []string
	headIdx := make(map[string]uint16, 64)
	byID := make(map[string]uint32, 65536)
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("transit: trips.txt: %w", err)
		}
		id := get(row, idx, "trip_id")
		if id == "" {
			continue
		}
		route, ok := routes[get(row, idx, "route_id")]
		if !ok {
			continue
		}
		service, ok := services[get(row, idx, "service_id")]
		if !ok {
			// A trip on a service neither calendar file declares never runs.
			continue
		}
		if len(out) >= 1<<31 {
			return nil, nil, nil, nil, fmt.Errorf("transit: too many trips")
		}
		var h uint16
		if hs := get(row, idx, "trip_headsign"); hs != "" {
			if i, ok := headIdx[hs]; ok {
				h = i
			} else if len(headsigns) < 1<<16 {
				h = uint16(len(headsigns))
				headIdx[hs] = h
				headsigns = append(headsigns, hs)
			}
		}
		if len(*serviceList) > 1<<16 {
			return nil, nil, nil, nil, fmt.Errorf("transit: %d services exceeds the 65536 this index holds", len(*serviceList))
		}
		byID[id] = uint32(len(out))
		ids = append(ids, id)
		out = append(out, Trip{
			Route:     route,
			Service:   uint16(service),
			Headsign:  h,
			Direction: uint8(atoi(get(row, idx, "direction_id"))),
		})
	}
	return out, ids, headsigns, byID, nil
}

func writeTrips(path string, trips []Trip) error {
	buf := make([]byte, tripRecordBytes*len(trips))
	for i, t := range trips {
		b := buf[i*tripRecordBytes:]
		binary.LittleEndian.PutUint16(b[0:], t.Route)
		binary.LittleEndian.PutUint16(b[2:], t.Service)
		binary.LittleEndian.PutUint16(b[4:], t.Headsign)
		b[6] = t.Direction
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// timed is a stop_time still carrying the stop it belongs to, for bucketing.
type timed struct {
	stop uint32
	StopTime
}

// writeStopTimes walks stop_times.txt once, sorting each stop's rows by
// departure into stop_times.bin and recording where each stop's block starts.
//
// Stops are split into buckets of consecutive index so a bucket holds every row
// of a contiguous set of stops; that keeps the output file in stop order and
// means no row has to be written twice.
func writeStopTimes(dir string, files map[string]*zip.File, nstops int, stopIdx map[string]int32, tripIdx map[string]uint32) ([]timed, error) {
	r, closef, ok := csvReader(files, "stop_times.txt")
	if !ok {
		return nil, fmt.Errorf("transit: feed has no stop_times.txt")
	}
	defer closef()
	idxMap, err := columns(r)
	if err != nil {
		return nil, fmt.Errorf("transit: stop_times.txt: %w", err)
	}
	nb := buckets
	if nstops < nb {
		nb = max(1, nstops)
	}
	bucketOf := func(stop uint32) int {
		if nb == 1 {
			return 0
		}
		b := int(int64(stop) * int64(nb) / int64(nstops))
		if b >= nb {
			b = nb - 1
		}
		return b
	}
	bucketset := make([][]timed, nb)
	var all []timed
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("transit: stop_times.txt: %w", err)
		}
		tid := get(row, idxMap, "trip_id")
		trip, ok := tripIdx[tid]
		if !ok {
			continue
		}
		sid := get(row, idxMap, "stop_id")
		si, ok := stopIdx[sid]
		if !ok {
			continue
		}
		arr, okArr := gtfsTime(get(row, idxMap, "arrival_time"))
		dep, okDep := gtfsTime(get(row, idxMap, "departure_time"))
		switch {
		case okArr && !okDep:
			dep = arr
		case okDep && !okArr:
			arr = dep
		case !okArr && !okDep:
			continue
		}
		rec := timed{
			stop: uint32(si),
			StopTime: StopTime{
				Trip:      trip,
				Arrival:   arr,
				Departure: dep,
				Sequence:  uint16(atoi(get(row, idxMap, "stop_sequence"))),
				Pickup:    uint8(atoi(get(row, idxMap, "pickup_type"))),
				Dropoff:   uint8(atoi(get(row, idxMap, "dropoff_type"))),
			},
		}
		bucketset[bucketOf(rec.stop)] = append(bucketset[bucketOf(rec.stop)], rec)
		all = append(all, rec)
	}

	binPath := filepath.Join(dir, fileStopTimes)
	tmp := binPath + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	defer func() {
		out.Close()
		os.Remove(tmp)
	}()
	index := make([]byte, nstops*stopIndexBytes)
	var offset uint64
	recBuf := make([]byte, 4096*stopTimeBytes)
	for _, bucket := range bucketset {
		if len(bucket) == 0 {
			continue
		}
		sort.Slice(bucket, func(i, j int) bool {
			a, b := bucket[i], bucket[j]
			if a.stop != b.stop {
				return a.stop < b.stop
			}
			if a.Departure != b.Departure {
				return a.Departure < b.Departure
			}
			if a.Trip != b.Trip {
				return a.Trip < b.Trip
			}
			return a.Sequence < b.Sequence
		})
		// Replace the duplicates probe with a single pass: each stop's block is
		// contiguous now, so offsets fall out of the sorted order.
		for i := 0; i < len(bucket); {
			stop := bucket[i].stop
			j := i
			for j < len(bucket) && bucket[j].stop == stop {
				j++
			}
			block := bucket[i:j]
			n := j - i
			b := index[int(stop)*stopIndexBytes:]
			binary.LittleEndian.PutUint64(b[0:], offset)
			binary.LittleEndian.PutUint32(b[8:], uint32(n))
			if err := writeStopTimeBlock(out, block, recBuf); err != nil {
				return nil, err
			}
			offset += uint64(n) * stopTimeBytes
			i = j
		}
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, binPath); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, fileStopTimesIdx), index); err != nil {
		return nil, err
	}
	return all, nil
}

// writeStopTimeBlock writes one stop's sorted rows.
func writeStopTimeBlock(w io.Writer, block []timed, buf []byte) error {
	// Write in chunks of a few thousand records to keep the syscall count low.
	const chunk = 4096
	for start := 0; start < len(block); start += chunk {
		end := min(start+chunk, len(block))
		b := buf[:0]
		for _, t := range block[start:end] {
			b = binary.LittleEndian.AppendUint32(b, t.Trip)
			b = binary.LittleEndian.AppendUint32(b, uint32(t.Arrival))
			b = binary.LittleEndian.AppendUint32(b, uint32(t.Departure))
			b = binary.LittleEndian.AppendUint16(b, t.Sequence)
			b = append(b, t.Pickup, t.Dropoff)
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Pattern is one ordered stop sequence that a route runs: every trip that calls
// at the same stops in the same order shares it. A route has two patterns per
// direction-to-destination pair, not one per trip, so a search that walks
// patterns instead of trips stays small.
type Pattern struct {
	Route uint16 `json:"route"`
	// Direction is 0 or 1 as trips.txt gives it, kept only for display.
	Direction uint8  `json:"direction,omitempty"`
	Headsign  uint16 `json:"headsign,omitempty"`
	// Stops are indices into the stop table, in riding order.
	Stops []int32 `json:"stops"`
}

// writePatterns writes the trip-ordered calls (trips_at.bin), the stop patterns
// and each pattern's trips in departure order. It takes the stop-ordered rows
// writeStopTimes produced and re-sorts them by trip, so a search can read one
// trip's calls forward from wherever it boards.
func writePatterns(dir string, rows []timed, trips []Trip) ([]Pattern, error) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Trip != rows[j].Trip {
			return rows[i].Trip < rows[j].Trip
		}
		return rows[i].Sequence < rows[j].Sequence
	})

	tripAtIdx := make([]byte, len(trips)*tripIndexBytes)
	binPath := filepath.Join(dir, fileTripAt)
	tmp := binPath + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	defer func() {
		out.Close()
		os.Remove(tmp)
	}()

	patterns := make([]Pattern, 0, 4096)
	patByKey := make(map[string]int32, 4096)
	patTrips := make([][]uint32, 0, 4096)
	patFirst := make([][]int32, 0, 4096)
	key := make([]byte, 0, 512)
	recBuf := make([]byte, 4096*stopTimeBytes)

	var offset uint64
	for i := 0; i < len(rows); {
		trip := rows[i].Trip
		j := i
		for j < len(rows) && rows[j].Trip == trip {
			j++
		}
		block := rows[i:j]
		if int(trip) < len(trips) {
			b := tripAtIdx[int(trip)*tripIndexBytes:]
			binary.LittleEndian.PutUint64(b[0:], offset)
			binary.LittleEndian.PutUint32(b[8:], uint32(len(block)))
		}
		if err := writeStopTimeBlock(out, block, recBuf); err != nil {
			return nil, err
		}
		offset += uint64(len(block)) * stopTimeBytes

		// The pattern key is the route and the exact stop sequence, so two
		// routes that share a corridor stay separate lines.
		key = key[:0]
		key = binary.LittleEndian.AppendUint16(key, trips[trip].Route)
		key = binary.LittleEndian.AppendUint32(key, uint32(len(block)))
		for _, r := range block {
			key = binary.LittleEndian.AppendUint32(key, r.stop)
		}
		pid, ok := patByKey[string(key)]
		if !ok {
			stops := make([]int32, len(block))
			for k, r := range block {
				stops[k] = int32(r.stop)
			}
			tr := trips[trip]
			pid = int32(len(patterns))
			patterns = append(patterns, Pattern{Route: tr.Route, Direction: tr.Direction, Headsign: tr.Headsign, Stops: stops})
			patByKey[string(key)] = pid
			patTrips = append(patTrips, nil)
			patFirst = append(patFirst, nil)
		}
		patTrips[pid] = append(patTrips[pid], trip)
		patFirst[pid] = append(patFirst[pid], block[0].Departure)
		i = j
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, binPath); err != nil {
		return nil, err
	}

	// Each pattern's trips in the order they leave the first stop, so a
	// boarding search can scan forward in time.
	idx := make([]byte, len(patterns)*patternIndexBytes)
	var tripsBuf []byte
	var tripOff uint64
	order := make([]int, 0, 64)
	for pid := range patterns {
		tp := patTrips[pid]
		order = order[:0]
		for k := range tp {
			order = append(order, k)
		}
		first := patFirst[pid]
		sort.SliceStable(order, func(a, b int) bool { return first[order[a]] < first[order[b]] })
		b := idx[pid*patternIndexBytes:]
		binary.LittleEndian.PutUint64(b[0:], tripOff)
		binary.LittleEndian.PutUint32(b[8:], uint32(len(tp)))
		for _, k := range order {
			tripsBuf = binary.LittleEndian.AppendUint32(tripsBuf, tp[k])
		}
		tripOff += uint64(len(tp)) * 4
	}
	if err := writeAtomic(filepath.Join(dir, filePatternTrips), tripsBuf); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, filePatternsIdx), idx); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, fileTripAtIdx), tripAtIdx); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(dir, filePatterns), patterns); err != nil {
		return nil, err
	}
	return patterns, nil
}

// writeTransfers writes the walking links between stops: for each stop, its
// parent station (free, they are the same place and a feed keeps platforms
// under it) and the closest few stops within transferMaxM. A search may walk
// these between vehicles, which is how a bus stop on one side of a boulevard
// reaches the rail platform on the other.
func writeTransfers(dir string, stops []Stop) error {
	n := len(stops)
	idx := make([]byte, n*transferIndexBytes)
	// Bucket the stops into a grid of about a kilometre, so a pair search only
	// looks at neighbouring cells.
	const cell = 0.01
	type cellKey struct{ x, y int32 }
	grid := make(map[cellKey][]int32, n/4+1)
	for i := range stops {
		s := stops[i]
		if s.Lat == 0 && s.Lon == 0 {
			continue
		}
		k := cellKey{int32(math.Floor(s.Lon / cell)), int32(math.Floor(s.Lat / cell))}
		grid[k] = append(grid[k], int32(i))
	}
	byID := make(map[string]int32, n)
	for i := range stops {
		byID[stops[i].ID] = int32(i)
	}
	parent := make([]int32, n)
	for i := range parent {
		parent[i] = -1
	}
	for i := range stops {
		if p, ok := byID[stops[i].Parent]; ok && stops[i].Parent != "" {
			parent[i] = p
		}
	}

	type cand struct {
		to int32
		m  float32
	}
	var buf []byte
	var off uint64
	var cands []cand
	for i := range stops {
		s := stops[i]
		cands = cands[:0]
		if parent[i] >= 0 {
			cands = append(cands, cand{to: parent[i], m: 0})
		}
		if !(s.Lat == 0 && s.Lon == 0) {
			cx := int32(math.Floor(s.Lon / cell))
			cy := int32(math.Floor(s.Lat / cell))
			for dy := int32(-1); dy <= 1; dy++ {
				for dx := int32(-1); dx <= 1; dx++ {
					for _, j := range grid[cellKey{cx + dx, cy + dy}] {
						if int(j) == i {
							continue
						}
						// A platform and its station are one place; the parent
						// link above already covers that pair.
						if parent[i] == j || parent[j] == int32(i) {
							continue
						}
						d := geo.DistanceM(s.Lon, s.Lat, stops[j].Lon, stops[j].Lat)
						if d > transferMaxM {
							continue
						}
						cands = append(cands, cand{to: j, m: float32(d)})
					}
				}
			}
		}
		sort.Slice(cands, func(a, b int) bool {
			if cands[a].m != cands[b].m {
				return cands[a].m < cands[b].m
			}
			return cands[a].to < cands[b].to
		})
		if len(cands) > transferPerStop {
			cands = cands[:transferPerStop]
		}
		b := idx[i*transferIndexBytes:]
		binary.LittleEndian.PutUint64(b[0:], off)
		binary.LittleEndian.PutUint32(b[8:], uint32(len(cands)))
		for _, c := range cands {
			buf = binary.LittleEndian.AppendUint32(buf, uint32(c.to))
			buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(c.m))
		}
		off += uint64(len(cands)) * transferBytes
	}
	if err := writeAtomic(filepath.Join(dir, fileTransfers), buf); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, fileTransfersIdx), idx)
}
