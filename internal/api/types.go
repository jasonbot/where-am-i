// Package api defines the request and response shapes shared by the REST
// handlers and the MCP tools, so the two transports cannot drift apart.
//
//	core Service  ->  REST /v1/...  ->  MCP tools
//	Geocode       ->  GET /v1/geocode    ->  geocode
//	Reverse       ->  GET /v1/reverse    ->  reverse_geocode
//	WhoAmI        ->  GET /v1/whoami     ->  where_am_i
//	POI           ->  POST /v1/poi       ->  poi_search
//	Categories    ->  GET /v1/categories ->  category_search
package api

import (
	"context"
	"encoding/json"
	"errors"
)

// Service is the four operations both transports expose.
type Service interface {
	Geocode(ctx context.Context, req GeocodeRequest) (GeocodeResult, error)
	Reverse(ctx context.Context, req ReverseRequest) (ReverseResult, error)
	WhoAmI(ctx context.Context, req WhoAmIRequest) (WhoAmIResult, error)
	POI(ctx context.Context, req POIRequest) (POIResult, error)
	GeometryOp(ctx context.Context, req GeometryRequest) (GeometryResult, error)
	PolygonStats(ctx context.Context, req StatsRequest) (StatsResult, error)
	Categories(ctx context.Context, req CategoryRequest) (CategoryResult, error)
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

// CategoryResult is the answer.
type CategoryResult struct {
	TaxonomyVersion string     `json:"taxonomy_version"`
	Count           int        `json:"count"`
	Items           []Category `json:"items"`
	// DidYouMean is set when a search term matches nothing.
	DidYouMean []string `json:"did_you_mean,omitempty"`
}
