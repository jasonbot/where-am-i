# where-am-i

Answers location questions from [Overture Maps](https://overturemaps.org) data:
what a point is inside, what is around it, and how to get there. One Go binary,
no cgo. It runs as a REST server, as a stdio MCP server, or as a command line
tool.

Operations: `whoami`, `poi`, `categories`, `reverse`, `geocode`, `analyze`
(geometry), `stats`, `isochrone`, `route`, `scan`, plus the cache and
benchmark verbs `warm`, `prune`, `index`, `tile`, `info`, `bench`, and the
transit verbs `transit agencies|feed|stops|departures`. Every one is on all
three surfaces: CLI, REST and MCP.

```sh
go build -o whereami ./cmd/whereami
./whereami index                 # once: place-name index for geocode and -near

./whereami whoami  -lat 45.5231 -lon -122.6765
./whereami poi     -lat 37.738478 -lon -122.144079 -radius 300 -name koolfi
./whereami reverse -lat 37.738478 -lon -122.144079 -radius 120
./whereami geocode -q Kuthuparamba

./whereami transit agencies -lat 34.05 -lon -118.25   # who runs transit here
./whereami transit stops    -agency mdb-29 -q "Union Station"
./whereami transit departures -agency mdb-29 -stop 3300

./whereami serve -addr :8787     # REST
./whereami mcp                   # MCP over stdio
```

## Data

Overture publishes its data on a public bucket that answers plain HTTP reads.
Point queries read Overture's PMTiles archives. Area and bulk queries read
GeoParquet. Everything downloaded is cached on disk, so a second query over an
area already read makes no network requests and answers in milliseconds. See
[Where the cache lives](#where-the-cache-lives).

Transit needs a second source. Overture maps streets, places and administrative
areas, and says nothing about which vehicles run over them, where they stop or
when: that is published by each transit authority as GTFS. So the transit
answers read the [Mobility Database](https://mobilitydatabase.org) catalog of
GTFS feeds, and the feeds themselves from each publisher; AC Transit publishes
its own out of an open-data portal rather than as a zip. They land in
`$WHEREAMI_CACHE/transit`, and [Transit](#transit) has the rest.

`./whereami warm` pulls a box ahead of time. `./whereami prune` keeps the cache
under a size limit. Both are described below.

## Operations

### where am I

```sh
$ ./whereami whoami -lat 45.5231 -lon -122.6765
Old Town, Portland, Multnomah County, Oregon, United States
  in   country  United States      in   locality  Portland
  in   region   Oregon             in   macrohood Old Town
  in   county   Multnomah County   near neighborhood Chinatown 274.4 m
```

The answer lists only the areas that contain the point, finest first. Everything
else is reported as a distance. `-lang` picks the name language. REST
`GET /v1/whoami`, MCP `where_am_i`.

### POI search

```sh
$ ./whereami poi -code OAK -category airport -radius 3000 -limit 3
10 places near OAK matching [airport]:
  OAK is Oakland San Francisco Bay Airport (37.7201,-122.2212)
      148 m  Aeropuerto Internacional Oakland airport
      148 m  OAK                              airport
```

Where to search, pick one:

| flag | meaning |
|---|---|
| `-lat` `-lon` `-radius` | circle, radius up to 50 km, default 250 m |
| `-polygon file.geojson` | Polygon or MultiPolygon, holes included |
| `-near Oakland` | a division name; default 10 km. Needs `./whereami index` |
| `-code ONT` | an airport IATA or ICAO code; default 5 km |

Filters: `-category` (see [Categories](#categories)), `-name` (substring),
`-open` (operating places), `-min-conf`, `-limit`, `-detail` (address, website,
phone).

`-near` and `-code` work out the point themselves, so no coordinates are needed.
The result has a `note` field that says what the name or code resolved to. An
unknown code or an unknown place name is a 404, not an empty result.

A zero-hit search also reports `unknown_categories` and `did_you_mean` when a
category in the request does not exist. A valid category with nothing nearby
stays quiet.

REST `GET/POST /v1/poi`, MCP `poi_search`.

### Categories

Which categories exist, what they are called, and what sits under what. The list
comes from Overture's published taxonomy file rather than from the place data,
so it costs one small download instead of a scan.

```sh
$ ./whereami categories -q dive
taxonomy 2026-10-21.0, 2 categories
  dive_bar     Dive Bar     7969  food_and_drink > alcoholic_beverage_venue > bar > dive_bar
  dive_store   Dive Store   1265  shopping > specialty_store > sporting_goods_store > dive_store

./whereami categories dive_bar                    # one category
./whereami categories -parent food_and_drink      # browse down
./whereami categories -parent food_and_drink -basic
./whereami categories -q '*bar'                   # wildcard
./whereami categories -refresh -q cafe            # refetch first
```

REST `GET /v1/categories` and `GET /v1/categories/{name}`, MCP `category_search`
and `category_get`. `taxonomy_version` is the taxonomy's release. It moves on a
different schedule from the data release, so both are reported.

| field | meaning |
|---|---|
| `name` | the category name; pass it to `poi -category` as is |
| `path` | root first, ending with `name`; matches `taxonomy.hierarchy` in the data |
| `is_basic` | one of the 298 values `basic_category` takes |
| `basic_category` | the basic category this one rolls up to: `dive_bar` → `bar` |
| `places` / `places_below` | places under this category exactly, and at or below it |
| `children` / `child_names` | count, and the names (names only on `/v1/categories/{name}`) |
| `search.categories` | the filter for this category; also matches everything under it |

Matching: a term with no `*` must be the whole name, ignoring case and
separators, so `dive_bar`, `Dive Bar` and `dive-bar` are the same term. A `*`
stands for any run of characters and is anchored at the start unless it starts
with one: `dive*`, `*bar`, `d*b*r`. The same rule applies to `-category`, so
`poi -category '*bar'` works. `-name` and `scan -names` are plain substrings. A
search that finds nothing returns `did_you_mean`.

### Reverse geocode

Nearest address points plus the administrative chain.

```sh
$ ./whereami reverse -lat 37.738478 -lon -122.144079 -radius 120
599 MACARTHUR BL
  fix 37.73848,-122.14408  release 2026-12-16.0
  nearest address 4 m
  in   country       United States
  in   region        California
  in   county        Alameda County
  in   locality      San Leandro
  near neighborhood  Elmhurst
```

Radius is capped at 2 km. "No address within the radius" is a normal answer.
REST `GET /v1/reverse`, MCP `reverse_geocode`.

### Geocode

Place names resolve worldwide. Street addresses need a focus point.

```sh
$ ./whereami geocode -q Kuthuparamba
  0.50  admin  Koothuparamba, IN   11.82979,75.56531
```

Name search runs exact, then prefix, then substring, then a small spelling
correction. Ties come back by population, biggest first, so `Oakland` returns
Oakland, California first. Each hit has `population` in its components. REST
`GET /v1/geocode`, MCP `geocode`.

### Spatial analysis

```sh
$ ./whereami analyze -lat 37.738478 -lon -122.144079 -buffer 500
buffer: 780361 m2 (0.7804 km2)  3137 m perimeter/length  33 vertices  geodesic buffer  within 2.50 m of a true circle
$ ./whereami analyze -op intersect -buffer 800 -b box.geojson -lat 37.738478 -lon -122.144079
intersect: 967806 m2 (0.9678 km2)  3891 m perimeter/length
```

Operations: `buffer`, `buffer_geodesic`, `intersect`, `union`, `difference`,
`simplify`, `measure`. Input is GeoJSON, a ref, or an Overture id, and the same
holds for the second shape.

Everything is measured on the WGS84 ellipsoid, and every shape is built there
too. A perimeter is the sum of its segments' geodesic lengths. An area is the
surface integral of the ellipsoid's area element over the polygon, summed along
the ring with no projection in the way — exact for edges straight in longitude
and latitude, which is what GeoJSON says an edge is, and, for a buffer, the
area the arcs enclose (Karney 2011, *Algorithms for geodesics*, §6).

`buffer` is geodesic: a point buffers to a ring of true geodesic destinations,
and a line or an area to a union of geodesic stadiums, one per piece of every
edge, so 500 m is 500 m in every direction at any latitude. `buffer_geodesic`
is the same operation under its old name. Buffer vertex counts follow a
tolerance: `-tolerance`, default 0.5% of the radius.

REST `POST /v1/geometry`, MCP `geometry_op`.

### Isochrone

```sh
$ ./whereami isochrone -from 34.04779886,-117.21945157 -minutes 10 -mode walk
10 min walk from 34.04780,-117.21945: 34 junctions, 0.98 km2 reachable
```

Returns the area reachable from a point within a time budget, for walk, bike or
drive. The shape is a convex hull of the reachable junctions, so it fills in
concavities. REST `GET/POST/QUERY /v1/isochrone`, MCP `isochrone`.

### Routing

```sh
$ ./whereami route -from 34.04779886,-117.21945157 -to 34.05824824836519,-117.18221957293684 -mode bike
bike route: 4007 m, 14.8 min, 38 nodes (snapped 72 m / 54 m)
   1644 m  6.1 min  Barton Road
   1755 m  6.5 min  Brookside Avenue
```

Modes are `walk`, `bike`, `drive`. The route lists the streets it used, with
metres and minutes for each. Times are free flow: no signals, congestion, turn
penalties or elevation.

`-weight file.js` replaces the travel-time cost with a JavaScript function
`weight(t)` that returns a multiplier. `t` describes the edge and the turn:
`metres`, `seconds`, `class`, `name`, `from`, `to`, `prev_class`, `prev_name`,
`turn_deg`. `t.state` holds memory for one route. Examples:
[`examples/weights/`](examples/weights). REST `GET/POST/QUERY /v1/route`, MCP
`route`.

`weight` may return an object instead, `{weight, seconds}`, where `seconds`
replaces the edge's travel time: `{weight: 3, seconds: 90}` means the segment
takes ninety seconds and the search finds it three times as costly.

`-start "2026-07-04T17:30:00-07:00"` (or `now`) gives the journey a clock. It
then advances along the route by each edge's travel time — the script's when it
gave one — so every leg carries its own start and arrival time, and `t.at` (a
JavaScript `Date`, null without a start), `t.at_unix` and `t.elapsed` let a rule
price rush hour differently from the morning:

```sh
$ ./whereami route -from 34.04779886,-117.21945157 -to 34.05824824836519,-117.18221957293684 -mode drive -start now -weight rush.js
drive route: 5200 m, 11.2 min, 41 nodes (snapped 72 m / 54 m)
  departs 2026-07-04 17:30:12 PDT, arrives 2026-07-04 17:41:24 PDT
    1644 m  6.1 min  arrive 17:36:18  Barton Road
```

The clock does not change the route back (A* still minimises costed time); a
start time with no weight script just labels the legs. See
[`examples/weights/rush-hour.js`](examples/weights/rush-hour.js). REST field
`start` (RFC 3339) on `/v1/route`, MCP `start`.

### Scanning a country

`poi` searches a bounded area. `scan` reads a whole region once and keeps the
rows that match.

```sh
$ whereami scan -bbox -125,24,-66,50 -name "denny's,dennys,la quinta" -workers 8 -out us.json
1952/1952 row groups scanned (0 from cache), 4585 matches, 2678.1 MB, 5m20s
```

Accepts several name patterns per pass and resumes after an interruption. Use it
instead of `poi` when the area is bigger than a few tens of kilometres. Worked
example: [docs/dennys-la-quinta.md](docs/dennys-la-quinta.md). REST
`GET/POST/QUERY /v1/scan`, MCP `scan_region`.

### Counting places

`./whereami stats` counts places inside an area and returns a histogram by
category, the area, and the density. REST `POST /v1/stats`, MCP `poi_stats`.

### Transit

Overture carries no transit data: it maps the streets, but not the services
that run on them, so it cannot say where a bus stops or when it leaves.
Schedules are published by each transit authority as a GTFS feed, so the transit
verbs read the feeds listed in the
[Mobility Database](https://mobilitydatabase.org) catalog, and download an
authority's own feed the first time it is asked about.

```sh
$ ./whereami transit agencies -lat 34.05 -lon -118.25
5 of 2650 catalog feeds match  (catalog ~/.cache/whereami/transit/mobility-database-catalogs)
  mdb-96     Metrolink
             box -119.2050,33.1926..-117.2057,34.6966
             not cached: `whereami transit feed -agency mdb-96` fetches it
  mdb-29     Los Angeles County Metropolitan Transportation Authority (LA Metro) Bus  Los Angeles, California
             box -118.8609,33.7069..-117.9135,34.3262
             indexed  11900 stops  113 routes  33069 trips  service 2026-10-14..2028-04-01  America/Los_Angeles
  mdb-30     Los Angeles County Metropolitan Transportation Authority (LA Metro) Rail  Los Angeles, California
...

$ ./whereami transit stops -agency mdb-29 -q 'Union Station' -limit 2
2 stops in Los Angeles County Metropolitan Transportation Authority (LA Metro) Bus (mdb-29)
  3300             Union Station Patsaouras Bus Plaza     [3300]
        Metro J…   Metro J Line (Silver) 910/950        bus
        487/489    487/489 - Metro Express Line         bus
  3301             Union Station Patsaouras Bus Plaza     [3301]
...

$ ./whereami transit departures -agency mdb-29 -stop 3300 -minutes 60
Union Station Patsaouras Bus Plaza (3300) at Fri 2027-01-01 20:13, 20:13-21:13: 6 departures
  20:26  Metro J… Metro J Line (Silver) 910… bus        12 min
  20:41  487/489  Metro Express Line         bus        27 min
```

`agencies` takes a point (`-lat`/`-lon`), a box (`-bbox`), or a name (`-q`), and
keeps the feeds whose declared coverage contains or overlaps the place, best fit
first. Each answer says whether the feed is cached and indexed, and the dates its
calendar covers.

`stops` takes a point and radius, a box, or a name, and lists each stop with its
id, its code, its distance, and the lines serving it. A line shows
`(pick up only)` or `(drop off only)` when every call of that route at that stop
is one-way.

`departures` takes a stop id and a moment (`-at`, RFC 3339, default now) and
lists the scheduled calls from then on, soonest first, with the minutes away.
`-mode arrivals` lists what sets down there instead, and `-mode all` both. Every
event carries `pickup` and `dropoff`: a drop-off-only call is not a departure.
Times past 24:00 belong to the previous service date, which is how GTFS writes
a call after midnight.

`route` plans a journey on the published schedule: it searches forward from a
departure moment over the feeds that cover both ends, then measures the walking
legs at the two ends.

```sh
$ ./whereami transit route -from 34.0522,-118.2437 -to 34.0195,-118.4912 \
    -start 2027-01-05T08:00:00-08:00
Los Angeles County Metropolitan Transportation Authority (LA Metro) Rail: Tue 2027-01-05 08:00 -> 09:06
  66 min, 1 ride, 0 transfers, 852 m on foot
  08:00  walk origin                       -> Historic Broadway Station      5 min    242 m
  08:05  Metro E Line Historic Broadway Station (… -> Downtown Santa Monica Stati…  50 min 20 stops tram
  08:55  walk Downtown Santa Monica Stati… -> destination                   11 min    611 m
```

The header names the operators ridden. Each leg gives its times, its stop ids,
the minutes aboard, the stops passed and the mode, plus a distance on a walk and
the route and headsign on a ride. Two walks in a row are one leg, and a footpath
from a stop to itself is part of the change, not a leg.

| flag | what it does |
|---|---|
| `-from`, `-to` | `lat,lon` at each end; required |
| `-start` | departure time, RFC 3339; default now |
| `-agency` | comma-separated feed ids, e.g. `mdb-29,mdb-30`; default: every feed whose coverage contains both ends, cached first, three at most |
| `-access-m` | crow-flies walking range at each end, default 1600; the fallback for the isochrone |
| `-access-minutes` | minutes walked to the first stop and from the last, default 10, measured on streets |
| `-max-transfers` | vehicle changes allowed, default 2; `0` is a single vehicle |
| `-walk-kmh` | walking pace the search assumes, default 3.2 |
| `-window-minutes` | how far ahead to search, default 240 |
| `-no-walk-graph` | keep the walking legs crow-flies instead of measuring them on streets |

A journey is a walk to a stop, a sequence of vehicles with any changes between
them, and a walk at the other end. The search is depart-after, so a later
vehicle is found by moving `-start`; there is no arrival-time search.

The stops a journey can board at are the ones inside a walking isochrone of
each end: ten minutes on the street network at the assumed pace, else the
crow-flies `-access-m` range when that isochrone reaches no stop at all, a
position behind a wall or no road data behind the service. A stop is walked to
from the nearest graph node the rider can reach, and counted reachable by the
node that gets there soonest. `access_walk` in the JSON says which of the two
ranges found the stops.

Those end walks are measured on the street network when the graph is at hand,
and fall back to crow-flies when it is not: a cold cache, an area with no road
data, or a graph answer that disagrees with the straight line either way, which
means an end snapped somewhere else. `walk_legs` in the JSON says which.
Changes between vehicles keep the index's stop-to-stop footpath length.

With no `-agency` the candidate feeds must cover both ends, so a journey that
ends beyond a bus network's box needs `-agency` and `-access-m` named, or another
destination. A walk alone is the answer when it is 4 km or less, with a note
saying so; a longer one is `found: false` with no legs, and the CLI prints
`no route: …` and exits non-zero.

`feed` downloads one authority's feed and builds its index deliberately, which
`stops`, `departures` and `route` otherwise do on first use.

The first transit call downloads the source archive of
[MobilityData/mobility-database-catalogs](https://github.com/MobilityData/mobility-database-catalogs)
into `$WHEREAMI_CACHE/transit` (~0.5 MB gzipped, 2650 JSON manifests, one per
feed) and reads `catalogs/sources/gtfs/schedule` from it. It is a plain HTTPS
download, not a `git clone`: no git binary (Windows has none), and nothing
unpacked but those manifests.

A catalog on disk is revalidated after 30 days or on `-refresh` with a
conditional GET, so an unchanged one costs a 304, and a refresh that fails keeps
serving the copy on disk. `WHEREAMI_CATALOG_TARBALL` points at a mirror if
codeload is unreachable.

One authority's feed is then downloaded and indexed into
`transit/feeds/mdb-<id>/`: the publisher's URL first, the catalog's snapshot
after it for a publisher URL that has rotted. A feed re-downloads when its zip
is a month old, and the index rebuilds only when the zip changes.

AC Transit (`mdb-2455`) is a publisher whose feed is a portal rather than a zip,
and that entry lives in the source, not in the catalog: its publisher copy is a
stale snapshot, while its open-data portal publishes the current feed as
separate CKAN tables. Those tables are listed, downloaded and zipped into
`feed.zip`, with no API key, and the portal is tried before the catalog's URLs.
The entry also carries the feed's bounding box, so `agencies` places the
authority by point or name with nothing downloaded, and the feed is pulled only
when its stops or its schedule are asked for. `feed_note` says a feed came that
way. Realtime feeds are listed per agency but not read: these answers are the
published schedule.

### Region caches and benchmarks

`warm` downloads the blocks a box needs so a later query reads no network,
`prune` trims the block cache, `index` builds the place-name index that
`geocode` and `-near` read, `tile` dumps the vector tiles of a box, `bench`
times a query against a cold and a warm cache, and `info` lists the parts a
theme and type cover. Each is on REST and MCP: the table below has the names.

## Refs and handles

Every result that contains a shape carries a `ref` such as `geo_aed1513ef502`.
Pass the ref back instead of resending the GeoJSON. Every result also carries
Overture ids with a handle that bundles the id and where to look for it:

```
ove:<kind>:<id>;<geohash>     complete: enough to look the feature up
ov:<kind>:<id>                needs hint_lat and hint_lon
```

```sh
$ ./whereami poi -lat 37.738478 -lon -122.144079 -radius 300 -name koolfi -json | jq -r .items[0].handle
ove:place:9fe29ef4-d2ab-4fc8-acfd-c49a3e9828e6;9q9nsw1
$ ./whereami analyze -op buffer -handle 'ove:place:9fe29ef4-…;9q9nsw1' -meters 150
buffer: 70233 m2  941 m  source place  ref geo_aed1513ef502
```

| id | from | resolves to |
|---|---|---|
| `division_id` | `where_am_i`, `geocode`, `reverse_geocode` | polygon |
| `gers_id` (place) | `poi_search` | point |
| `gers_id` (address) | `reverse_geocode` | point |
| `ref` (`geo_…`) | any geometry result | geometry |

Overture is indexed by location, not by id, so an id alone cannot be looked up.
The geohash in the handle says which area to read. Without one, pass
`hint_lat` and `hint_lon`.

## Names in other languages

Names use language tags such as `ml`, `en`, `zh-Hans`, `pt-BR`. A tag falls back
to its parents (`en_US` reads `en`), then to the primary name.

```sh
$ ./whereami whoami -lat 11.82979 -lon 75.56531 -lang ml
കണ്ണൂര്‍ ജില്ല, കേരളം, ഇന്ത്യ
```

Every division reports `name_lang`, so a caller can see which language was used.
`geocode -lang` works for the languages the index was built with:
`./whereami index -languages en,ml,zh-Hans`.

## REST and MCP

| REST | MCP tool | CLI |
|---|---|---|
| `GET /v1/whoami` | `where_am_i` | `whoami` |
| `GET /v1/reverse` | `reverse_geocode` | `reverse` |
| `GET /v1/geocode` | `geocode` | `geocode` |
| `GET/POST/QUERY /v1/poi` | `poi_search` | `poi` |
| `GET /v1/categories`, `GET /v1/categories/{name}` | `category_search`, `category_get` | `categories` |
| `GET/POST/QUERY /v1/route` | `route` | `route` |
| `GET/POST/QUERY /v1/isochrone` | `isochrone` | `isochrone` |
| `POST/QUERY /v1/geometry` | `geometry_op` | `analyze` |
| `POST/QUERY /v1/stats` | `poi_stats` | `stats` |
| `GET/POST/QUERY /v1/scan` | `scan_region` | `scan` |
| `GET/POST/QUERY /v1/info` | `theme_info` | `info` |
| `GET/POST/QUERY /v1/tile` | `tile_dump` | `tile` |
| `GET/POST/QUERY /v1/bench` | `bench` | `bench` |
| `POST/QUERY /v1/warm` | `warm_region` | `warm` |
| `POST/QUERY /v1/prune` | `prune_cache` | `prune` |
| `POST/QUERY /v1/index` | `build_index` | `index` |
| `GET/POST/QUERY /v1/transit/agencies` | `transit_agencies` | `transit agencies` |
| `GET/POST/QUERY /v1/transit/feed` | `transit_feed` | `transit feed` |
| `GET/POST/QUERY /v1/transit/stops` | `transit_stops` | `transit stops` |
| `GET/POST/QUERY /v1/transit/departures` | `transit_departures` | `transit departures` |
| `GET/POST/QUERY /v1/transit/route` | `transit_route` | `transit route` |
| `GET /v1/health` | `health` | — |
| `GET /v1/healthz` | — | — |

REST and MCP share the types in `internal/api`, so their shapes match. MCP runs
over stdio: stdout carries JSON-RPC only and logs go to stderr. Tool inputs are
flat fields such as `lat` and `lon`.

An endpoint that takes a request struct takes it three ways: as query parameters
over `GET`, as a JSON body over `POST`, and as that same JSON body over
`QUERY`, which is safe and idempotent like `GET` but carries a body, so a
client can send a structured request and still have it cached. `QUERY` is the
body form, not a third set of parameters: without a body it is a 400, exactly as
`POST` is. The `GET`-only endpoints (`/v1/whoami`, `/v1/reverse`,
`/v1/geocode`, `/v1/categories`, `/v1/healthz`) answer 405 with `Allow: GET`.

```json
{"mcpServers": {"whereami": {"command": "whereami", "args": ["mcp"]}}}
```

Each MCP tool returns a short text summary plus the full structured result.
Errors are returned as `isError` results, not protocol errors.

## Limits

- Areas, lengths, buffers and simplification are on the WGS84 ellipsoid.
  Intersect, union and difference cross the lon/lat polylines directly, which is
  exact — (lon, lat) maps one-to-one onto the surface, so the set of crossing
  points is the same set as on the ellipsoid — but the shapes they hand back have
  edges straight in lon/lat, because that is what GeoJSON means by a polygon.
- A self-intersecting polygon is rejected, not repaired, so bad input fails
  loudly.
- Isochrone shapes are convex hulls, so they fill in bays and other inlets.
- Routing has no turn restrictions, no elevation, no transit and no time
  windows, and times are free flow. Region by region only, not a whole country.
- A large polygon search reads everything it touches, so continental polygons
  are slow.
- Airport codes come from OurAirports, a separate dataset, because Overture
  carries no IATA or ICAO code. OurAirports lists airports only, so a heritage
  site that shares an airport's name is found by name with `near`.
- Same-name places rank by population. That is right for Oakland and wrong for a
  small town that shares a name with a big city.
- Overture data is CDLA-Permissive-2.0 and comes from OpenStreetMap, so routes
  agree with OSM-based routers.
- Transit is the published schedule, not vehicle positions: no delays, no
  cancellations, no realtime. Coverage is whatever feeds the catalog lists, and
  an authority's declared box is a rectangle around its service area, so a point
  just outside a city may match it anyway.
- Routing has no transit legs yet. `transit_departures` gives the times;
  putting them on the `route` search is not done.

## Layout

```
cmd/whereami          one file per command: whoami poi categories reverse geocode
                      stats analyze isochrone route scan tile warm prune index
                      serve mcp bench info
internal/overture     catalog, HTTP fetcher, block cache, parquet reading
internal/pmtiles      PMTiles v3: tile ids, directories, tiles
internal/mvt          Mapbox vector tiles
internal/geo          rect, distance, WKB, point in polygon
internal/geom         geometry engine: buffer, overlay, area, geodesic
internal/where        the operations: whoami · poi · reverse · geocode · index ·
                      scan · transport · router · cost · shapes · transit
internal/transit      the Mobility Database catalog, GTFS parsing, the stop and
                      stop_times index, schedule queries
internal/taxonomy     the place category tree, and its cache
internal/codes        airport codes to points, and its cache
internal/api          shared types, REST handlers, MCP tools
docs/                 worked analysis, routing study
```

## Tests

```sh
go test ./...
```

Most tests use no network. Two check the download paths against a saved file:

```sh
WHEREAMI_URL=… WHEREAMI_REF=/tmp/z0.tile go test ./internal/overture -run Remote
WHEREAMI_PMTILES=… WHEREAMI_REF=/tmp/z0.tile go test ./internal/pmtiles -run Remote
```

## License

[MIT](LICENSE), © 2026 Jason Scheirer. Keep the copyright notice. Earlier
commits were under PolyForm Noncommercial 1.0.0.

The data keeps its own terms ([THIRD_PARTY.md](THIRD_PARTY.md)): Overture places
under CDLA-Permissive-2.0 with per-source attribution, the place taxonomy under
CC BY 4.0, the airport codes public domain.

## Which catalog it reads

`-catalog` (or `$WHEREAMI_CATALOG`) sets the STAC catalog's base URL, for every
command that reads Overture: the pin, `serve`, `mcp`, `poi`, `warm`, `tile` and
the rest. It takes a comma-separated list of bases, tried in order, and defaults
to `https://stac.overturemaps.org` and then
`https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/stac`, because
the first host answers 410 to every release-scoped document while the second
serves the same catalog. A base that does not answer is skipped, the hrefs in
the document that did answer are rewritten onto it, and the substitution is
noted on stderr once per run. `-catalog https://stac.overturemaps.org` on its
own means that host and nothing else.

`-tiles` (or `$WHEREAMI_TILES`) is where the PMTiles archives are read from, and
defaults to the extras bucket,
`https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com`. Theme
documents name `https://tiles.overturemaps.org`, which answers 410; an archive
href there is read from `<tiles base>/tiles/<release>/<theme>.pmtiles`, and when
the href a document names cannot be read at all, that derived path is tried
before the archive is reported missing.

`-release` still pins one release, and a pin is honoured as given: it does not
move. Without a pin the newest release is used, and if that release's own
document is gone (HTTP 410) the older releases the catalog lists are tried
newest first, because Overture has advertised a latest release whose documents
were withdrawn while the ones behind it still served data. A catalog document
that answered once is kept, and served from disk if the host later answers 410
or 404 for it, so a warm cache keeps working when the host does not.

## Where the cache lives

`$WHEREAMI_CACHE`, or the platform cache directory: `~/.cache/whereami` on Linux,
`~/Library/Caches/whereami` on macOS, `%LocalAppData%\whereami` on Windows.
Most commands take `-disk` to point somewhere else, and `scan` takes `-parts`.

| path | what | safe to delete |
|---|---|---|
| `blocks/` | downloaded blocks, keyed by URL and block size | yes, and refetched |
| `catalog/` | release, theme and part documents | yes, and refetched |
| `blocks/codes/` | airport code table | yes, and refetched |
| `index/divisions-<release>.idx` | the place-name index, ~490 MB | yes, `whereami index` rebuilds it |
| `shapes/` | `geo_…` refs, capped at 2000 files | yes, refs then expire |
| `blocks/taxonomy/` | the category tree | yes, and refetched |
| `transport/{segment,connector}/` | routing parts | yes, and refetched |
| `transit/mobility-database-catalogs/` | the feed catalog, unpacked from its source archive | yes, and revalidated |
| `transit/feeds/mdb-<id>/` | one GTFS feed, its zip and its stop and schedule index | yes, and refetched |
| `scan/places/` | scan parts | yes, and rescanned |

The block cache grows the most. `whereami prune -max 2048` trims it to 2 GB and
drops blocks from other releases. `prune -dry-run` shows the result without
deleting anything. Over MCP the tool is the other way round: `prune_cache`
reports and deletes nothing unless `dry_run` is `false`, so an agent cannot reap
the cache by accident. `whereami index` writes the name index for the release
the catalogue is reading and refuses any other, so a stale
`divisions-<release>.idx` can simply be deleted.
