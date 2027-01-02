// Package api defines the request and response shapes shared by the REST
// handlers and the MCP tools, so the two transports cannot drift apart.
//
// MCP is the superset: every verb the CLI has is a tool. REST serves the same
// verbs, in up to three forms - GET with query parameters, POST with the
// request struct as JSON, and QUERY with a JSON body on a GET, for callers that
// cannot send one. Both columns are the one Service seam:
//
//	core Service  ->  REST /v1/...                  ->  MCP tool
//	Geocode       ->  GET  /v1/geocode              ->  geocode
//	Reverse       ->  GET  /v1/reverse              ->  reverse_geocode
//	WhoAmI        ->  GET  /v1/whoami               ->  where_am_i
//	POI           ->  GET/POST/QUERY /v1/poi        ->  poi_search
//	Categories    ->  GET  /v1/categories[/{name}]  ->  category_search, category_get
//	Geometry      ->  POST/QUERY /v1/geometry       ->  geometry_op
//	Stats         ->  POST/QUERY /v1/stats          ->  poi_stats
//	Route         ->  GET/POST/QUERY /v1/route      ->  route
//	Isochrone     ->  GET/POST/QUERY /v1/isochrone  ->  isochrone
//	Scan          ->  GET/POST/QUERY /v1/scan       ->  scan_region
//	Tile          ->  GET/POST/QUERY /v1/tile       ->  tile_dump
//	ThemeInfo     ->  GET/POST/QUERY /v1/info       ->  theme_info
//	Warm          ->  POST/QUERY /v1/warm           ->  warm_region
//	Prune         ->  POST/QUERY /v1/prune          ->  prune_cache
//	Index         ->  POST/QUERY /v1/index          ->  build_index
//	Bench         ->  GET/POST/QUERY /v1/bench      ->  bench
//	Health        ->  GET  /v1/health, /v1/healthz  ->  health
package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Version is the release string the CLI, the REST server and the MCP server all
// report. The CLI sets it from its own version at startup.
var Version = "dev"

// Service is the operations both transports expose: every verb the CLI has,
// reachable over REST and over MCP.
type Service interface {
	Geocode(ctx context.Context, req GeocodeRequest) (GeocodeResult, error)
	Reverse(ctx context.Context, req ReverseRequest) (ReverseResult, error)
	WhoAmI(ctx context.Context, req WhoAmIRequest) (WhoAmIResult, error)
	POI(ctx context.Context, req POIRequest) (POIResult, error)
	GeometryOp(ctx context.Context, req GeometryRequest) (GeometryResult, error)
	PolygonStats(ctx context.Context, req StatsRequest) (StatsResult, error)
	Categories(ctx context.Context, req CategoryRequest) (CategoryResult, error)
	Route(ctx context.Context, req RouteRequest) (RouteResult, error)
	Isochrone(ctx context.Context, req IsochroneRequest) (IsochroneResult, error)
	ScanRegion(ctx context.Context, req ScanRequest) (ScanResult, error)
	ThemeInfo(ctx context.Context, req ThemeInfoRequest) (ThemeInfoResult, error)
	TileDump(ctx context.Context, req TileRequest) (TileResult, error)
	WarmRegion(ctx context.Context, req WarmRequest) (WarmResult, error)
	PruneCache(ctx context.Context, req PruneRequest) (PruneResult, error)
	BuildIndex(ctx context.Context, req IndexRequest) (IndexResult, error)
	Bench(ctx context.Context, req BenchRequest) (BenchResult, error)
	Health(ctx context.Context, req HealthRequest) (HealthResult, error)

	// The transit verbs read a second data source: GTFS feeds found through the
	// Mobility Database catalog. Agencies, then one agency's stops, then the
	// schedule at one stop.
	TransitAgencies(ctx context.Context, req TransitAgenciesRequest) (TransitAgenciesResult, error)
	TransitFeed(ctx context.Context, req TransitFeedRequest) (TransitFeedResult, error)
	TransitStops(ctx context.Context, req TransitStopsRequest) (TransitStopsResult, error)
	TransitDepartures(ctx context.Context, req TransitDeparturesRequest) (TransitDeparturesResult, error)
	TransitRoute(ctx context.Context, req TransitRouteRequest) (TransitRouteResult, error)
}

// ErrNotFound marks an error as a missing referent rather than a bad request,
// so the REST layer can answer 404 and MCP can say so plainly.
var ErrNotFound = errors.New("not found")

// Point is a lon/lat pair.
type Point struct {
	Lon float64 `json:"lon"`
	Lat float64 `json:"lat"`
}

// GeocodeRequest is an address or place name to resolve.
type GeocodeRequest struct {
	Query  string  `json:"q" jsonschema:"the address or place name, e.g. 723 SW 10th Ave, Portland, OR"`
	Focus  *Point  `json:"focus,omitempty" jsonschema:"optional point to bias and scope the search"`
	Limit  int     `json:"limit,omitempty"`
	Radius float64 `json:"radius_m,omitempty" jsonschema:"search radius around focus, default 25000"`
	// Lang is a preference list of name languages, e.g. "ml,en". It only applies
	// to place names, and only for the languages the index was built with.
	Lang string `json:"lang,omitempty" jsonschema:"preferred name languages, comma separated, e.g. ml,en"`
}

// GeocodeHit is one resolved location.
type GeocodeHit struct {
	Label      string            `json:"label"`
	Address    string            `json:"address,omitempty"`
	Components map[string]string `json:"components,omitempty"`
	Point      Point             `json:"point"`
	Score      float64           `json:"score"`
	Scope      string            `json:"scope"` // "region" (address index) or "admin" (division names)
	GERS       string            `json:"gers_id,omitempty"`
	// Handle is the reference to pass back: ove:<kind>:<id>;<geohash>.
	Handle string `json:"handle,omitempty"`
}

// GeocodeResult is the ranked answer.
type GeocodeResult struct {
	Query   string       `json:"query"`
	Release string       `json:"release"`
	Hits    []GeocodeHit `json:"hits"`
}

// ReverseRequest asks for the nearest address to a fix.
type ReverseRequest struct {
	Point   Point   `json:"point"`
	RadiusM float64 `json:"radius_m,omitempty" jsonschema:"search radius in meters, default 200"`
	Limit   int     `json:"limit,omitempty"`
}

// ReverseResult adds the containing divisions to the nearest address.
type ReverseResult struct {
	Release   string      `json:"release"`
	Address   *GeocodeHit `json:"nearest_address"`
	Divisions []Division  `json:"divisions"`
	NearestM  float64     `json:"nearest_m"`
}

// Division is one step of the administrative chain.
type Division struct {
	Subtype string `json:"subtype"` // country, region, county, localadmin, locality, macrohood, neighborhood
	Name    string `json:"name"`
	// NameLang is the tag that produced Name, empty when only the primary name
	// was available in the requested languages.
	NameLang   string `json:"name_lang,omitempty"`
	DivisionID string `json:"division_id"`
	// Handle is the reference to pass back, hint included.
	Handle     string  `json:"handle,omitempty"`
	AdminLevel int     `json:"admin_level,omitempty"`
	DistanceM  float64 `json:"distance_m"`
	Contains   bool    `json:"contains"` // false means "near", not "in"
}

// WhoAmIRequest is a bare fix.
type WhoAmIRequest struct {
	Point       Point   `json:"point"`
	NearRadiusM float64 `json:"near_radius_m,omitempty" jsonschema:"how far to look for nearby neighbourhoods, default 5000"`
	// Lang is a preference list of BCP-47-ish tags, e.g. "ml,en". Overture keys
	// names by language with optional script/region ("ml", "zh-Hant", "pt-BR"),
	// so "ml_IN" matches "ml" and "en_US" matches "en".
	Lang string `json:"lang,omitempty" jsonschema:"preferred name languages, comma separated, e.g. ml,en"`
}

// WhoAmIResult is what the fix is inside, ordered country-first.
type WhoAmIResult struct {
	Label     string     `json:"label"` // one line, e.g. "Buckman, Portland, Multnomah County, Oregon, United States"
	Country   string     `json:"country,omitempty"`
	Divisions []Division `json:"divisions"`
	Nearby    []Division `json:"nearby,omitempty"`
	Release   string     `json:"release"`
	// Lang echoes the requested preference list.
	Lang string `json:"lang,omitempty"`
}

// POIRequest is a radius or polygon search over places.
type POIRequest struct {
	Point         *Point          `json:"point,omitempty"`
	RadiusM       float64         `json:"radius_m,omitempty"`
	Polygon       json.RawMessage `json:"polygon,omitempty" jsonschema:"GeoJSON Polygon or MultiPolygon"`
	Categories    []string        `json:"categories,omitempty" jsonschema:"category names, matched against taxonomy.primary and the taxonomy hierarchy, e.g. [coffee_shop, restaurant]"`
	Limit         int             `json:"limit,omitempty"`
	OpenOnly      bool            `json:"open_only,omitempty" jsonschema:"only places whose operating_status is open"`
	MinConfidence float64         `json:"min_confidence,omitempty"`
	// Detail reads the contact and address columns, which roughly triples the
	// bytes a query costs. Off by default.
	Detail bool `json:"detail,omitempty" jsonschema:"also return address, website and phone"`
	// Name filters places by a case-insensitive substring of their name, which
	// is how you find one known business in an area.
	Name string `json:"name,omitempty" jsonschema:"only places whose name contains this text, e.g. Koolfi"`
	// Near is a division name to search around instead of a point, e.g. Oakland
	// or Portugal. Use it when you have a place name and no coordinates.
	Near string `json:"near,omitempty" jsonschema:"a place name to search around instead of lat/lon, e.g. Oakland or Portugal"`
	// Code is an airport code to search around, so ONT works without a bounding
	// box. The point comes from a cached code table; the place from Overture.
	Code string `json:"code,omitempty" jsonschema:"an airport IATA or ICAO code to search around, e.g. ONT or KOAK"`
}

// POIHit is one place.
type POIHit struct {
	Name            string   `json:"name"`
	PrimaryCategory string   `json:"primary_category"`
	Categories      []string `json:"categories,omitempty"`
	Address         string   `json:"address,omitempty"`
	Website         string   `json:"website,omitempty"`
	Phone           string   `json:"phone,omitempty"`
	Point           Point    `json:"point"`
	DistanceM       float64  `json:"distance_m"` // 0 when searching a polygon
	Confidence      float64  `json:"confidence,omitempty"`
	OperatingStatus string   `json:"operating_status,omitempty"`
	GERS            string   `json:"gers_id"`
	// Handle is the reference to pass back, hint included.
	Handle string `json:"handle,omitempty"`
}

// POIResult is the ranked answer.
type POIResult struct {
	Count   int      `json:"count"`
	Release string   `json:"release"`
	Items   []POIHit `json:"items"`
	// Truncated is set when the request hit a row-group or byte budget.
	Truncated bool `json:"truncated,omitempty"`
	// UnknownCategories is set when a category in the request is not a category
	// at all, which is a typo rather than an empty neighbourhood.
	UnknownCategories []string `json:"unknown_categories,omitempty"`
	// DidYouMean maps each unknown category to category names close to it.
	DidYouMean map[string][]string `json:"did_you_mean,omitempty"`
	// Note says what a near or code resolved to, so the answer is readable even
	// when nothing was found there.
	Note string `json:"note,omitempty"`
}

// GeometryRequest is one analytical operation on GeoJSON input.
type GeometryRequest struct {
	Op string `json:"op" jsonschema:"one of buffer, intersect, union, difference, simplify, measure"`
	// A is inline GeoJSON, or an ARef handle, or one of the feature ids below
	// (which need hint_lat/hint_lon, the point every search result carries).
	A          json.RawMessage `json:"a,omitempty" jsonschema:"GeoJSON geometry, Feature or FeatureCollection"`
	ARef       string          `json:"a_ref,omitempty" jsonschema:"reference to a geometry returned earlier, e.g. geo_1a2b3c4d5e6f"`
	DivisionID string          `json:"division_id,omitempty" jsonschema:"Overture division id from where_am_i"`
	PlaceID    string          `json:"place_id,omitempty" jsonschema:"GERS place id from poi_search"`
	AddressID  string          `json:"address_id,omitempty" jsonschema:"address id from reverse_geocode"`
	// Handle is a whole reference from any result, hint included:
	// ove:<kind>:<id>;<geohash> (or ov:<kind>:<id> with no hint).
	Handle string          `json:"handle,omitempty" jsonschema:"a handle from any result, e.g. ove:place:<id>;9q8xh2j"`
	B      json.RawMessage `json:"b,omitempty" jsonschema:"second geometry, for intersect/union/difference"`
	BRef   string          `json:"b_ref,omitempty" jsonschema:"reference to a second geometry returned earlier"`
	Meters float64         `json:"meters,omitempty" jsonschema:"buffer distance or simplify tolerance, in meters"`
	// ToleranceM is how far the buffer polygon may cut inside the true circle.
	// Zero uses 0.5% of the buffer distance, which keeps segment counts scale-free.
	ToleranceM float64  `json:"tolerance_m,omitempty" jsonschema:"max deviation from a true circle, in meters; default 0.5% of the buffer distance"`
	HintLat    *float64 `json:"hint_lat,omitempty" jsonschema:"the feature's latitude; required with any id"`
	HintLon    *float64 `json:"hint_lon,omitempty" jsonschema:"the feature's longitude; required with any id"`
}

// GeometryResult carries the resulting geometry and its measurements.
type GeometryResult struct {
	Op      string    `json:"op"`
	GeoJSON string    `json:"geojson,omitempty"` // the resulting geometry as GeoJSON text
	AreaM2  float64   `json:"area_m2"`
	LengthM float64   `json:"length_m"` // perimeter for polygons
	BBox    []float64 `json:"bbox,omitempty"`
	Empty   bool      `json:"empty"`
	// Ref identifies this geometry, so the next call can pass it instead of
	// sending the GeoJSON again.
	Ref string `json:"ref,omitempty"`
	// Geodesic marks a geodesic buffer, whose vertices are true geodesic
	// destinations rather than a locally projected shape.
	Geodesic bool `json:"geodesic,omitempty"`
	// AreaOnSphereM2 is the spherical area of a geodesic result, which is the
	// right measure for it; AreaM2 stays the planar one.
	AreaOnSphereM2 float64 `json:"area_on_sphere_m2,omitempty"`
	// Source says where A came from: geojson, ref, division, place or address.
	Source string `json:"source,omitempty"`
	// Vertices is the number of coordinates in the result, and ToleranceM the
	// deviation a buffer was built to (0 when the op is not a buffer).
	Vertices   int     `json:"vertices,omitempty"`
	ToleranceM float64 `json:"tolerance_m,omitempty"`
}

// StatsRequest counts features inside an area.
type StatsRequest struct {
	Point         *Point          `json:"point,omitempty"`
	RadiusM       float64         `json:"radius_m,omitempty"`
	Polygon       json.RawMessage `json:"polygon,omitempty" jsonschema:"GeoJSON Polygon or MultiPolygon"`
	Categories    []string        `json:"categories,omitempty"`
	Name          string          `json:"name,omitempty"`
	Limit         int             `json:"limit,omitempty"`
	OpenOnly      bool            `json:"open_only,omitempty"`
	MinConfidence float64         `json:"min_confidence,omitempty"`
	// Either inline Polygon, PolygonRef (geo_*) or DivisionID with a point hint.
	PolygonRef string `json:"polygon_ref,omitempty" jsonschema:"reference to a geometry returned earlier, e.g. geo_1a2b3c4d5e6f"`
	DivisionID string `json:"division_id,omitempty" jsonschema:"Overture division id to count inside; the point is used as a hint"`
	PlaceID    string `json:"place_id,omitempty" jsonschema:"GERS place id whose geometry bounds the count (a place is a point, so this is rarely what you want)"`
}

// CategoryCount is one row of the histogram.
type CategoryCount struct {
	Category string `json:"category"`
	Count    int    `json:"count"`
}

// StatsResult is the count, the histogram, the area and the density.
type StatsResult struct {
	Release string `json:"release"`
	// Ref identifies the area that was counted, for chaining onward.
	Ref           string          `json:"ref,omitempty"`
	Count         int             `json:"count"`
	AreaKM2       float64         `json:"area_km2"`
	DensityPerKM2 float64         `json:"density_per_km2"`
	ByCategory    []CategoryCount `json:"by_category,omitempty"`
	Items         []POIHit        `json:"items,omitempty"`
	Truncated     bool            `json:"truncated,omitempty"`
	Note          string          `json:"note,omitempty"`
}

// CategoryRequest asks about the taxonomy: one category by exact name, a search
// term, or the children of a category.
type CategoryRequest struct {
	Name   string `json:"name,omitempty" jsonschema:"exact category name, e.g. dive_bar; returns that one category"`
	Query  string `json:"q,omitempty" jsonschema:"term matched against category and display names, e.g. dive"`
	Parent string `json:"parent,omitempty" jsonschema:"only categories directly under this one, e.g. food_and_drink"`
	Basic  bool   `json:"basic,omitempty" jsonschema:"only basic categories, the 298 values basic_category takes"`
	Depth  int    `json:"depth,omitempty" jsonschema:"with no q or parent: 0 lists the 13 roots, n lists everything at or above depth n"`
	Limit  int    `json:"limit,omitempty" jsonschema:"default 50, max 500"`
	// Refresh refetches the published taxonomy before answering, the way
	// `categories -refresh` does; the in-memory copy is dropped with it.
	Refresh bool `json:"refresh,omitempty" jsonschema:"refetch the published taxonomy before answering"`
}

// CategorySearch is the filter this category stands for: passing these names to
// poi_search matches the category itself and everything under it.
type CategorySearch struct {
	Categories []string `json:"categories"`
}

// Category is one node of the Overture place taxonomy.
type Category struct {
	Name          string   `json:"name"`
	DisplayName   string   `json:"display_name"`
	Path          []string `json:"path"`
	Depth         int      `json:"depth"`
	IsBasic       bool     `json:"is_basic"`
	BasicCategory string   `json:"basic_category,omitempty"`
	// Places is how many places are filed under exactly this category,
	// PlacesBelow how many are at or under it, both across the whole release.
	Places      int64          `json:"places"`
	PlacesBelow int64          `json:"places_below"`
	Children    int            `json:"children"`
	ChildNames  []string       `json:"child_names,omitempty"`
	Search      CategorySearch `json:"search"`
}

// RouteRequest asks for a path between two points.
type RouteRequest struct {
	From Point `json:"from"`
	To   Point `json:"to"`
	// Mode is walk, bike or drive; empty means drive.
	Mode string `json:"mode,omitempty"`
	// BBox is minlon,minlat,maxlon,maxlat: an area to extract up front instead of
	// pulling row groups on demand around the two ends.
	BBox []float64 `json:"bbox,omitempty"`
	// Workers is the number of row groups in flight; default 8.
	Workers int `json:"workers,omitempty"`
	// MaxLoads bounds the on-demand widening loop; default 12.
	MaxLoads int `json:"max_loads,omitempty"`
	// Weight is JavaScript source (or a path to it) defining weight(t), which
	// returns a multiplier on travel time or {weight, seconds}, so the search
	// minimises something other than time. Empty routes on time.
	Weight string `json:"weight,omitempty"`
	// Start is when the journey sets out, as RFC 3339, e.g.
	// 2026-07-04T17:30:00-07:00. When given, the clock advances along the route
	// by each edge's travel time, every leg carries its own start and arrive
	// time, and a weight script can read t.at to price rush hour differently.
	// Empty means the route has no clock.
	Start string `json:"start,omitempty" jsonschema:"RFC 3339 departure time, e.g. 2026-07-04T17:30:00-07:00"`
}

// RouteLeg is one named stretch of a route.
type RouteLeg struct {
	Name    string  `json:"name,omitempty"`
	Meters  float64 `json:"meters"`
	Seconds float64 `json:"seconds"`
	// Start and Arrive are the leg's span on the journey clock, present only
	// when the request gave a start time.
	Start  *time.Time `json:"start,omitempty"`
	Arrive *time.Time `json:"arrive,omitempty"`
}

// RouteResult is the path, its cost, and what loading it read.
type RouteResult struct {
	Mode    string  `json:"mode"`
	Meters  float64 `json:"meters"`
	Seconds float64 `json:"seconds"`
	Minutes float64 `json:"minutes"`
	// CostedSeconds is the objective the search minimised, which differs from
	// Seconds when a weight function is in play.
	CostedSeconds float64    `json:"costed_seconds,omitempty"`
	Nodes         int        `json:"nodes"`
	Legs          []RouteLeg `json:"legs,omitempty"`
	// Start and Arrive are the journey clock, present only when the request gave
	// a start time. Arrive is Start plus the travel time, after any overrides a
	// weight script made.
	Start  *time.Time `json:"start,omitempty"`
	Arrive *time.Time `json:"arrive,omitempty"`
	// SnapFromM and SnapToM are how far the ends were from the nearest junction.
	SnapFromM float64 `json:"snap_from_m"`
	SnapToM   float64 `json:"snap_to_m"`
	// Loads, Segments, Bytes and ElapsedMS say what the extraction cost.
	Loads     int   `json:"loads,omitempty"`
	Segments  int   `json:"segments,omitempty"`
	Bytes     int64 `json:"bytes,omitempty"`
	ElapsedMS int64 `json:"elapsed_ms,omitempty"`
	// Widened lists the points the on-demand load widened around.
	Widened []string `json:"widened,omitempty"`
}

// IsochroneRequest asks for the area reachable from a point in a time budget.
type IsochroneRequest struct {
	Point Point `json:"point"`
	// Minutes is the budget; default 10. Seconds overrides it when set.
	Minutes float64 `json:"minutes,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	// Mode is walk, bike or drive; empty means walk.
	Mode    string `json:"mode,omitempty"`
	Workers int    `json:"workers,omitempty"`
}

// IsochroneResult is the reachable area.
type IsochroneResult struct {
	Mode    string  `json:"mode"`
	Seconds float64 `json:"seconds"`
	Minutes float64 `json:"minutes"`
	Nodes   int     `json:"nodes"`
	AreaM2  float64 `json:"area_m2"`
	AreaKM2 float64 `json:"area_km2"`
	// Hull is what the polygon is: a convex hull of the junctions reached, which
	// overestimates wherever the network is concave.
	Hull    bool   `json:"hull"`
	GeoJSON string `json:"geojson,omitempty"`
	// Loads, Segments and Bytes say what loading the network cost.
	Loads     int   `json:"loads,omitempty"`
	Segments  int   `json:"segments,omitempty"`
	Bytes     int64 `json:"bytes,omitempty"`
	ElapsedMS int64 `json:"elapsed_ms,omitempty"`
}

// CategoryResult is the answer.
type CategoryResult struct {
	TaxonomyVersion string     `json:"taxonomy_version"`
	Count           int        `json:"count"`
	Items           []Category `json:"items"`
	// DidYouMean is set when a search term matches nothing.
	DidYouMean []string `json:"did_you_mean,omitempty"`
}

// ScanRequest sweeps a region for places whose name matches any of the
// patterns. The sweep is resumable: each row group's result is cached on disk,
// so re-running the same region costs only the row groups that changed.
type ScanRequest struct {
	Theme string `json:"theme,omitempty" jsonschema:"places by default"`
	Type  string `json:"type,omitempty" jsonschema:"place by default"`
	// BBox is minlon,minlat,maxlon,maxlat; Point with RadiusM is the
	// alternative when you have a centre rather than a rectangle.
	BBox    []float64 `json:"bbox,omitempty" jsonschema:"minlon,minlat,maxlon,maxlat to sweep"`
	Point   *Point    `json:"point,omitempty" jsonschema:"centre of the sweep, with radius_m"`
	RadiusM float64   `json:"radius_m,omitempty" jsonschema:"radius around point, default 5000 m, capped at 200 km"`
	Names   []string  `json:"names" jsonschema:"name substrings to match, e.g. denny's or la quinta"`
	// Categories optionally narrows the matches to a category or its children.
	Categories []string `json:"categories,omitempty"`
	// Workers is the number of row groups in flight; default 6.
	Workers int `json:"workers,omitempty"`
	// Limit caps the matches returned; 0 returns every match. A whole-country
	// sweep can match millions, so the transports default to a limit.
	Limit int `json:"limit,omitempty"`
}

// ScanMatch is one place the sweep kept.
type ScanMatch struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Category string  `json:"category,omitempty"`
	Lon      float64 `json:"lon"`
	Lat      float64 `json:"lat"`
	// Pattern is the name pattern that matched.
	Pattern string `json:"pattern"`
}

// ScanStats reports what the sweep cost.
type ScanStats struct {
	RowGroups int   `json:"row_groups"`
	Cached    int   `json:"cached"`
	Matches   int   `json:"matches"`
	Bytes     int64 `json:"bytes"`
	ElapsedMS int64 `json:"elapsed_ms"`
}

// ScanResult is the sweep's answer.
type ScanResult struct {
	Release string      `json:"release"`
	Theme   string      `json:"theme"`
	Region  []float64   `json:"region"`
	Names   []string    `json:"names"`
	Stats   ScanStats   `json:"stats"`
	Matches []ScanMatch `json:"matches"`
	// Total is the match count before Limit; Truncated says Limit bit.
	Total     int    `json:"total"`
	Truncated bool   `json:"truncated,omitempty"`
	PartsDir  string `json:"parts_dir,omitempty"`
}

// ThemeInfoRequest asks which parquet parts hold a theme and type.
type ThemeInfoRequest struct {
	Theme string `json:"theme,omitempty" jsonschema:"places by default"`
	Type  string `json:"type,omitempty" jsonschema:"place by default"`
}

// ThemePart is one GeoParquet part of a theme/type.
type ThemePart struct {
	ID   string    `json:"id"`
	BBox []float64 `json:"bbox"`
}

// ThemeInfoResult is the part listing, with the release it came from.
type ThemeInfoResult struct {
	Release string      `json:"release"`
	Theme   string      `json:"theme"`
	Type    string      `json:"type"`
	Parts   []ThemePart `json:"parts"`
}

// TileRequest asks what a theme's PMTiles archive holds for one point.
type TileRequest struct {
	Lat   float64 `json:"lat" jsonschema:"point latitude"`
	Lon   float64 `json:"lon" jsonschema:"point longitude"`
	Theme string  `json:"theme,omitempty" jsonschema:"divisions by default; places and addresses also exist"`
	// MaxZoom stops the zoom-by-zoom walk; default 13.
	MaxZoom int `json:"max_zoom,omitempty"`
	// Scan, when set, lists every tile at that zoom instead of walking the zooms
	// at the point.
	Scan int `json:"scan,omitempty" jsonschema:"dump every tile id at this zoom"`
	// At tests polygon containment on each dumped tile.
	At    *Point `json:"at,omitempty" jsonschema:"lat/lon to test containment against the tile's polygons"`
	Props bool   `json:"props,omitempty" jsonschema:"include the first feature's properties per layer"`
	Names bool   `json:"names,omitempty" jsonschema:"include the feature names per layer"`
	// Full keeps property values untruncated.
	Full bool `json:"full,omitempty"`
}

// TileLayer is one MVT layer of a tile.
type TileLayer struct {
	Name     string   `json:"name"`
	Extent   int      `json:"extent"`
	Features int      `json:"features"`
	Keys     []string `json:"keys,omitempty"`
	// Sample is the first feature's properties, when Props was asked for.
	Sample map[string]string `json:"sample,omitempty"`
	// Names are the feature names, when Names was asked for, capped at 12.
	Names          []string `json:"names,omitempty"`
	NamesTruncated bool     `json:"names_truncated,omitempty"`
}

// TileFeature is one decoded polygon of a tile, in lon/lat.
type TileFeature struct {
	Name     string    `json:"name,omitempty"`
	Subtype  string    `json:"subtype,omitempty"`
	BBox     []float64 `json:"bbox"`
	Polygons int       `json:"polygons"`
	// Contains says whether the At point is inside this polygon.
	Contains bool `json:"contains,omitempty"`
}

// TileZoom is what one zoom level holds at the point.
type TileZoom struct {
	Zoom   int         `json:"zoom"`
	X      int         `json:"x"`
	Y      int         `json:"y"`
	TileID uint64      `json:"tile_id"`
	Bytes  int         `json:"bytes"`
	Empty  bool        `json:"empty,omitempty"`
	Layers []TileLayer `json:"layers,omitempty"`
	// Features is set when At was given.
	Features          []TileFeature `json:"features,omitempty"`
	FeaturesTruncated bool          `json:"features_truncated,omitempty"`
	Error             string        `json:"error,omitempty"`
}

// TileScanRow is one non-empty tile found by the zoom-wide scan.
type TileScanRow struct {
	Zoom   int      `json:"zoom"`
	X      int      `json:"x"`
	Y      int      `json:"y"`
	TileID uint64   `json:"tile_id"`
	Names  []string `json:"names,omitempty"`
}

// TileResult is the archive header plus what each zoom holds.
type TileResult struct {
	Theme           string        `json:"theme"`
	Release         string        `json:"release"`
	URL             string        `json:"url"`
	SizeBytes       int64         `json:"size_bytes"`
	MinZoom         int           `json:"min_zoom"`
	MaxZoom         int           `json:"max_zoom"`
	TileType        int           `json:"tile_type"`
	TileCompression int           `json:"tile_compression"`
	Bounds          []float64     `json:"bounds"`
	Zooms           []TileZoom    `json:"zooms,omitempty"`
	ScanTiles       []TileScanRow `json:"scan_tiles,omitempty"`
}

// WarmRequest pulls a region's tiles and row groups down so it works offline.
type WarmRequest struct {
	// BBox is minlon,minlat,maxlon,maxlat; Point with RadiusM is the
	// alternative.
	BBox    []float64 `json:"bbox,omitempty"`
	Point   *Point    `json:"point,omitempty"`
	RadiusM float64   `json:"radius_m,omitempty" jsonschema:"radius around point, default 5000 m, capped at 200 km"`
	// Layers to warm; when all three are false every layer is warmed.
	Divisions bool `json:"divisions,omitempty" jsonschema:"warm division tiles (whoami)"`
	Places    bool `json:"places,omitempty" jsonschema:"warm place row groups (poi_search)"`
	Addresses bool `json:"addresses,omitempty" jsonschema:"warm address row groups (reverse_geocode)"`
	// MaxRowGroups caps row groups per file; 0 takes every one intersecting the
	// region, which is what makes it truly offline.
	MaxRowGroups int `json:"max_row_groups,omitempty"`
}

// WarmResult reports what the warm run pulled.
type WarmResult struct {
	Region    []float64 `json:"region"`
	Divisions int       `json:"divisions"`
	Places    int       `json:"places"`
	Addresses int       `json:"addresses"`
	Bytes     int64     `json:"bytes"`
	ElapsedMS int64     `json:"elapsed_ms"`
	Note      string    `json:"note,omitempty"`
}

// PruneRequest trims the on-disk block cache.
type PruneRequest struct {
	// MaxMB keeps the cache under this many megabytes; 0 means no size cap, so
	// only other releases are evicted.
	MaxMB int64 `json:"max_mb,omitempty" jsonschema:"keep the cache under this many MB; 0 = no size cap"`
	// Release keeps only this release's blocks; empty means the current release.
	Release string `json:"release,omitempty"`
	// AllReleases keeps blocks from every release, so only the size cap applies.
	AllReleases bool `json:"all_releases,omitempty"`
	// DryRun reports what would go and removes nothing.
	DryRun bool `json:"dry_run,omitempty"`
}

// PruneResult is what the trim found and did.
type PruneResult struct {
	Dirs        int    `json:"dirs"`
	Files       int    `json:"files"`
	Removed     int    `json:"removed"`
	RemovedDirs int    `json:"removed_dirs"`
	BeforeBytes int64  `json:"before_bytes"`
	AfterBytes  int64  `json:"after_bytes"`
	Freed       int64  `json:"freed_bytes"`
	KeptRelease string `json:"kept_release,omitempty"`
	DryRun      bool   `json:"dry_run,omitempty"`
}

// IndexRequest builds the division name index geocode reads.
type IndexRequest struct {
	Release string `json:"release,omitempty" jsonschema:"pin an Overture release; empty means the current one"`
	// Languages are the BCP-47 tags to keep localized names for; default en.
	Languages []string `json:"languages,omitempty" jsonschema:"language tags to keep localized names for, e.g. en,ml,zh-Hans"`
}

// IndexResult reports what the index pass wrote.
type IndexResult struct {
	Release   string   `json:"release"`
	Path      string   `json:"path"`
	Entries   int      `json:"entries"`
	SizeBytes int64    `json:"size_bytes"`
	Languages []string `json:"languages"`
	ElapsedMS int64    `json:"elapsed_ms"`
}

// BenchRequest times one point-radius POI query end to end.
type BenchRequest struct {
	Point        Point   `json:"point"`
	RadiusM      float64 `json:"radius_m,omitempty" jsonschema:"radius in meters, default 500"`
	Category     string  `json:"category,omitempty" jsonschema:"category filter (basic_category or taxonomy.primary)"`
	Limit        int     `json:"limit,omitempty" jsonschema:"results to return, default 8"`
	MaxRowGroups int     `json:"max_row_groups,omitempty" jsonschema:"row groups per file, 0 = unlimited; default 12"`
}

// BenchPass is one cold or warm read of one parquet part.
type BenchPass struct {
	Label         string  `json:"label"` // cold or warm
	File          string  `json:"file"`
	SizeBytes     int64   `json:"size_bytes"`
	Rows          int64   `json:"rows"`
	RowGroups     int     `json:"row_groups"`
	RowGroupsUsed int     `json:"row_groups_used"`
	RowsScanned   int64   `json:"rows_scanned"`
	Matches       int     `json:"matches"`
	OpenMS        float64 `json:"open_ms"`
	ReadMS        float64 `json:"read_ms"`
	TotalMS       float64 `json:"total_ms"`
	Gets          int     `json:"gets"`
	Bytes         int64   `json:"bytes"`
}

// BenchItem is one place the bench query matched.
type BenchItem struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Category  string  `json:"category,omitempty"`
	Primary   string  `json:"primary,omitempty"`
	Lon       float64 `json:"lon"`
	Lat       float64 `json:"lat"`
	DistanceM float64 `json:"distance_m"`
}

// BenchResult is the timing, cold then warm, plus the matches.
type BenchResult struct {
	Release   string      `json:"release"`
	Region    []float64   `json:"region"`
	Parts     int         `json:"parts_intersecting"`
	PartsUsed int         `json:"parts_used"`
	Passes    []BenchPass `json:"passes"`
	Items     []BenchItem `json:"items"`
}

// HealthRequest asks for the server's liveness and configuration.
type HealthRequest struct{}

// HealthResult is what the server knows about itself: the release it tracks, the
// directories it reads and writes, and the budget one query may spend.
type HealthResult struct {
	Status    string `json:"status"`
	Version   string `json:"version"`
	Release   string `json:"release,omitempty"`
	CacheDir  string `json:"cache_dir,omitempty"`
	BlockDir  string `json:"block_dir,omitempty"`
	IndexDir  string `json:"index_dir,omitempty"`
	IndexPath string `json:"index_path,omitempty"`
	// TransitDir is the transit cache: the Mobility Database catalog and the
	// indexed GTFS feeds.
	TransitDir   string `json:"transit_dir,omitempty"`
	IndexBuilt   bool   `json:"index_built"`
	IndexBytes   int64  `json:"index_bytes,omitempty"`
	ByteBudgetMB int64  `json:"byte_budget_mb,omitempty"`
	MaxRowGroups int    `json:"max_row_groups,omitempty"`
}
