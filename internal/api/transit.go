package api

import "time"

// Transit is the second data source beside Overture: GTFS feeds published by
// transit authorities, found through the Mobility Database catalog. The flow is
// agencies -> stops -> departures, with transit_feed to fetch and index one
// feed ahead of time.

// TransitAgency is one authority's feed, from the Mobility Database catalog,
// with what has been cached for it.
type TransitAgency struct {
	// ID is the catalog source id, e.g. "mdb-29"; it is what the other transit
	// verbs take as agency.
	ID           string `json:"id"`
	MDBID        int    `json:"mdb_id"`
	Provider     string `json:"provider"`
	Name         string `json:"name,omitempty"`
	Label        string `json:"label"`
	Country      string `json:"country,omitempty"`
	Subdivision  string `json:"subdivision,omitempty"`
	Municipality string `json:"municipality,omitempty"`
	// BBox is the coverage the catalog declares: minlon, minlat, maxlon, maxlat.
	BBox     []float64 `json:"bbox"`
	FeedURL  string    `json:"feed_url"`
	License  string    `json:"license,omitempty"`
	Status   string    `json:"status,omitempty"`
	Official bool      `json:"official,omitempty"`
	// NeedsKey is set when the feed can only be fetched with an API key; the
	// key goes in WHEREAMI_GTFS_<auth_param> and auth_info says where to get one.
	NeedsKey  bool   `json:"needs_key,omitempty"`
	AuthParam string `json:"auth_param,omitempty"`
	AuthInfo  string `json:"auth_info,omitempty"`
	// PortalPage is set when the publisher serves this feed itself, off the
	// catalog, and the zip was assembled from it.
	PortalPage   string   `json:"portal_page,omitempty"`
	RealtimeURLs []string `json:"realtime_urls,omitempty"`

	// Cached reports that the feed zip is on disk, Indexed that its stops and
	// schedules are built. Stops, Routes and Trips are the index counts.
	Cached  bool   `json:"cached"`
	Indexed bool   `json:"indexed"`
	FeedDir string `json:"feed_dir,omitempty"`
	Stops   int    `json:"stops,omitempty"`
	Routes  int    `json:"routes,omitempty"`
	Trips   int    `json:"trips,omitempty"`
	// ServiceStart and ServiceEnd bound the dates the feed schedules, YYYY-MM-DD.
	ServiceStart string `json:"service_start,omitempty"`
	ServiceEnd   string `json:"service_end,omitempty"`
	// Expired is set when the feed's calendar has run out, so its schedule
	// answers nothing until the feed is refreshed.
	Expired   bool   `json:"expired,omitempty"`
	Timezone  string `json:"timezone,omitempty"`
	FeedBytes int64  `json:"feed_bytes,omitempty"`
	// FeedNote says anything surprising about where the zip came from, e.g. that
	// it was assembled from the publisher's portal because the catalog's copy of
	// the feed was stale or gone.
	FeedNote     string `json:"feed_note,omitempty"`
	DownloadedAt string `json:"downloaded_at,omitempty"`
	BuiltAt      string `json:"built_at,omitempty"`
}

// TransitAgenciesRequest finds the authorities covering a place or matching a
// name.
type TransitAgenciesRequest struct {
	// Point keeps the agencies whose coverage box contains it.
	Point *Point `json:"point,omitempty"`
	// BBox is minlon,minlat,maxlon,maxlat; keeps the agencies whose box overlaps.
	BBox []float64 `json:"bbox,omitempty" jsonschema:"minlon,minlat,maxlon,maxlat"`
	// Query matches the provider, feed name or municipality, e.g. "LA Metro",
	// "BART", "AC Transit", "PATH", "MTA subway".
	Query string `json:"q,omitempty"`
	// IncludeDeprecated keeps feeds the catalog marks deprecated.
	IncludeDeprecated bool `json:"include_deprecated,omitempty"`
	Limit             int  `json:"limit,omitempty"`
	// Refresh asks GitHub for a newer catalog, so agencies added upstream show up.
	Refresh bool `json:"refresh,omitempty" jsonschema:"fetch the feed catalog again before answering"`
}

// TransitAgenciesResult is the matching authorities.
type TransitAgenciesResult struct {
	// CatalogDir is the local copy of mobility-database-catalogs.
	CatalogDir string `json:"catalog_dir"`
	// CatalogSources is how many GTFS feeds the catalog lists in total.
	CatalogSources int             `json:"catalog_sources"`
	Agencies       []TransitAgency `json:"agencies"`
	Note           string          `json:"note,omitempty"`
}

// TransitFeedRequest fetches one authority's feed and builds its index.
type TransitFeedRequest struct {
	Agency string `json:"agency" jsonschema:"agency id from transit_agencies, e.g. mdb-29, or a name such as LA Metro"`
	// Refresh downloads the feed again even when a copy is cached.
	Refresh bool `json:"refresh,omitempty" jsonschema:"download the feed again"`
	// Rebuild re-indexes the cached zip even when the index is current.
	Rebuild bool `json:"rebuild,omitempty"`
}

// TransitFeedResult reports what the fetch and index did.
type TransitFeedResult struct {
	Agency     TransitAgency `json:"agency"`
	Downloaded bool          `json:"downloaded"`
	Built      bool          `json:"built"`
	ElapsedMS  int64         `json:"elapsed_ms"`
	Note       string        `json:"note,omitempty"`
}

// TransitLine is one route serving a stop, with what a rider may do there.
type TransitLine struct {
	RouteID   string   `json:"route_id"`
	ShortName string   `json:"short_name,omitempty"`
	LongName  string   `json:"long_name,omitempty"`
	Label     string   `json:"label"`
	Type      int      `json:"route_type"`
	TypeName  string   `json:"route_type_name"`
	Color     string   `json:"color,omitempty"`
	Headsigns []string `json:"headsigns,omitempty"`
	// Pickup and Dropoff are false when every call of the route here is
	// drop-off only, or pickup only, respectively.
	Pickup    bool `json:"pickup"`
	Dropoff   bool `json:"dropoff"`
	TripsHere int  `json:"trips_here"`
}

// TransitStop is one stop or station in an indexed feed.
type TransitStop struct {
	ID           string  `json:"id"`
	Code         string  `json:"code,omitempty"`
	Name         string  `json:"name"`
	Point        Point   `json:"point"`
	LocationType int     `json:"location_type"` // 0 stop, 1 station, 2 entrance, 3 node, 4 boarding
	ParentID     string  `json:"parent_station,omitempty"`
	Platform     string  `json:"platform,omitempty"`
	Wheelchair   int     `json:"wheelchair,omitempty"`
	DistanceM    float64 `json:"distance_m,omitempty"`
	// Lines are the routes calling here, each with its pickup/dropoff rule.
	Lines []TransitLine `json:"lines,omitempty"`
}

// TransitStopsRequest searches the stops of one feed.
type TransitStopsRequest struct {
	Agency string `json:"agency" jsonschema:"agency id from transit_agencies, e.g. mdb-29, or a name such as LA Metro"`
	// Query matches the stop name, code or id.
	Query string `json:"q,omitempty" jsonschema:"stop name, stop code or stop id text, e.g. Union Station"`
	// Point with RadiusM searches around a fix.
	Point   *Point    `json:"point,omitempty"`
	RadiusM float64   `json:"radius_m,omitempty" jsonschema:"radius around point, default 500 m when a point is given"`
	BBox    []float64 `json:"bbox,omitempty" jsonschema:"minlon,minlat,maxlon,maxlat"`
	Limit   int       `json:"limit,omitempty" jsonschema:"default 20, max 200"`
	// WithLines includes the routes at each stop (default true).
	WithLines *bool `json:"with_lines,omitempty"`
}

// TransitStopsResult is the matching stops, nearest first when a point was
// given.
type TransitStopsResult struct {
	Agency TransitAgency `json:"agency"`
	Count  int           `json:"count"`
	Stops  []TransitStop `json:"stops"`
	Note   string        `json:"note,omitempty"`
}

// TransitDeparturesRequest asks what arrives at or leaves a stop from a moment
// on.
type TransitDeparturesRequest struct {
	Agency string `json:"agency" jsonschema:"agency id from transit_agencies, e.g. mdb-29, or a name such as LA Metro"`
	// StopID is the stop id from transit_stops, which is the feed's own id.
	StopID string `json:"stop_id" jsonschema:"stop id from transit_stops"`
	// At is the moment to look from, RFC 3339 with an offset; empty means now.
	// It is read in the feed's own timezone.
	At string `json:"at,omitempty" jsonschema:"RFC3339 instant, e.g. 2026-03-02T07:50:00-08:00; empty means now"`
	// Minutes is how far ahead to look; default 90, max 1440.
	Minutes float64 `json:"minutes,omitempty"`
	Limit   int     `json:"limit,omitempty" jsonschema:"default 20, max 200"`
	// Mode picks what counts: departures boards here (default), arrivals sets
	// down here, all returns both.
	Mode string `json:"mode,omitempty" jsonschema:"departures (default), arrivals, or all"`
	// Route keeps one line's calls: its route id, its short name, or its long
	// name, as transit_stops shows them.
	Route string `json:"route,omitempty" jsonschema:"only this line's calls: route id, short name such as 38, or long name"`
}

// TransitEvent is one scheduled call at a stop.
type TransitEvent struct {
	StopID         string    `json:"stop_id"`
	StopName       string    `json:"stop_name"`
	RouteID        string    `json:"route_id"`
	RouteShortName string    `json:"route_short_name,omitempty"`
	RouteLongName  string    `json:"route_long_name,omitempty"`
	RouteLabel     string    `json:"route_label"`
	RouteType      int       `json:"route_type"`
	RouteTypeName  string    `json:"route_type_name"`
	Color          string    `json:"color,omitempty"`
	Headsign       string    `json:"headsign,omitempty"`
	DirectionID    int       `json:"direction_id"`
	TripID         string    `json:"trip_id,omitempty"`
	ServiceID      string    `json:"service_id,omitempty"`
	ServiceDate    string    `json:"service_date"`
	Arrival        time.Time `json:"arrival"`
	Departure      time.Time `json:"departure"`
	// ArrivalSeconds and DepartureSeconds are seconds past midnight of the
	// service date, so a 25:30 call reads 91800.
	ArrivalSeconds   int `json:"arrival_seconds"`
	DepartureSeconds int `json:"departure_seconds"`
	MinutesAway      int `json:"minutes_away"`
	// Pickup and Dropoff say what is allowed here: a drop-off-only call cannot
	// be boarded and must not be offered as a departure.
	Pickup       bool `json:"pickup"`
	Dropoff      bool `json:"dropoff"`
	StopSequence int  `json:"stop_sequence"`
}

// TransitDeparturesResult is the schedule at one stop.
type TransitDeparturesResult struct {
	Agency TransitAgency  `json:"agency"`
	Stop   TransitStop    `json:"stop"`
	At     time.Time      `json:"at"`
	Until  time.Time      `json:"until"`
	Mode   string         `json:"mode"`
	Count  int            `json:"count"`
	Events []TransitEvent `json:"events"`
	Note   string         `json:"note,omitempty"`
}

// TransitRouteRequest asks for the quickest journey between two points on one
// authority's published schedule, leaving no earlier than a moment.
type TransitRouteRequest struct {
	// Agencies names the feeds to search; empty means every catalog feed whose
	// coverage contains both ends.
	Agencies []string `json:"agencies,omitempty" jsonschema:"agency ids from transit_agencies, e.g. mdb-29; empty searches every feed covering both ends"`
	// Agency is the single-feed form of Agencies: an id, a name, or several
	// separated by commas.
	Agency string `json:"agency,omitempty" jsonschema:"one agency id or name, or several separated by commas; empty means discover them from the two points"`
	From   Point  `json:"from"`
	To     Point  `json:"to"`
	// Start is when the rider leaves, RFC 3339 with an offset, e.g.
	// 2026-03-02T08:00:00-08:00; empty means now.
	Start string `json:"start,omitempty" jsonschema:"RFC3339 departure instant, e.g. 2026-03-02T08:00:00-08:00; empty means now"`
	// MaxTransfers is how many vehicle changes are allowed; nil is the
	// default (2) and an explicit 0 is a single vehicle.
	MaxTransfers *int `json:"max_transfers,omitempty" jsonschema:"vehicle changes allowed, default 2, 0 for a single vehicle"`
	// AccessM is how far the rider walks to reach the service; zero means
	// transit.DefaultAccessM, which is 1600 m. It is the fallback range: the
	// stops at each end are found by walking the streets, and this is the
	// crow-flies radius used when that finds none.
	AccessM float64 `json:"access_m,omitempty" jsonschema:"crow-flies walking range at each end, default 1600 m; the fallback for the walking isochrone"`
	// AccessMinutes is the walking isochrone used to find the stops at each
	// end: how long the rider will walk to reach the service, measured on
	// streets rather than in a straight line. Zero means 10. A search that
	// reaches no stop inside it falls back to AccessM, so a station across a
	// river with one bridge is priced for the bridge, and a service with no
	// road data behind it still answers. A negative value skips the isochrone
	// and keeps to the AccessM range alone.
	AccessMinutes float64 `json:"access_minutes,omitempty" jsonschema:"minutes walked to the first stop and from the last, default 10, measured on streets"`
	// WalkKMH is the walking pace the search assumes, default 3.2 (2 mph).
	WalkKMH float64 `json:"walk_kmh,omitempty" jsonschema:"walking pace assumed, default 3.2 km/h"`
	// WindowMinutes bounds the departure horizon, default 240.
	WindowMinutes float64 `json:"window_minutes,omitempty" jsonschema:"how far ahead to search, default 240 minutes"`
	// WalkGraph routes the winning itinerary's walking legs on the street
	// network instead of crow-flies; default true, and it falls back when the
	// road data is not at hand.
	WalkGraph *bool `json:"walk_graph,omitempty" jsonschema:"walk the legs on streets (default true) rather than crow-flies"`
	// Refresh downloads and re-indexes the feed first.
	Refresh bool `json:"refresh,omitempty"`
}

// TransitRouteLeg is one walk or one vehicle in an itinerary.
type TransitRouteLeg struct {
	// Kind is "walk" or "ride".
	Kind     string `json:"kind"`
	From     Point  `json:"from"`
	To       Point  `json:"to"`
	FromName string `json:"from_name"`
	ToName   string `json:"to_name"`
	// FromStopID and ToStopID are empty on the walks to and from the ends.
	FromStopID string    `json:"from_stop_id,omitempty"`
	ToStopID   string    `json:"to_stop_id,omitempty"`
	Start      time.Time `json:"start"`
	Arrive     time.Time `json:"arrive"`
	Seconds    int       `json:"seconds"`
	Minutes    int       `json:"minutes"`
	Metres     float64   `json:"metres"`
	// WaitSeconds is time spent at the stop before this leg moved.
	WaitSeconds int `json:"wait_seconds,omitempty"`
	// The ride fields, empty on a walk.
	RouteID        string `json:"route_id,omitempty"`
	RouteShortName string `json:"route_short_name,omitempty"`
	RouteLongName  string `json:"route_long_name,omitempty"`
	RouteLabel     string `json:"route_label,omitempty"`
	RouteType      int    `json:"route_type,omitempty"`
	RouteTypeName  string `json:"route_type_name,omitempty"`
	Headsign       string `json:"headsign,omitempty"`
	TripID         string `json:"trip_id,omitempty"`
	ServiceDate    string `json:"service_date,omitempty"`
	// Stops is how many calls the rider passes through, boarding included.
	Stops int `json:"stops,omitempty"`
	// WalkSource says how a walk leg's geometry was measured: "graph" for the
	// street network, "crow-flies" for the straight line.
	WalkSource string `json:"walk_source,omitempty"`
	// AgencyID and Agency name the operator of a ride, so a reader can tell a
	// three-operator journey from a one-operator one.
	AgencyID    string `json:"agency_id,omitempty"`
	AgencyLabel string `json:"agency_label,omitempty"`
}

// TransitRouteResult is one itinerary, the walk when nothing beats it and it is
// short, or no route at all (Found false, no legs, Note says why).
type TransitRouteResult struct {
	// Agency is the first of Agencies, for a reader that wants one label.
	Agency   TransitAgency   `json:"agency"`
	Agencies []TransitAgency `json:"agencies,omitempty"`
	From     Point           `json:"from"`
	To       Point           `json:"to"`
	Depart   time.Time       `json:"depart"`
	Arrive   time.Time       `json:"arrive"`
	Seconds  int             `json:"seconds"`
	Minutes  int             `json:"minutes"`
	// Found is false when there is no itinerary: no schedule answers the query,
	// or the only answer is a walk too long to count as one. Legs is empty then.
	Found bool `json:"found"`
	// Rides counts vehicles and Transfers the changes between them; a walk-only
	// answer has zero of both.
	Rides      int     `json:"rides"`
	Transfers  int     `json:"transfers"`
	WalkMetres float64 `json:"walk_metres"`
	// FromStop is where the first vehicle was boarded, if any.
	FromStop string            `json:"from_stop,omitempty"`
	ToStop   string            `json:"to_stop,omitempty"`
	Legs     []TransitRouteLeg `json:"legs"`
	// WalkLegs says how the walking legs were measured: "graph" for the street
	// network, "crow-flies" for the straight line, "none" when there are no legs.
	WalkLegs string `json:"walk_legs,omitempty"`
	// AccessWalk says how the stops at the two ends were found: "graph" for the
	// walking isochrone on streets, "crow-flies" for the radius, "mixed" when
	// one end was measured each way, and empty when there was no journey.
	AccessWalk string `json:"access_walk,omitempty"`
	Note       string `json:"note,omitempty"`
	ElapsedMS  int64  `json:"elapsed_ms"`
}
