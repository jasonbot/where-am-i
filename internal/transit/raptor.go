package transit

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/jasonbot/where-am-i/internal/geo"
)

// Route planning on the published schedule.
//
// The search is RAPTOR in its round-based form: round k is every stop reachable
// using at most k vehicles. Each round boards one trip per pattern from the
// stops the previous round improved, rides it forward, then relaxes the walking
// footpaths the index keeps between stops. Three or four rounds answer a city
// trip, and the whole thing reads a stop's departure block, a trip's calls and a
// stop's footpaths, so it costs milliseconds rather than the minutes a
// time-expanded Dijkstra over every stop_times row would.
//
// There are no connection tables: riding a trip forward from the row it was
// boarded at is exactly a chain of connections, and it is the same 16-byte rows
// the departures board already reads.
//
// Several feeds are searched as one network, because publishers split a city
// across feeds — LA Metro ships its buses (mdb-29) and its rail (mdb-30)
// separately, and a journey that matters rides both. Stops get a global index;
// a vehicle change between two feeds is a short walk the network builds from the
// stop tables.
//
// Times are absolute instants; a trip's calls are "seconds past local midnight
// of its service date", so the search keeps each candidate service date per
// feed and turns a call into an instant when it compares. That makes yesterday's
// 25:30 call sort after today's 00:30 one, which is what a rider expects at 1
// a.m.

const (
	// DefaultWalkMPS is 2 mph: a pessimistic pace, so the itinerary does not
	// fall apart when the rider is slower than a fit adult.
	DefaultWalkMPS = 0.894
	// DefaultAccessM is how far a rider will walk at each end of a trip. It is
	// generous on purpose: a suburban station is often a kilometre from the
	// houses it serves, and an access walk that stops at 800 m hides the whole
	// BART network from anyone living in the flats.
	DefaultAccessM = 1600.0
	// DefaultAccessSecs is how long a rider will walk to reach the service when
	// a WalkProvider is set: ten minutes, measured on streets rather than in a
	// straight line. The crow-flies AccessM range is the fallback, so this is
	// the tighter of the two budgets in a city and the more honest one in a
	// suburb where the streets wander.
	DefaultAccessSecs = 600.0
	// MaxWalkOnlyM is the longest walk a walk-only answer may be. Past it,
	// "walk the whole way" is not an itinerary and the search says there is
	// none rather than dressing an eight-hour hike up as a route.
	MaxWalkOnlyM = 4000.0
	// DefaultTransferPenalty is the time charged for changing vehicles beyond
	// the walk itself: finding the platform, waiting for the doors.
	DefaultTransferPenalty = 60 * time.Second
	// DefaultMaxTransfers is how many changes a plain query allows.
	DefaultMaxTransfers = 2
	// DefaultWindow bounds how long after the start the search will look, so a
	// Sunday-evening query on a weekday feed returns nothing quickly.
	DefaultWindow = 4 * time.Hour
	// crossFeedM is how close two stops of different feeds must be to count as
	// a place a rider can walk between without the feed saying so.
	crossFeedM = 300.0
	// crossFeedPerStop caps those links per stop.
	crossFeedPerStop = 4
)

// RouteQuery asks for the quickest journey on the published schedule.
type RouteQuery struct {
	// From and To are lon, lat.
	From, To [2]float64
	// Start is when the rider leaves; zero means now.
	Start time.Time
	// MaxTransfers is how many vehicle changes are allowed. Zero is a single
	// vehicle, which is what an unset field means; negative asks for
	// DefaultMaxTransfers.
	MaxTransfers int
	// WalkSpeedMPS is how fast the rider walks; zero means DefaultWalkMPS.
	WalkSpeedMPS float64
	// TransferPenalty is charged on top of the walk when changing vehicles.
	TransferPenalty time.Duration
	// AccessM bounds the walk at each end; zero means DefaultAccessM.
	AccessM float64
	// Walk, when set, prices the walk to and from the stops on the street
	// network instead of by crow-flies.
	Walk WalkProvider
	// AccessSecs is the walking isochrone used to find the stops at each end
	// when Walk is set; zero means DefaultAccessSecs. A search that finds no
	// stop inside it falls back to the AccessM crow-flies range.
	AccessSecs float64
	// MaxAccessStops caps the stops considered at each end, across all feeds,
	// quickest walk first.
	MaxAccessStops int
	// Window bounds the search departure horizon; zero means DefaultWindow.
	Window time.Duration
}

// WalkStop is a stop a search may walk to, in lon/lat.
type WalkStop struct {
	Lon, Lat float64
}

// WalkTime is what one walk to a stop costs. Secs is negative when the walk
// does not reach the stop at all.
type WalkTime struct {
	Secs   float64
	Metres float64
}

// WalkProvider prices the walk from a point to the stops around it. The search
// asks for it twice, once at each end of the journey, and prefers the stops it
// reaches inside the time budget; when it reaches none, or when it has no street
// data to answer with, the crow-flies range takes over.
//
// Implementations must return one result per stop, in the order given, and
// report false from the second return when they cannot answer at all — no walk
// network, no data, a point outside every coverage. A false answer is not an
// error: it is the cue to fall back.
type WalkProvider interface {
	WalkTimes(lon, lat float64, maxSecs float64, stops []WalkStop) ([]WalkTime, bool)
}

// LegKind separates the two things a journey is made of.
const (
	LegWalk = "walk"
	LegRide = "ride"
)

// How an access or egress walk was measured.
const (
	// WalkSourceGraph is a walk priced by the WalkProvider on the streets.
	WalkSourceGraph = "graph"
	// WalkSourceCrow is a crow-flies walk, the fallback when the streets are
	// not at hand or reach nothing.
	WalkSourceCrow = "crow-flies"
)

// Leg is one stretch of a journey: a walk between two points, or a vehicle
// ridden between two stops.
type Leg struct {
	Kind string `json:"kind"`
	// From and To are lon,lat: the stops for a ride, the two points for a walk.
	From, To   [2]float64 `json:"-"`
	FromName   string     `json:"from_name"`
	ToName     string     `json:"to_name"`
	FromStopID string     `json:"from_stop_id,omitempty"`
	ToStopID   string     `json:"to_stop_id,omitempty"`
	Start      time.Time  `json:"start"`
	Arrive     time.Time  `json:"arrive"`
	Seconds    int        `json:"seconds"`
	Metres     float64    `json:"metres"`
	// WaitSeconds is time spent waiting at the boarding stop before this leg
	// moved: for a ride, the gap between arriving and the doors closing.
	WaitSeconds int `json:"wait_seconds,omitempty"`
	// The ride fields.
	RouteID     string `json:"route_id,omitempty"`
	RouteShort  string `json:"route_short_name,omitempty"`
	RouteLong   string `json:"route_long_name,omitempty"`
	RouteLabel  string `json:"route_label,omitempty"`
	RouteType   int    `json:"route_type,omitempty"`
	Headsign    string `json:"headsign,omitempty"`
	TripID      string `json:"trip_id,omitempty"`
	ServiceDate string `json:"service_date,omitempty"`
	// Agency is the feed the vehicle belongs to, when more than one is in play:
	// the feed's own name where it has one, else the catalog's provider name.
	Agency string `json:"agency,omitempty"`
	// SourceID is the feed's catalog id, which is unique even when two feeds
	// carry the same name (or none), so an itinerary can name its operator
	// without guessing at a label.
	SourceID string `json:"source_id,omitempty"`
	Stops    int    `json:"stops,omitempty"`
}

// Journey is one itinerary from a depart-after search.
type Journey struct {
	Legs   []Leg
	Start  time.Time
	Arrive time.Time
	// Seconds is the whole journey, waits included.
	Seconds int
	// Transfers counts vehicle changes; Rides counts vehicles.
	Transfers int
	Rides     int
	// WalkMetres is the total walked, access and egress included.
	WalkMetres float64
	// AccessMetres and EgressMetres are the walks at the ends, measured on the
	// streets when a walk provider priced them and crow-flies otherwise.
	AccessMetres float64
	EgressMetres float64
	// AccessSource and EgressSource say how those walks were measured:
	// WalkSourceGraph when the walk provider priced them, WalkSourceCrow
	// otherwise.
	AccessSource string
	EgressSource string
	// Rounds is how many vehicles the search considered at most.
	Rounds int
	// Found is false when there is no itinerary: nothing in the schedule
	// answers the query, or the only answer would be a walk too long to be
	// one. Legs is empty then, and Note says why.
	Found bool
	Note  string
}

// label is how a stop was reached in one round.
type label struct {
	arr int64 // instant, unix seconds
	// kind is what put the rider here.
	kind uint8
	// from is the stop the walk or access came from, for a walk label.
	from int32
	// The ride fields, for a ride label.
	trip     uint32
	feed     uint8
	board    int32
	boardSeq uint16
	dep      int64 // instant the vehicle left the boarding stop
	dayStart int64 // unix seconds of the ride's service date midnight
	// metres is the walk length, for a walk or access label.
	metres float32
}

const (
	labelNone uint8 = iota
	labelAccess
	labelRide
	labelWalk
)

// Network is one or more feeds searched as a single city.
type Network struct {
	Feeds []*Feed
	// feedOf and stopOf map a global stop index back into a feed.
	feedOf []int32
	stopOf []int32
	first  []int32
	// cross is the walking links between stops of different feeds.
	cross map[int32][]Transfer
	// days holds each feed's candidate service dates and which services run.
	days []feedDays
	// pats is the number of patterns per feed, so a global pattern id can be
	// taken apart again.
	pats []uint32
}

type feedDays struct {
	loc      *time.Location
	midnight []int64
	active   [][]bool
}

// NewNetwork gathers the feeds, numbers their stops and joins their stops that
// are close enough to walk between.
func NewNetwork(feeds []*Feed) (*Network, error) {
	n := &Network{Feeds: feeds, cross: make(map[int32][]Transfer, 64)}
	var off int32
	for i, f := range feeds {
		if err := f.loadPatterns(); err != nil {
			return nil, err
		}
		if err := f.loadTransfers(); err != nil {
			return nil, err
		}
		n.first = append(n.first, off)
		n.pats = append(n.pats, uint32(len(f.patterns)))
		for j := range f.Stops {
			n.feedOf = append(n.feedOf, int32(i))
			n.stopOf = append(n.stopOf, int32(j))
			off++
		}
	}
	n.linkFeeds()
	return n, nil
}

// linkFeeds adds the short walking links between the stops of different feeds:
// the bus stop and the rail station that share a corner. Two feeds never know
// about each other, so the network finds them from the stop tables.
func (n *Network) linkFeeds() {
	if len(n.Feeds) < 2 {
		return
	}
	const cell = 0.005 // about 550 m
	type cellKey struct{ x, y int32 }
	grid := make(map[cellKey][]int32, len(n.feedOf)/4+1)
	keyOf := func(i int32) cellKey {
		s := n.stopOf[i]
		st := n.Feeds[n.feedOf[i]].Stops[s]
		return cellKey{int32(math.Floor(st.Lon / cell)), int32(math.Floor(st.Lat / cell))}
	}
	for i := int32(0); i < int32(len(n.feedOf)); i++ {
		s := n.Feeds[n.feedOf[i]].Stops[n.stopOf[i]]
		if s.Lat == 0 && s.Lon == 0 {
			continue
		}
		k := keyOf(i)
		grid[k] = append(grid[k], i)
	}
	for i := int32(0); i < int32(len(n.feedOf)); i++ {
		a := n.Feeds[n.feedOf[i]].Stops[n.stopOf[i]]
		if a.Lat == 0 && a.Lon == 0 {
			continue
		}
		k := keyOf(i)
		type cand struct {
			to int32
			m  float32
		}
		var cands []cand
		for dy := int32(-1); dy <= 1; dy++ {
			for dx := int32(-1); dx <= 1; dx++ {
				for _, j := range grid[cellKey{k.x + dx, k.y + dy}] {
					if n.feedOf[j] == n.feedOf[i] {
						continue
					}
					b := n.Feeds[n.feedOf[j]].Stops[n.stopOf[j]]
					d := geo.DistanceM(a.Lon, a.Lat, b.Lon, b.Lat)
					if d > crossFeedM {
						continue
					}
					cands = append(cands, cand{to: j, m: float32(d)})
				}
			}
		}
		if len(cands) == 0 {
			continue
		}
		sort.Slice(cands, func(x, y int) bool {
			if cands[x].m != cands[y].m {
				return cands[x].m < cands[y].m
			}
			return cands[x].to < cands[y].to
		})
		if len(cands) > crossFeedPerStop {
			cands = cands[:crossFeedPerStop]
		}
		for _, c := range cands {
			n.cross[i] = append(n.cross[i], Transfer{Stop: c.to, Metres: c.m})
		}
	}
}

// Stops is how many stops the network has.
func (n *Network) Stops() int { return len(n.feedOf) }

// Footpaths returns the stops a rider may walk to from a global stop, in this
// feed and in the others.
func (n *Network) Footpaths(s int32) []Transfer {
	f := n.Feeds[n.feedOf[s]]
	trs, err := f.Transfers(int(n.stopOf[s]))
	var out []Transfer
	if err == nil {
		for _, t := range trs {
			out = append(out, Transfer{Stop: n.first[n.feedOf[s]] + t.Stop, Metres: t.Metres})
		}
	}
	return append(out, n.cross[s]...)
}

// gpat packs a feed and its pattern index into one id.
func (n *Network) gpat(feed int, pat uint32) uint64 { return uint64(feed)<<32 | uint64(pat) }

// Plan finds the quickest journey on the network from q.From to q.To, leaving no
// earlier than q.Start.
func (n *Network) Plan(q RouteQuery) (*Journey, error) {
	walk := q.WalkSpeedMPS
	if walk <= 0 {
		walk = DefaultWalkMPS
	}
	accessM := q.AccessM
	if accessM <= 0 {
		accessM = DefaultAccessM
	}
	// The isochrone is the access walk when there is a walk provider to draw
	// it; without one the crow-flies range is the whole story.
	if q.Walk != nil && q.AccessSecs <= 0 {
		q.AccessSecs = DefaultAccessSecs
	}
	penalty := q.TransferPenalty
	if penalty <= 0 {
		penalty = DefaultTransferPenalty
	}
	window := q.Window
	if window <= 0 {
		window = DefaultWindow
	}
	maxTransfers := q.MaxTransfers
	if maxTransfers < 0 {
		maxTransfers = DefaultMaxTransfers
	}
	maxRounds := maxTransfers + 1
	if maxRounds < 1 {
		maxRounds = 1
	}
	start := q.Start
	if start.IsZero() {
		start = time.Now()
	}
	windowEnd := start.Add(window).Unix()
	startUnix := start.Unix()
	walkSecs := func(metres float64) int64 {
		return int64(math.Round(metres / walk))
	}

	// Each feed has its own timezone and its own calendar, so each gets its own
	// candidate service dates: yesterday's late-night trips are still running,
	// tomorrow's are about to.
	n.days = n.days[:0]
	for _, f := range n.Feeds {
		local := start.In(f.loc)
		midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, f.loc)
		fd := feedDays{loc: f.loc}
		for off := -1; off <= 1; off++ {
			day := midnight.AddDate(0, 0, off)
			fd.midnight = append(fd.midnight, day.Unix())
			acts := f.activeServices(day)
			flags := make([]bool, len(f.Services))
			for i := range flags {
				flags[i] = acts[uint16(i)]
			}
			fd.active = append(fd.active, flags)
		}
		n.days = append(n.days, fd)
	}
	// instanceAfter returns the earliest instant a call leaves at or after t, and
	// the midnight of the service date that call belongs to.
	instanceAfter := func(feed int, trip uint32, secs int32, t int64) (int64, int64, bool) {
		f := n.Feeds[feed]
		if int(trip) >= len(f.trips) {
			return 0, 0, false
		}
		svc := f.trips[trip].Service
		fd := n.days[feed]
		if int(svc) >= len(fd.active[0]) {
			return 0, 0, false
		}
		best, bestDay := int64(0), int64(0)
		found := false
		for j := range fd.midnight {
			if !fd.active[j][svc] {
				continue
			}
			inst := fd.midnight[j] + int64(secs)
			if inst < t || inst > windowEnd {
				continue
			}
			if !found || inst < best {
				best, bestDay, found = inst, fd.midnight[j], true
			}
		}
		return best, bestDay, found
	}

	total := n.Stops()
	tau := make([][]int64, maxRounds+1)
	labels := make([][]label, maxRounds+1)
	for k := range tau {
		tau[k] = make([]int64, total)
		labels[k] = make([]label, total)
		for i := range tau[k] {
			tau[k][i] = math.MaxInt64
		}
	}

	// Access: the stops within walking range of the origin in every feed.
	access, accessSource := n.walkEnd(q, q.From[0], q.From[1], walk, accessM)
	marked := make([]int32, 0, len(access))
	accessMetres := 0.0
	for _, a := range access {
		if startUnix+a.secs < tau[0][a.stop] {
			tau[0][a.stop] = startUnix + a.secs
			labels[0][a.stop] = label{arr: startUnix + a.secs, kind: labelAccess, metres: float32(a.metres)}
			marked = append(marked, a.stop)
			if accessMetres == 0 || a.metres < accessMetres {
				accessMetres = a.metres
			}
		}
	}
	if len(marked) == 0 {
		return n.walkOnly(q, start, walk, "no transit stop within the access walk of the origin; widen access_m or pick another origin"), nil
	}
	// The origin's stops may be platforms of a station whose other platforms
	// are a free step away.
	marked = n.relaxFootpaths(0, tau, labels, marked, walk, windowEnd)

	// Egress: any stop within walking range of the destination finishes a
	// journey. The candidates are gathered once, then scored per round.
	egress, egressSource := n.walkEnd(q, q.To[0], q.To[1], walk, accessM)
	exits := make([]egressStop, len(egress))
	for i, e := range egress {
		exits[i] = egressStop{stop: e.stop, m: e.metres, secs: e.secs}
	}
	bestArr, bestRound, bestStop := int64(math.MaxInt64), 0, int32(-1)
	var bestEgress egressStop
	consider := func(round int, stops []int32) {
		for _, s := range stops {
			if tau[round][s] == math.MaxInt64 {
				continue
			}
			for _, e := range exits {
				if e.stop != s {
					continue
				}
				if arr := tau[round][s] + e.secs; arr < bestArr {
					bestArr, bestRound, bestStop, bestEgress = arr, round, s, e
				}
			}
		}
	}
	if len(exits) == 0 {
		return n.walkOnly(q, start, walk, "no transit stop within the access walk of the destination; widen access_m or pick another destination"), nil
	}
	consider(0, marked)

	// One vehicle per pattern per round, in the order the stops were reached.
	type boardRec struct {
		pid      uint64
		feed     int
		trip     uint32
		stop     int32
		seq      uint16
		dep, day int64
	}
	boardSet := make(map[uint64]bool, 512)
	rounds := 0
	for k := 1; k <= maxRounds; k++ {
		if len(marked) == 0 {
			break
		}
		rounds = k
		copy(tau[k], tau[k-1])
		copy(labels[k], labels[k-1])

		sort.SliceStable(marked, func(a, b int) bool { return tau[k-1][marked[a]] < tau[k-1][marked[b]] })
		var boarded []boardRec
		var pen int64
		if k > 1 {
			pen = int64(penalty.Seconds())
		}
		type cand struct {
			trip uint32
			seq  uint16
			dep  int64
			day  int64
		}
		cands := make(map[uint64]cand, 64)
		var candOrder []uint64
		for _, s := range marked {
			if tau[k-1][s] >= windowEnd {
				continue
			}
			t := tau[k-1][s] + pen
			feed := int(n.feedOf[s])
			f := n.Feeds[feed]
			block, err := f.block(int(n.stopOf[s]))
			if err != nil {
				return nil, err
			}
			for i := range candOrder {
				delete(cands, candOrder[i])
			}
			candOrder = candOrder[:0]
			for _, row := range block {
				if row.Pickup != 0 || int(row.Trip) >= len(f.tripPattern) {
					continue
				}
				pid := f.tripPattern[row.Trip]
				if pid == invalidPattern {
					continue
				}
				gp := n.gpat(feed, pid)
				if boardSet[gp] {
					continue
				}
				inst, day, ok := instanceAfter(feed, row.Trip, row.Departure, t)
				if !ok {
					continue
				}
				cur, seen := cands[gp]
				if !seen {
					cands[gp] = cand{trip: row.Trip, seq: row.Sequence, dep: inst, day: day}
					candOrder = append(candOrder, gp)
				} else if inst < cur.dep {
					cands[gp] = cand{trip: row.Trip, seq: row.Sequence, dep: inst, day: day}
				}
			}
			// The first stop to reach a pattern boards it: the stops are in
			// arrival order, so the trip kept here is the soonest one.
			for _, gp := range candOrder {
				if boardSet[gp] {
					continue
				}
				c := cands[gp]
				boardSet[gp] = true
				boarded = append(boarded, boardRec{
					pid: gp, feed: feed, trip: c.trip, stop: s,
					seq: c.seq, dep: c.dep, day: c.day,
				})
			}
		}

		// Ride each boarded pattern forward once.
		improved := make([]int32, 0, len(boarded)*6)
		for _, b := range boarded {
			f := n.Feeds[b.feed]
			pid := int(b.pid & 0xffffffff)
			calls, err := f.TripTimes(b.trip)
			if err != nil {
				return nil, err
			}
			stops := f.patterns[pid].Stops
			if len(calls) == 0 || len(stops) != len(calls) {
				continue
			}
			at := -1
			for i := range calls {
				if calls[i].Sequence == b.seq {
					at = i
					break
				}
			}
			if at < 0 {
				continue
			}
			for i := at + 1; i < len(calls); i++ {
				c := calls[i]
				if c.Dropoff != 0 {
					continue
				}
				arr := b.day + int64(c.Arrival)
				if arr > windowEnd {
					break
				}
				s := n.first[b.feed] + stops[i]
				if arr >= tau[k][s] {
					continue
				}
				tau[k][s] = arr
				labels[k][s] = label{
					arr: arr, kind: labelRide,
					trip: b.trip, feed: uint8(b.feed),
					board: b.stop, boardSeq: b.seq,
					dep: b.dep, dayStart: b.day,
				}
				improved = append(improved, s)
			}
		}
		// Walking between stops does not cost a vehicle, so it belongs to this
		// round: a rider who alights here can be at the stop across the street.
		improved = n.relaxFootpaths(k, tau, labels, improved, walk, windowEnd)
		consider(k, improved)
		for gp := range boardSet {
			delete(boardSet, gp)
		}
		marked = improved
	}

	// Walking the whole way is always an itinerary, and for a short hop it is
	// the right one: the search compares against it rather than pretending the
	// only options are vehicles.
	directM := geo.DistanceM(q.From[0], q.From[1], q.To[0], q.To[1])
	walkArr := startUnix + walkSecs(directM)
	if bestStop < 0 || walkArr < bestArr {
		note := "walking beats waiting here: no itinerary on these feeds arrives sooner"
		if bestStop < 0 {
			note = "no itinerary on these feeds within the search window"
		}
		return n.walkOnly(q, start, walk, note), nil
	}
	j, err := n.buildJourney(q, start, labels, tau, bestRound, bestStop, bestEgress, rounds)
	if err != nil {
		return nil, err
	}
	j.AccessMetres = accessMetres
	j.AccessSource, j.EgressSource = accessSource, egressSource
	if j.Rides == 0 {
		// A journey with no vehicle on it is a walk, however many footpath
		// hops the search stitched it from.
		if j.WalkMetres > MaxWalkOnlyM {
			return noRoute(start, walk, j.WalkMetres, "no vehicle helps on these feeds"), nil
		}
		if j.Note == "" {
			j.Note = "no vehicle helps on these feeds: the whole trip is on foot"
		}
	}
	return j, nil
}

// accessStop is a stop reachable on foot from one end of a journey.
type accessStop struct {
	stop   int32
	secs   int64
	metres float64
}

// egressStop is the one accessStop a journey finishes at.
type egressStop struct {
	stop int32
	secs int64
	m    float64
}

// walkEnd finds the stops a rider can walk to from one end of the journey and
// prices each walk. With a walk provider the answer is the isochrone the street
// network draws around the point; when that finds nothing — a stop behind a
// wall, a walk the streets do not connect, or no street data at all — the
// crow-flies AccessM range is the fallback, because an empty answer there would
// lose a journey that has always worked. It reports how the walks were
// measured, and "" when there are none.
func (n *Network) walkEnd(q RouteQuery, lon, lat, walk, accessM float64) ([]accessStop, string) {
	isochrone := q.Walk != nil && q.AccessSecs > 0
	// The stops worth asking about: a street path is longer than the straight
	// line, so the isochrone can only reach what is nearer than its budget.
	candM := accessM
	if isochrone {
		if reach := q.AccessSecs * walk * 1.02; reach > candM {
			candM = reach
		}
	}
	type cand struct {
		stop     int32
		lon, lat float64
		m        float64
	}
	var cands []cand
	for fi, f := range n.Feeds {
		for _, h := range f.StopsNear(lon, lat, candM, 0) {
			si, ok := f.StopIndex(h.Stop.ID)
			if !ok {
				continue
			}
			cands = append(cands, cand{
				stop: n.first[fi] + int32(si),
				lon:  h.Stop.Lon, lat: h.Stop.Lat, m: h.DistanceM,
			})
		}
	}
	if len(cands) == 0 {
		return nil, ""
	}
	out := make([]accessStop, 0, len(cands))
	if isochrone {
		stops := make([]WalkStop, len(cands))
		for i, c := range cands {
			stops[i] = WalkStop{Lon: c.lon, Lat: c.lat}
		}
		if times, ok := q.Walk.WalkTimes(lon, lat, q.AccessSecs, stops); ok && len(times) == len(cands) {
			for i, c := range cands {
				t := times[i]
				if !(t.Secs >= 0) || t.Secs > q.AccessSecs {
					continue
				}
				m := t.Metres
				if m <= 0 {
					m = c.m
				}
				out = append(out, accessStop{stop: c.stop, secs: int64(math.Round(t.Secs)), metres: m})
			}
			if len(out) > 0 {
				sortAccess(out)
				return capAccess(out, q.MaxAccessStops), WalkSourceGraph
			}
			out = out[:0]
		}
	}
	for _, c := range cands {
		if c.m > accessM {
			continue
		}
		out = append(out, accessStop{stop: c.stop, secs: walkSecsOf(c.m, walk), metres: c.m})
	}
	if len(out) == 0 {
		return nil, ""
	}
	sortAccess(out)
	return capAccess(out, q.MaxAccessStops), WalkSourceCrow
}

// walkSecsOf is the time one crow-flies walk takes at the assumed pace.
func walkSecsOf(metres, walk float64) int64 {
	return int64(math.Round(metres / walk))
}

// sortAccess puts the quickest walks first, so a capped list keeps the stops a
// rider would have picked.
func sortAccess(s []accessStop) {
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].secs != s[j].secs {
			return s[i].secs < s[j].secs
		}
		if s[i].metres != s[j].metres {
			return s[i].metres < s[j].metres
		}
		return s[i].stop < s[j].stop
	})
}

// capAccess trims the list to the most stops the search should consider, if it
// was given a cap at all.
func capAccess(s []accessStop, max int) []accessStop {
	if max > 0 && len(s) > max {
		return s[:max]
	}
	return s
}

// relaxFootpaths walks one hop from every stop this round improved: a rider who
// alights here can be at the stop across the street. It deliberately does not
// chain walks — two walks in a row without a vehicle are a slow way to travel,
// and the next round's own footpaths cover the honest cases — and it returns the
// stops worth boarding from in the next round.
func (n *Network) relaxFootpaths(k int, tau [][]int64, labels [][]label, seeds []int32, walk float64, windowEnd int64) []int32 {
	if len(seeds) == 0 {
		return nil
	}
	out := make([]int32, 0, len(seeds)+8)
	seen := make(map[int32]bool, len(seeds))
	for _, s := range seeds {
		if seen[s] {
			continue
		}
		seen[s] = true
		for _, tr := range n.Footpaths(s) {
			to := tr.Stop
			if to < 0 || int(to) >= n.Stops() {
				continue
			}
			cand := tau[k][s] + int64(math.Round(float64(tr.Metres)/walk))
			if cand > windowEnd || cand >= tau[k][to] {
				continue
			}
			tau[k][to] = cand
			labels[k][to] = label{arr: cand, kind: labelWalk, from: s, metres: tr.Metres}
			out = append(out, to)
		}
	}
	return append(out, seeds...)
}

// buildJourney turns the label chain at the winning stop into legs, newest
// first, then reverses it.
func (n *Network) buildJourney(q RouteQuery, start time.Time, labels [][]label, tau [][]int64, round int, stop int32, egress egressStop, rounds int) (*Journey, error) {
	at := func(f *Feed, unix int64) time.Time { return time.Unix(unix, 0).In(f.loc) }
	inst := func(s int32) (int, int32) { return int(n.feedOf[s]), n.stopOf[s] }
	stopAt := func(s int32) (Stop, *Feed) {
		feed, i := inst(s)
		f := n.Feeds[feed]
		return f.Stops[i], f
	}
	pt := func(s int32) [2]float64 {
		st, _ := stopAt(s)
		return [2]float64{st.Lon, st.Lat}
	}

	var legs []Leg
	bestArr := tau[round][stop]
	s := stop
	k := round
	for {
		lb := labels[k][s]
		switch lb.kind {
		case labelRide:
			f := n.Feeds[lb.feed]
			alight, _ := stopAt(s)
			board, _ := stopAt(lb.board)
			leg := Leg{
				Kind: LegRide,
				From: pt(lb.board), To: pt(s),
				FromName: board.Name, ToName: alight.Name,
				FromStopID: board.ID, ToStopID: alight.ID,
				Start:    at(f, lb.dep),
				Arrive:   at(f, lb.arr),
				Seconds:  int(lb.arr - lb.dep),
				Agency:   f.agencyName(),
				SourceID: f.Meta.SourceID,
			}
			if ids, err := f.TripIDs(); err == nil && int(lb.trip) < len(ids) {
				leg.TripID = ids[lb.trip]
			}
			if int(lb.trip) < len(f.trips) {
				tr := f.trips[lb.trip]
				leg.Headsign = f.headsignOf(lb.trip)
				if int(tr.Route) < len(f.Routes) {
					rt := f.Routes[tr.Route]
					leg.RouteID = rt.ID
					leg.RouteShort = rt.ShortName
					leg.RouteLong = rt.LongName
					leg.RouteLabel = rt.Label()
					leg.RouteType = rt.Type
				}
			}
			if pid, ok := f.PatternOf(lb.trip); ok {
				stops := f.patterns[pid].Stops
				boardAt, alightAt := -1, -1
				_, own := inst(s)
				for i := range stops {
					if i > 0 && stops[i] == own && alightAt < 0 {
						alightAt = i
					}
				}
				if calls, err := f.TripTimes(lb.trip); err == nil {
					for i := range calls {
						if calls[i].Sequence == lb.boardSeq {
							boardAt = i
							break
						}
					}
				}
				if boardAt >= 0 && alightAt > boardAt {
					leg.Stops = alightAt - boardAt
				}
			}
			leg.ServiceDate = at(f, lb.dayStart).Format("2006-01-02")
			prev := labels[k-1][lb.board]
			if prev.arr > 0 && lb.dep >= prev.arr {
				leg.WaitSeconds = int(lb.dep - prev.arr)
			}
			legs = append(legs, leg)
			s = lb.board
			k = k - 1
		case labelWalk:
			to, fTo := stopAt(s)
			from, fFrom := stopAt(lb.from)
			legs = append(legs, Leg{
				Kind: LegWalk,
				From: pt(lb.from), To: pt(s),
				FromName: from.Name, ToName: to.Name,
				FromStopID: from.ID, ToStopID: to.ID,
				Start:   at(fFrom, labels[k][lb.from].arr),
				Arrive:  at(fTo, lb.arr),
				Seconds: int(lb.arr - labels[k][lb.from].arr),
				Metres:  round1(float64(lb.metres)),
			})
			s = lb.from
		case labelAccess:
			sp, f := stopAt(s)
			legs = append(legs, Leg{
				Kind: LegWalk,
				From: [2]float64{q.From[0], q.From[1]}, To: pt(s),
				FromName: "origin", ToName: sp.Name,
				ToStopID: sp.ID,
				Start:    at(f, start.Unix()),
				Arrive:   at(f, lb.arr),
				Seconds:  int(lb.arr - start.Unix()),
				Metres:   round1(float64(lb.metres)),
			})
			goto done
		default:
			goto done
		}
	}
done:
	// The chain was built backwards, so turn it round before the last walk is
	// added to its end.
	for i, j := 0, len(legs)-1; i < j; i, j = i+1, j-1 {
		legs[i], legs[j] = legs[j], legs[i]
	}
	// The walk from the last stop to the destination, which starts when the
	// rider gets off rather than when the journey ends.
	{
		sp, f := stopAt(stop)
		secs := egress.secs
		legs = append(legs, Leg{
			Kind: LegWalk,
			From: pt(stop), To: [2]float64{q.To[0], q.To[1]},
			FromName: sp.Name, ToName: "destination",
			FromStopID: sp.ID,
			Start:      at(f, bestArr),
			Arrive:     at(f, bestArr+secs),
			Seconds:    int(secs),
			Metres:     round1(egress.m),
		})
	}
	legs = coalesceWalks(legs)
	out := &Journey{
		Legs: legs, Found: true, Rounds: rounds,
		Start:  legs[0].Start,
		Arrive: legs[len(legs)-1].Arrive,
	}
	out.Seconds = int(out.Arrive.Unix() - out.Start.Unix())
	for _, leg := range legs {
		if leg.Kind == LegRide {
			out.Rides++
			out.Transfers++
		} else {
			out.WalkMetres += leg.Metres
		}
	}
	if out.Rides > 0 {
		out.Transfers--
	}
	out.EgressMetres = legs[len(legs)-1].Metres
	return out, nil
}

// coalesceWalks folds consecutive walk legs into one and drops a walk that
// covers no ground between a stop and itself. A street path through an entrance
// and the walk on from it are one stretch on foot; so are the walks either side
// of a change, and a platform footpath is part of the change rather than a leg.
// The merged leg keeps the first leg's start and names, the last leg's
// destination, and the sum of the distances.
func coalesceWalks(legs []Leg) []Leg {
	out := make([]Leg, 0, len(legs))
	for _, leg := range legs {
		if leg.Kind != LegWalk {
			out = append(out, leg)
			continue
		}
		// Nothing walked between one stop and the same one: the index calls it
		// a footpath, and the rider calls it standing still.
		if leg.Metres == 0 && leg.FromStopID == leg.ToStopID && leg.FromName == leg.ToName {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Kind == LegWalk {
			prev := &out[n-1]
			prev.To, prev.ToName, prev.ToStopID = leg.To, leg.ToName, leg.ToStopID
			prev.Arrive = leg.Arrive
			prev.Seconds = int(leg.Arrive.Sub(prev.Start).Seconds())
			prev.Metres = round1(prev.Metres + leg.Metres)
			continue
		}
		out = append(out, leg)
	}
	return out
}

// walkOnly is the answer when there is no itinerary: the walk, and why.
func (n *Network) walkOnly(q RouteQuery, start time.Time, walk float64, note string) *Journey {
	loc := time.UTC
	if len(n.Feeds) > 0 {
		loc = n.Feeds[0].loc
	}
	d := geo.DistanceM(q.From[0], q.From[1], q.To[0], q.To[1])
	secs := int64(math.Round(d / walk))
	if d > MaxWalkOnlyM {
		return noRoute(start, walk, d, note)
	}
	j := &Journey{
		Found:      true,
		Note:       fmt.Sprintf("%s; walking the whole way is %s", note, time.Duration(secs)*time.Second),
		Start:      start.In(loc),
		Arrive:     start.Add(time.Duration(secs) * time.Second).In(loc),
		Seconds:    int(secs),
		WalkMetres: round1(d),
	}
	j.Legs = []Leg{{
		Kind: LegWalk,
		From: [2]float64{q.From[0], q.From[1]}, To: [2]float64{q.To[0], q.To[1]},
		FromName: "origin", ToName: "destination",
		Start: j.Start, Arrive: j.Arrive, Seconds: int(secs), Metres: round1(d),
	}}
	return j
}

// noRoute is the answer when the only way there is a walk longer than
// MaxWalkOnlyM: no itinerary at all, and a note saying why, because handing a
// rider a four-hour hike labelled a route is worse than telling them nothing.
func noRoute(start time.Time, walk, d float64, note string) *Journey {
	secs := int64(math.Round(d / walk))
	return &Journey{
		Found: false,
		Note: fmt.Sprintf("%s; that is %s on foot over %.1f km, past the %.0f km a walk-only itinerary may cover, so there is no route",
			note, (time.Duration(secs) * time.Second).Round(time.Minute), d/1000, MaxWalkOnlyM/1000),
	}
}

// round1 rounds a distance to a decimetre, which is the precision a rider reads.
func round1(v float64) float64 { return math.Round(v*10) / 10 }

// Plan finds the quickest journey on one feed, for the common case of a single
// authority.
func (f *Feed) Plan(q RouteQuery) (*Journey, error) {
	n, err := NewNetwork([]*Feed{f})
	if err != nil {
		return nil, err
	}
	return n.Plan(q)
}
