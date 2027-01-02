package transit

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// The route-planning half of the index: what a depart-after search reads.
//
// stop_times.bin answers "what calls here, soonest first", which is a departure
// board. A journey search needs the other direction ("what comes next on this
// trip"), the shape of the network ("which sequences does this route run"), and
// the walk between two stops, so the build writes a trip-ordered copy of the
// calls plus the patterns and footpaths beside it.

// Transfer is one stop a rider may walk to, and how far it is.
type Transfer struct {
	Stop   int32
	Metres float32
}

// loadPatterns reads the pattern tables once.
func (f *Feed) loadPatterns() error {
	f.patMu.Lock()
	defer f.patMu.Unlock()
	if f.patterns != nil {
		return nil
	}
	if err := readJSONFile(filepath.Join(f.Dir, filePatterns), &f.patterns); err != nil {
		return fmt.Errorf("transit: %s: %w (rebuild the feed with transit_feed rebuild)", filePatterns, err)
	}
	idx, err := os.ReadFile(filepath.Join(f.Dir, filePatternsIdx))
	if err != nil {
		return err
	}
	if len(idx) != len(f.patterns)*patternIndexBytes {
		return fmt.Errorf("transit: %s does not match %s", filePatternsIdx, filePatterns)
	}
	if f.patTrips, err = os.ReadFile(filepath.Join(f.Dir, filePatternTrips)); err != nil {
		return err
	}
	if f.tripAtIdx, err = os.ReadFile(filepath.Join(f.Dir, fileTripAtIdx)); err != nil {
		return err
	}
	if len(f.tripAtIdx) != len(f.trips)*tripIndexBytes {
		return fmt.Errorf("transit: %s does not match the trip table", fileTripAtIdx)
	}
	f.tripAt, err = os.Open(filepath.Join(f.Dir, fileTripAt))
	if err != nil {
		return err
	}
	// tripPattern is derived rather than stored: one pass over the pattern
	// trips is cheaper than another file, and it keeps the two in step.
	f.patIdx = idx
	f.tripPattern = make([]uint32, len(f.trips))
	for i := range f.tripPattern {
		f.tripPattern[i] = invalidPattern
	}
	for pid := range f.patterns {
		for _, t := range f.patternTrips(pid) {
			if int(t) < len(f.tripPattern) {
				f.tripPattern[t] = uint32(pid)
			}
		}
	}
	return nil
}

// invalidPattern marks a trip that shares no stop sequence with another, which
// a search simply never scans.
const invalidPattern = ^uint32(0)

// Patterns returns every stop sequence the feed runs, in a stable order.
func (f *Feed) Patterns() ([]Pattern, error) {
	if err := f.loadPatterns(); err != nil {
		return nil, err
	}
	return f.patterns, nil
}

// patternTrips returns one pattern's trips in departure order. Callers hold no
// lock: the backing bytes are read-only.
func (f *Feed) patternTrips(pid int) []uint32 {
	b := f.patIdx[pid*patternIndexBytes:]
	off := binary.LittleEndian.Uint64(b[0:])
	n := int(binary.LittleEndian.Uint32(b[8:]))
	if int(off)+n*4 > len(f.patTrips) {
		return nil
	}
	out := make([]uint32, n)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(f.patTrips[int(off)+i*4:])
	}
	return out
}

// PatternOf returns a trip's pattern index, or false when the trip has no calls.
func (f *Feed) PatternOf(trip uint32) (int, bool) {
	if err := f.loadPatterns(); err != nil {
		return 0, false
	}
	if int(trip) >= len(f.tripPattern) || f.tripPattern[trip] == invalidPattern {
		return 0, false
	}
	return int(f.tripPattern[trip]), true
}

// TripTimes returns one trip's calls in stop_sequence order.
func (f *Feed) TripTimes(trip uint32) ([]StopTime, error) {
	if f.tripAtIdx == nil {
		if err := f.loadPatterns(); err != nil {
			return nil, err
		}
	}
	if int(trip)*tripIndexBytes >= len(f.tripAtIdx) {
		return nil, fmt.Errorf("transit: trip %d is not in this feed", trip)
	}
	b := f.tripAtIdx[int(trip)*tripIndexBytes:]
	off := int64(binary.LittleEndian.Uint64(b[0:]))
	n := int(binary.LittleEndian.Uint32(b[8:]))
	if n == 0 {
		return nil, nil
	}
	buf := make([]byte, n*stopTimeBytes)
	if _, err := f.tripAt.ReadAt(buf, off); err != nil {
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

// loadTransfers opens the footpath table once.
func (f *Feed) loadTransfers() error {
	f.patMu.Lock()
	defer f.patMu.Unlock()
	if f.trIdx != nil {
		return nil
	}
	idx, err := os.ReadFile(filepath.Join(f.Dir, fileTransfersIdx))
	if err != nil {
		return err
	}
	if len(idx) != len(f.Stops)*transferIndexBytes {
		return fmt.Errorf("transit: %s does not match the stop table", fileTransfersIdx)
	}
	if f.trFile, err = os.Open(filepath.Join(f.Dir, fileTransfers)); err != nil {
		return err
	}
	f.trIdx = idx
	return nil
}

// Transfers returns the stops a rider may walk to from one stop.
func (f *Feed) Transfers(stop int) ([]Transfer, error) {
	if err := f.loadTransfers(); err != nil {
		return nil, err
	}
	if stop < 0 || stop >= len(f.Stops) {
		return nil, nil
	}
	b := f.trIdx[stop*transferIndexBytes:]
	off := int64(binary.LittleEndian.Uint64(b[0:]))
	n := int(binary.LittleEndian.Uint32(b[8:]))
	if n == 0 {
		return nil, nil
	}
	buf := make([]byte, n*transferBytes)
	if _, err := f.trFile.ReadAt(buf, off); err != nil {
		return nil, err
	}
	out := make([]Transfer, n)
	for i := range out {
		r := buf[i*transferBytes:]
		out[i] = Transfer{
			Stop:   int32(binary.LittleEndian.Uint32(r[0:])),
			Metres: math.Float32frombits(binary.LittleEndian.Uint32(r[4:])),
		}
	}
	return out, nil
}

// StopsNear returns the stops within radius of a point, nearest first. A stop
// search is a linear pass over the table, which is a few thousand stops in a
// city feed and well under a millisecond.
func (f *Feed) StopsNear(lon, lat, radiusM float64, limit int) []StopHit {
	hits := make([]StopHit, 0, 16)
	for i := range f.Stops {
		s := f.Stops[i]
		if s.Lat == 0 && s.Lon == 0 {
			continue
		}
		d := geo.DistanceM(lon, lat, s.Lon, s.Lat)
		if radiusM > 0 && d > radiusM {
			continue
		}
		hits = append(hits, StopHit{Stop: s, DistanceM: d})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].DistanceM != hits[j].DistanceM {
			return hits[i].DistanceM < hits[j].DistanceM
		}
		return hits[i].ID < hits[j].ID
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}
