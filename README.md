# where-am-i

Answers location questions from [Overture Maps](https://overturemaps.org) data:
what a point is inside, what is around it, and how to get there. One Go binary,
no cgo. It runs as a REST server, as a stdio MCP server, or as a command line
tool.

Operations: `whoami`, `poi`, `categories`, `reverse`, `geocode`, `analyze`
(geometry), `stats`, `isochrone`, `route`, `scan`, plus the cache and
benchmark verbs `warm`, `prune`, `index`, `tile`, `info`, `bench`. Every one is
on all three surfaces: CLI, REST and MCP.

```sh
go build -o whereami ./cmd/whereami
./whereami index                 # once: place-name index for geocode and -near

./whereami whoami  -lat 45.5231 -lon -122.6765
./whereami poi     -lat 37.738478 -lon -122.144079 -radius 300 -name koolfi
./whereami reverse -lat 37.738478 -lon -122.144079 -radius 120
./whereami geocode -q Kuthuparamba

./whereami serve -addr :8787     # REST
./whereami mcp                   # MCP over stdio
```

## Data

Overture publishes its data on a public bucket that answers plain HTTP reads.
Point queries read Overture's PMTiles archives. Area and bulk queries read
GeoParquet. Everything downloaded is cached on disk, so a second run over the
same ground costs nothing. See [Where the cache lives](#where-the-cache-lives).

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
comes from Overture's published taxonomy, not from the place data.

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
buffer: 780361 m2 (0.7804 km2)  3137 m perimeter/length  33 vertices  within 2.50 m of a true circle
$ ./whereami analyze -op intersect -buffer 800 -b box.geojson -lat 37.738478 -lon -122.144079
intersect: 967806 m2 (0.9678 km2)  3891 m perimeter/length
```

Operations: `buffer`, `buffer_geodesic`, `intersect`, `union`, `difference`,
`simplify`, `measure`. Input is GeoJSON, a ref, or an Overture id, and the same
holds for the second shape.

Areas and lengths are computed on a flat approximation around the shape, which
is right at city scale. `buffer_geodesic` puts a point buffer on the sphere and
reports the spherical area next to the flat one. Buffer vertex counts follow a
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

- Areas and lengths use a flat approximation. They are close at city scale and
  wrong across a continent. `buffer_geodesic` measures point buffers on the
  round Earth.
- A self-intersecting polygon is rejected, not repaired, so bad input fails
  loudly.
- Isochrone shapes are convex hulls, so they fill in bays and other inlets.
- Routing has no turn restrictions, no elevation, no transit and no time
  windows, and times are free flow. Region by region only, not a whole country.
- A large polygon search reads everything it touches, so continental polygons
  are slow.
- Airport codes come from OurAirports, which covers airports only. A heritage
  site is found by name with `near`.
- Same-name places rank by population. That is right for Oakland and wrong for a
  small town that shares a name with a big city.
- Overture data is CDLA-Permissive-2.0 and comes from OpenStreetMap, so routes
  agree with OSM-based routers.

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
                      scan · transport · router · cost · shapes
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

## Where the cache lives

`$WHEREAMI_CACHE`, or the platform cache directory: `~/.cache/whereami` on Linux,
`~/Library/Caches/whereami` on macOS, `%LocalAppData%\whereami` on Windows.
Most commands take `-disk` to point somewhere else, and `scan` takes `-parts`.

| path | what | safe to delete |
|---|---|---|
| `blocks/` | downloaded blocks, keyed by URL and block size | yes, and refetched |
| `catalog/` | release and part lists | yes, and refetched |
| `blocks/codes/` | airport code table | yes, and refetched |
| `index/divisions-<release>.idx` | the place-name index, ~490 MB | yes, `whereami index` rebuilds it |
| `shapes/` | `geo_…` refs, capped at 2000 files | yes, refs then expire |
| `blocks/taxonomy/` | the category tree | yes, and refetched |
| `transport/{segment,connector}/` | routing parts | yes, and refetched |
| `scan/places/` | scan parts | yes, and rescanned |

The block cache grows the most. `whereami prune -max 2048` trims it to 2 GB and
drops blocks from other releases. `prune -dry-run` shows the result without
deleting anything. Over MCP the tool is the other way round: `prune_cache`
reports and deletes nothing unless `dry_run` is `false`, so an agent cannot reap
the cache by accident. `whereami index` writes the name index for the release
the catalogue is reading and refuses any other, so a stale
`divisions-<release>.idx` can simply be deleted.
