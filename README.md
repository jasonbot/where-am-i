# where-am-i

Answer "where is this, what's around it, and how do I get there" from
[Overture Maps](https://overturemaps.org) data — as a REST service and as a
stdio MCP server, in pure Go with no cgo. Four location operations, spatial
analysis, isochrones, walk/bike/drive routing, and a scanner for whole-country
questions..

```sh
go build -o whereami ./cmd/whereami
./whereami index                 # one-off: place-name index for geocode (~70 s)

./whereami whoami  -lat 34.0366 -lon -117.2038
./whereami poi     -lat 37.738478 -lon -122.144079 -radius 300 -name koolfi
./whereami reverse -lat 37.738478 -lon -122.144079 -radius 120
./whereami geocode -q Kuthuparamba

./whereami serve -addr :8787     # REST
./whereami mcp                   # MCP over stdio
```

## How it reads Overture

Overture publishes planet-scale GeoParquet in a public S3 bucket that answers
unauthenticated HTTP `Range` requests, and spatially clustered row groups mean
Parquet's own footer is a spatial index. A 500 m query prunes 511 of 512 row
groups in an 887 MB part, so the work is reading a few megabytes well.

The naive version of that does not work: parquet reads data a few hundred bytes
at a time, and one 1.9 MB row group took **145 HTTP GETs and 11.6 s**.
`internal/overture/fetch.go` fetches 1 MiB blocks once, caches them (memory LRU
plus an on-disk cache), coalesces each contiguous run of missing blocks into one
request, and never refetches — a second process over a warm disk cache makes
**zero** requests.

| | GETs | bytes | time |
|---|---|---|---|
| naive ReaderAt, one row group | 145 | 1.9 MB | 11.6 s |
| one row group, behind the block cache | 3 | 3.15 MB | 2.2–2.9 s |
| whole whoami query, cold | 7 | 0.92 MB | 0.7–0.8 s |
| whole whoami query, warm | 0 | 0 | 100 ms |

Point queries read the **PMTiles** archives instead, which are spatially indexed
per tile (a z12 divisions tile is 140 KB and holds every polygon that can
contain a fix); bulk scans read parquet. Cold latency is dominated by a ~5 MB
parquet footer, which is why the on-disk block cache matters more than knobs.

## The operations

### where am I

```sh
$ ./whereami whoami -lat 45.5231 -lon -122.6765
Old Town, Portland, Multnomah County, Oregon, United States
  in   country  United States      in   locality  Portland
  in   region   Oregon             in   macrohood Old Town
  in   county   Multnomah County   near neighborhood Chinatown 274.4 m
```

Two passes from one tile read: the `division` layer's representative points say
what is near, and the `division_area` layer is point-in-polygon tested to say
what the fix is actually *inside*. The label names only the proven containment,
finest first; everything else is reported as a distance. `-lang` localises it
(see below).

### POI search

```sh
$ ./whereami poi -code OAK -category airport -radius 3000 -limit 3
10 places near OAK matching [airport]:
  OAK is Oakland San Francisco Bay Airport (37.7201,-122.2212)
      148 m  Aeropuerto Internacional Oakland airport
      148 m  OAK                              airport

$ ./whereami poi -radius 300 -category restaurant -limit 3 -lat 45.5231 -lon -122.6765
       30 m  TRAP Kitchen PDX           barbecue_restaurant
       45 m  Holey Smokes Bbq           restaurant
$ ./whereami poi -polygon downtown.geojson -category cafe
```

Radius, GeoJSON polygon (holes included), **a place name** (`-near Oakland`) or
**an airport code** (`-code ONT`), so a well-known place needs no bounding box.
Categories match `basic_category`, `taxonomy.primary` and every level of
`taxonomy.hierarchy`, so `restaurant` finds a `barbecue_restaurant`. `-detail` adds address/website/phone
(repeated columns, so opt-in), `-open` filters operating places, `-name` finds a
known business.

Where `-near` and `-code` get their point:

| form | source | why |
|---|---|---|
| `near` | the division name index, biggest population first | dozens of places are called Oakland; 440k people picks the right one |
| `code` | a cached airport table (OurAirports, public domain) | Overture places carry a name, never an IATA/ICAO code |

`near` takes a locality, county, region or country and defaults to a 10 km
radius; `code` defaults to 5 km around the runway. Both then run the ordinary
search, so the answer is still Overture places with GERS ids, and `note` says
what the name or code resolved to even when nothing is found there. `near`
needs the division name index (`./whereami index`, once); `code` covers
airports, because that is what a code means.

```
GET /v1/poi?near=Oakland&category=airport&radius_m=3000
GET /v1/poi?code=ONT&category=airport
{"note":"ONT is Ontario International Airport (34.0560,-117.6010)", ...}
MCP poi_search {"code":"ONT","categories":["airport"]}   or  {"near":"Oakland"}
```

An unknown code, or a name that matches no division, is a 404 with the reason,
not an empty result set.

A zero-hit search whose category is not a category says so: the result gains
`unknown_categories` and `did_you_mean` (a valid category with nothing nearby
stays silent — that is a data fact, not a typo).

### Categories

Which categories exist, what they are called, and what sits under what. Read
from Overture's published taxonomy, not from the data: one JSON file per
taxonomy release, cached on disk in the block cache so `prune` trims it and the
next run fetches a newer one. Nothing here touches the parquet.

```sh
$ ./whereami categories -q dive
taxonomy 2026-10-21.0, 2 categories
  dive_bar     Dive Bar     7969  food_and_drink > alcoholic_beverage_venue > bar > dive_bar
  dive_store   Dive Store   1265  shopping > specialty_store > sporting_goods_store > dive_store

$ ./whereami categories dive_bar       # one category: path, counts, children, the filter to use
$ ./whereami categories -parent food_and_drink   # browse down
$ ./whereami categories -parent food_and_drink -basic   # only basic_category values
$ ./whereami categories -q '*bar'      # wildcard
$ ./whereami categories -refresh -q cafe   # refetch the taxonomy first
```

`GET /v1/categories?q=&parent=&basic=&depth=&limit=` and
`GET /v1/categories/{name}`; MCP `category_search` and `category_get`.
`taxonomy_version` is the taxonomy's own release, which moves on a different
schedule from the data release, so both are reported separately.

| field | meaning |
|---|---|
| `name` | the category name — pass it to `poi -category` unchanged |
| `path` | root first, ending with `name`; the shape of `taxonomy.hierarchy` in the data |
| `is_basic` | one of the 298 values `basic_category` takes |
| `basic_category` | the basic category this one rolls up to (`dive_bar` → `bar`) |
| `places` / `places_below` | places filed under exactly this category, and at or below it, planet-wide for the release |
| `children` / `child_names` | how many, and their names (names only on `/v1/categories/{name}`) |
| `search.categories` | the filter this category stands for: it matches itself and everything under it |

Matching: a term with no `*` must be the whole name, case- and
separator-insensitive (`dive_bar`, `Dive Bar`, `dive-bar` are one term); `*`
stands for any run of characters and is anchored at the start unless it begins
with one — `dive*`, `*bar`, `d*b*r`. The same rule applies to `-category`
filters, so `poi -category '*bar'` works. `-name` and `scan -names` remain plain
substrings, which are wildcards at both ends already. A search that matches
nothing returns `did_you_mean`, by shortening the term until it hits something.

| query | row groups | GETs | bytes | time |
|---|---|---|---|---|
| 300 m radius, warm | 1 / 512 | 0 | 0 | 270 ms |
| 300 m radius, cold | 1 / 512 | 6 | 8.1 MB | 11.7 s |
| 5 km radius, cold | 7 / 512 | 12 | 12.6 MB | 13.4 s |

### Reverse geocode

Nearest address points from the `addresses` theme (row groups pruned to the
radius, capped at 2 km) plus the administrative chain, so the answer reads in
context: `599 MACARTHUR BL, 4 m away, in San Leandro, Alameda County`. "No
address within the radius" is a valid, explicit answer.

### Geocode

Place names come from a built-once index of 3 581 312 divisions: exact, then
prefix, then substring, then a small spelling correction, so `Kuthuparamba`
finds Overture's *Koothuparamba*. Ties come back by population, biggest first —
there are dozens of places called Oakland and the answer starts with the one in
California — with `population` in each hit's components. Street addresses come
from the `addresses` theme and need a focus point — 477 M addresses cannot be
searched by name globally.

### Spatial analysis

The engine is [`peterstace/simplefeatures`](https://github.com/peterstace/simplefeatures)
(pure Go, JTS-derived overlay); `internal/geom` wraps it and handles the one
thing the library cannot know: our coordinates are degrees and the question is
in metres.

```sh
$ ./whereami analyze -lat 37.738478 -lon -122.144079 -buffer 500
buffer: 784137 m2 (0.7841 km2)  3140 m  33 vertices      # π·500² = 785398
$ ./whereami analyze -op intersect -buffer 800 -b box.geojson -lat 37.738478 -lon -122.144079
intersect: 967806 m2 (0.9678 km2)  3891 m
$ ./whereami analyze -op buffer_geodesic -lat 65 -lon 0 -buffer 5000
buffer_geodesic: 77526870 m2  33 vertices  [on the sphere: 77526864 m2]
```

Buffers between 4 and 256 vertices, chosen from a tolerance rather than a
constant: the chord error is `r(1−cos(π/4q))` for `q` segments per quadrant, so
the default 0.5% of the radius gives 8 segments per quadrant (33 points, 0.7%
area error) at *every* scale, and a tolerance at or above the radius gives the
4-point square a 1 m buffer deserves. `buffer_geodesic` samples the circle with
Vincenty's direct formula, so each vertex is an exact ellipsoidal destination
and the shape is right at any latitude; it reports the area on the sphere next
to the planar one.

### Isochrone

```sh
$ ./whereami isochrone -from 34.04779886,-117.21945157 -minutes 10 -mode walk
10 min walk from 34.04780,-117.21945: 34 junctions, 0.98 km2 reachable
```

Load what the budget could reach (radius = budget × fastest speed), Dijkstra to
the cutoff, convex hull of the reachable junctions: 10 minutes is 0.98 km² on
foot, 14.0 km² by bike, 198.5 km² by car — the ratios track the speeds. The hull
is the honest weakness: it fills concavities such as a river with one bridge.

### Routing

Connectors are the nodes and segments the edges, straight from the
transportation theme — no OSM file involved.

```sh
$ whereami route -from 34.04779886,-117.21945157 -to 34.05834824836519,-117.18221957293684 -mode bike
bike route: 4007 m, 14.8 min, 38 nodes (snapped 72 m / 46 m)
   1644 m  6.1 min  Barton Road
   1755 m  6.5 min  Brookside Avenue
    268 m  1.0 min  West Citrus Avenue
    339 m  1.3 min  Orange Street
```

Against OSRM on the same pairs: 4 007 m vs 4 092 m (Redlands bike), 1 238 m vs
1 215 m (Portland walk), 1 256 m vs 1 275 m (Portland drive) — distances within
2%, which is the check that the graph is the right graph. Times are free-flow
only (no turn penalties, signals or congestion), so driving is optimistic
downtown; that is the cost model, not the search.

The network is pulled **on demand**: the row groups around both ends, then A*,
then widening around the six settled nodes that came closest to the destination
when there is no path. Portland → Gresham is 4 loads, 190 k segments, 7 s warm;
every row group read is kept as a part file, so the next route over that ground
reads nothing. Snapping is component-aware, because the nearest node to a point
in a parking lot is usually a two-node driveway stub.

#### Your own traversal cost

`-weight` takes a JavaScript file (run in [goja](https://github.com/dop251/goja),
pure Go) defining `weight(t)`, a multiplier on an edge's travel time:

```js
// The UPS rule.
function weight(t) {
  if (t.turn_deg < -45) return 15;
  return 1;
}
```

| weight | route | real time | search objective |
|---|---|---|---|
| none | 4 007 m straight through downtown | 4.8 min | 4.8 min |
| no left turns | 7 126 m via California St and the 10 | 6.3 min | 6.6 min |
| 1 km downtown budget | 8 235 m around the edge | 6.8 min | 18.8 min |

`t` carries `metres`, `seconds`, `class`, `name`, `from`/`to`, `prev_class`,
`prev_name` and `turn_deg` (signed, positive right). Two kinds of memory:
**`journey`** is one object per routing run (totals, caches, seen sets), and
**`t.state`** is per *path* — forked from the predecessor, committed only if the
candidate wins, so one branch's left turns cannot leak into another's. That is
what makes "at most two left turns" or "no more than a kilometre downtown"
correct rather than approximate. Runnable copies:
[`examples/weights/`](examples/weights).

### Scanning a country

`poi_search` is built for a bounded area; finding *every* Denny's in the US
needs the other shape — read three columns over the whole country once and keep
matching rows:

```sh
$ whereami scan -bbox -125,24,-66,50 -name "denny's,dennys,la quinta" -workers 8 -out us.json
1952/1952 row groups scanned (0 from cache), 4585 matches, 2678.1 MB, 5m20s
```

Resumable per row group (an interrupted sweep continues), several patterns per
pass, and about 15× cheaper than the same ground through `poi_search`. Worked
example with caveats: [docs/dennys-la-quinta.md](docs/dennys-la-quinta.md) — 101
Denny's/La Quinta pairs within 250 m, median 94 m.

## Handles, so you rarely send GeoJSON twice

Every result carries **`ref`** (`geo_…`, the hash of the geometry's text, stored
under `<cache>/shapes` and capped at 2 000 files), and every input that takes a
geometry accepts a ref. Results also carry Overture ids plus a **handle** that
packs the id and its hint together:

```
ove:<kind>:<id>;<geohash>     extended: locates itself
ov:<kind>:<id>                plain: needs hint_lat/hint_lon
```

```sh
$ ./whereami poi -lat 37.738478 -lon -122.144079 -radius 300 -name koolfi -json | jq -r .items[0].handle
ove:place:9fe29ef4-d2ab-4fc8-acfd-c49a3e9828e6;9q9nsw1
$ ./whereami analyze -op buffer -handle 'ove:place:9fe29ef4-…;9q9nsw1' -meters 150
buffer: 70233 m2  941 m  source place  ref geo_aed1513ef502
```

| id | from | resolves to | how |
|---|---|---|---|
| `division_id` | `where_am_i`, `geocode`, `reverse_geocode` | polygon | divisions tiles, stitched across tile clips |
| `gers_id` (place) | `poi_search` | point | the z14 places tile at the hint |
| `gers_id` (address) | `reverse_geocode` | point | the address row group at the hint |
| `ref` (`geo_…`) | any geometry result | geometry | the shape store |

The hint is a 7-character geohash (~150 m) because it only has to choose a tile,
and the kind stays in the string because it decides which archive is opened:
inferring it would mean fetching a 5 MB places tile to find a division that
lives in a 140 KB one. Without a hint there is nothing to look in — Overture is
indexed spatially, so an id alone means scanning 99 M places.

## Names in other languages

Overture keys names by BCP-47-ish tags — a language with optional script and
region (`ml`, `en`, `zh-Hans`, `zh-Hant-HK`, `pt-BR`). There are no `en_US`
keys: `en_US` falls back to `en`, `ml_IN` to `ml`.

```sh
$ ./whereami whoami -lat 11.82979 -lon 75.56531 -lang ml
കണ്ണൂര്‍ ജില്ല, കേരളം, ഇന്ത്യ
$ ./whereami whoami -lat 37.738478 -lon -122.144079 -lang ml,en
San Leandro, അൽമേഡ കൌണ്ടി, കാലിഫോർണിയ, അമേരിക്കന്‍ ഐക്യനാടുകൾ
```

Each tag falls back through its parents, then to any subtag of the same
language, then to a language-tagged rule, then to the primary name, and every
division reports `name_lang` so a caller can see where it fell back. San Leandro
the city exists only in English; Alameda County has a Malayalam name. What the
three references actually carry:

| feature | languages |
|---|---|
| Koothuparamba (locality) | `ml`, `en`, `kn`, `ta`, `te` |
| Kannur (county) | ~20, incl. `ml` |
| Alameda County | ~80, incl. `ml`, `zh-Hans`, `es`, `vi` |
| California (region) | ~200, incl. `zh-Hant-HK` vs `zh-Hant-TW` |
| Redlands (city) | `ko`, `zh`, `sr-Cyrl`, `uk`, `ja` |

`geocode -lang` works too, for the languages the index was built with
(`index -languages en,ml,zh-Hans,es`), and a Malayalam query finds the place
through the trigram index rather than a scan.

The index (`divisions-<release>.idx`) is a fixed-size record table plus a
trigram table, loaded by slicing a mapping:

| query | path | peak RSS | time |
|---|---|---|---|
| `Kerala` | exact/prefix | 21 MB | 8 ms |
| `leandro` | substring | 21 MB | 10 ms |
| `കൂത്തുപറമ്പ്` | localized name | 64 MB | 12 ms |
| `Kuthuparamba` | spelling correction | 144 MB | 13 ms |

## Working offline

```sh
$ whereami warm -lat 37.738478 -lon -122.144079 -radius 1000
warmed 6 division tiles, 3 place row groups, 1 address row groups: 18.5 MB in 7.7s
$ whereami prune -max 2048        # trim the block cache: other releases, then oldest
```

After `warm`, whoami, poi and reverse in that box report **0 GETs**. `prune`
keeps the cache bounded (it went 611 → 314 MB on this machine and a second run
is a no-op), and queries carry a byte budget (32 MB default) plus a global
in-flight cap, so a burst cannot open unbounded requests.

## REST and MCP

| REST | MCP tool | CLI |
|---|---|---|
| `GET /v1/whoami` | `where_am_i` | `whoami` |
| `GET /v1/reverse` | `reverse_geocode` | `reverse` |
| `GET /v1/geocode` | `geocode` | `geocode` |
| `GET/POST /v1/poi` | `poi_search` | `poi` |
| `GET /v1/categories`, `GET /v1/categories/{name}` | `category_search`, `category_get` | `categories` |
| `POST /v1/geometry` | `geometry_op` | `analyze` |
| `POST /v1/stats` | `poi_stats` | `stats` |

Both surfaces share the request and response types in `internal/api`, so they
cannot drift. The MCP server is stdio — stdout carries JSON-RPC only, every
diagnostic goes to stderr — and tool inputs are flattened scalars, because an
LLM fills in `lat`/`lon` better than a nested point:

```json
{"mcpServers": {"whereami": {"command": "whereami", "args": ["mcp"]}}}
```

Each tool returns a one-line text summary plus the full structured result, and
errors come back as `isError` results rather than protocol errors.

## Limits

- **Planar by default.** Buffers, areas and lengths are computed on an
  equirectangular plane about the geometry's centre: within 1% at city scale,
  wrong for a continent. `buffer_geodesic` fixes that for *points*; buffering a
  shape on the ellipsoid is not implemented.
- **No topology repair.** A self-intersecting ring is rejected at parse
  (`polygon ring not simple`) rather than repaired, so invalid input fails loudly
  instead of returning nonsense. `simplefeatures` v0.60 has no `MakeValid`.
- **Isochrones are hulls**, so they fill concavities.
- **Routing** has walk/bike/drive, on-demand loading and pluggable costs, but no
  turn restrictions (`prohibited_transitions` is in the data, not the router), no
  elevation, no GTFS transit, no access time windows, and free-flow speeds only.
  A country needs contraction hierarchies.
- **Not streaming.** A polygon search reads the row groups intersecting its
  bbox; a continental polygon is many of them.
- **Codes are airports only.** Overture places carry names, not codes, so the
  code table is OurAirports: 9k IATA codes and the large/medium ICAO idents. A
  UNESCO site is found by name through `near`, in the area you name, not by an
  ID of its own.
- **Same names rank by population**, which is right for Oakland and wrong for a
  small town with a famous namesake. Pass a focus point, or `near`, to break the
  tie yourself.
- **Map data, not a map.** Overture is CDLA-Permissive-2.0 and derived from OSM,
  so a router over it agrees with an OSM router because it is the same data.

## Layout

```
cmd/whereami          whoami poi reverse geocode stats analyze isochrone route
                      scan tile warm prune index serve mcp bench info
internal/overture     catalog STAC · fetch ranged ReaderAt + block cache
                      parquet footer/pruning · rows column projection
internal/pmtiles      PMTiles v3: Hilbert TileID, directories, tiles
internal/mvt          Mapbox vector tiles: protobuf, geometry commands
internal/geo          rect, haversine, WKB, point-in-polygon
internal/geom         simplefeatures wrapper: buffer, overlay, geodesic, area
internal/where        whoami · poi · reverse · geocode · index · scan · transport
                      (graph, A*, modes) · router (on-demand) · cost/goja · shapes
internal/taxonomy     the place category tree, cached with the blocks
internal/codes        airport IATA/ICAO codes to points, cached with the blocks
internal/api          shared types, REST handlers, MCP tools
docs/                 routing feasibility study, worked analysis
```

## Tests

```sh
go test ./...
```

The fetch tests assert the properties that matter against an `httptest` server:
one small read is one GET, a cached read is no GET, a small read straddling a
block boundary does not drag in its neighbours, a large read is one GET, a fresh
process over a warm disk cache makes no requests, and cache entries from
different block sizes never mix. `internal/where` covers the merge rules, POI
filtering, handle parsing, the router's mode filtering, one-ways and snapping,
the JavaScript cost hook and its path state. Two opt-in tests check the network
paths against a saved blob:

```sh
WHEREAMI_URL=… WHEREAMI_REF=/tmp/z0.tile go test ./internal/overture -run Remote
WHEREAMI_PMTILES=… WHEREAMI_REF=/tmp/z0.tile go test ./internal/pmtiles -run Remote
```

## License

[MIT](LICENSE), © 2026 Jason Scheirer. Use it, sell it, sublicense it; keep the
copyright notice. Earlier commits were under PolyForm Noncommercial 1.0.0.

Third-party modules keep their own licenses ([THIRD_PARTY.md](THIRD_PARTY.md)),
and the data does too: Overture places under CDLA-Permissive-2.0 with per-source
attribution, the place taxonomy under CC BY 4.0, the airport codes public domain
— serving any of it is governed by those terms, not by this repository's
license.

## Where the cache lives

`$WHEREAMI_CACHE`, or else the platform cache directory — `$XDG_CACHE_HOME/whereami`
(or `~/.cache/whereami`) on Linux, `~/Library/Caches/whereami` on macOS,
`%LocalAppData%\whereami` on Windows. Everything on disk is under that one
directory, and every one of the paths below can be redirected per command with a
flag (`-disk`, `-parts`) where the command takes one.

| path | what | safe to delete |
|---|---|---|
| `blocks/` | fetched object-store blocks, keyed `<url-hash>-<block-size>/<block>.bin` | yes — refetched |
| `catalog/` | STAC documents (release, part lists) | yes — refetched |
| `index/divisions-<release>.idx` | the place-name index (~490 MB, one per release) | yes — rebuilt by `whereami index` |
| `shapes/` | `geo_…` geometry references (capped at 2 000 files) | yes — refs then expire |
| `transport/{segment,connector}/` | routing parts, one file per row group | yes — refetched |
| `scan/places/` | scan parts, one file per row group | yes — rescan |

The block cache is the one that grows: 4.1 GB on this machine after a
country-wide sweep. `whereami prune -max 2048` trims it by size and drops blocks
from releases other than the current one; `prune -dry-run` shows what it would do.
