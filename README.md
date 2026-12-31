# where-am-i

Answer "where am I?" from [Overture Maps](https://overturemaps.org) data, exposed
as a REST service and as a stdio MCP server. Plan: [PLAN.md](PLAN.md).

Status: all four operations work (whoami, reverse geocode, geocode, POI) and are
served over both REST and stdio MCP.

## The one interesting bit

Overture publishes planet-scale GeoParquet in a public S3 bucket that answers
unauthenticated HTTP `Range` requests. A Go process can therefore read exactly
the bytes it needs: no DuckDB, no CGO, no download step.

Row groups are spatially clustered, so Parquet's own footer gives a spatial
index for free — a 500 m POI query prunes 511 of 512 row groups in an 887 MB
part. What does not work is a naive `io.ReaderAt`: parquet reads data a few
hundred bytes at a time, and one 1.9 MB row group took **145 HTTP GETs and
11.6 s**.

`internal/overture/fetch.go` fixes that with 1 MiB blocks:

- each block is fetched once and cached (memory LRU + optional on-disk blocks);
- blocks already cached are never refetched, so a second process over a warm
  disk cache makes **zero** requests;
- a read that wants most of a multi-block span (a parquet footer) is fetched as
  one request, and each contiguous run of *missing* blocks is one request.

## Measured (2026-12-16.0, Portland OR, 500 m radius, this machine)

| | GETs | bytes | time |
|---|---|---|---|
| naive ReaderAt, one row group | 145 | 1.9 MB | 11.6 s |
| footer (cold, 887 MB part) | 3–5 | 5.0 MB | 0.9–8.8 s |
| one row group (15 798 rows) | 3 | 3.15 MB | 2.2–2.9 s |
| whole query, cold cache | 6–8 | 8.1 MB | 3.5–10.7 s |
| whole query, warm block cache | 0 | 0 | 130–300 ms |

Cheaply decisive: `parquet.SkipPageIndex(true)` changed nothing, and 4 MiB
blocks were *worse* (10.2 MB, 6.3 s) because they drag in bytes nobody reads.
Cold latency is dominated by the ~5 MB parquet footer, which is why the on-disk
block cache matters more than the block size.

Result of that query (3 750 places within 500 m): Roseland Theater 21 m, St.
Andre Bessette Catholic Church 10 m, Camper 4 m — real data, real coordinates.

## Three references, end to end

Everything below runs against these three places.

**South Redlands, Redlands, California** (34.0366, -117.2038)

```sh
$ ./whereami whoami -lat 34.0366 -lon -117.2038
Redlands, San Bernardino County, California, United States
  in   country   United States            in   county  San Bernardino County
  in   region    California               in   locality Redlands
  near microhood Smiley Heights  1255.8 m
```

South Redlands is a real neighbourhood but not an Overture division — the city,
county and state are, and the nearest named subdivision is Smiley Heights. The
label says what is *proven* (polygon containment) rather than guessing.

**Koolfi Creamery, 599 MacArthur Blvd, San Leandro, California** (POI)

```sh
$ ./whereami poi -lat 37.72 -lon -122.15 -radius 20000 -name koolfi -detail
1 places within 20000 m of 37.72000,-122.15000 named like "koolfi":
     2120 m  Koolfi Creamery And Cafe   ice_cream_shop   599 MacArthur Blvd

$ ./whereami whoami -lat 37.738478 -lon -122.144079
San Leandro, Alameda County, California, United States

$ ./whereami reverse -lat 37.738478 -lon -122.144079 -radius 120
599 MACARTHUR BL
  nearest address 4 m
  in country United States / California / Alameda County / San Leandro
```

The POI lands at 37.738478,-122.144079; whoami puts it in San Leandro; reverse
geocoding at that point returns the very address the shop is at, 4 m away.

**Kuthuparamba, Kerala, India** (municipality)

```sh
$ ./whereami geocode -q Kuthuparamba
1 hits for "Kuthuparamba":
  0.50  admin  Koothuparamba, IN   11.82979,75.56531

$ ./whereami whoami -lat 11.82979 -lon 75.56531
Kannur, Kerala, India
  in   country  India      in   county Kannur
  in   region   Kerala     near locality Koothuparamba 1.5 m
```

Overture spells it *Koothuparamba*; the query still resolves because the name
index falls back to a small spelling correction. The town's own area polygon is
not in the tile, so the label stops at Kannur and the town is reported as 1.5 m
away — again, only what the data proves.

## where am I?

```sh
$ ./whereami whoami -lat 45.5231 -lon -122.6765
Old Town, Portland, Multnomah County, Oregon, United States
  in   country       United States          in   locality  Portland
  in   region        Oregon                 in   macrohood Old Town
  in   county        Multnomah County       near neighborhood Chinatown 274.4 m
```

Both passes now come from the same PMTiles tiles, so whoami is one small archive
read:

1. **Points** (`internal/where/tiles.go`): the tile's `division` layer carries
   the representative point of every division, at z12 (neighbourhoods) and z10
   (localities, counties, regions). 64 points within 5 km of downtown Portland.
2. **Containment** (`internal/where/containment.go`): the same tile's
   `division_area` layer is point-in-polygon tested, which turns "Chinatown is
   275 m away" into "you are in Old Town".

Measured (Portland, cold cache, fresh block cache):

| | GETs | bytes | time |
|---|---|---|---|
| whoami, cold | 7 | 0.92 MB | 0.7–0.8 s |
| whoami, warm | 0 | 0 | 100 ms |

Before this refactor the same query read a 5 MB parquet footer from the 586 MB
divisions file: 7.9 MB and 5.5 s. Two disk-cache-friendly details made the
difference: the archive is read with 128 KiB blocks (tile reads are small and
scattered), and the block cache is keyed by block size.

### PMTiles notes (they cost me two bugs)

- `TileID` is the position on a **Hilbert curve**, not the z-order index that is
  easy to assume; getting it wrong returns wrong-but-decodable tiles (Portland
  resolved to Morocco). `internal/pmtiles` implements xy2d and its inverse, and
  tests both against positions confirmed on the live archive.
- Tile properties are not the parquet names: the display name is `@name`, not
  `name`, and vector-tile geometry commands keep the **id in the low three bits
  and the count above it** — `g[i]&7`, not `g[i]>>3`.
- The block cache is keyed by URL *and block size*: two readers over the same URL
  at 1 MiB and 64 KiB would otherwise swap halves of a tile (this one showed up
  as a gzip error mid-stream, because the bytes really were from the wrong blocks).

## POI search

```sh
$ ./whereami poi -radius 300 -category restaurant -limit 5
5 places within 300 m of 45.52310,-122.67650 matching [restaurant]:
       30 m  TRAP Kitchen PDX                 barbecue_restaurant
       45 m  Holey Smokes Bbq                 restaurant
       45 m  batter, griddle & drinkery       restaurant
```

```sh
$ ./whereami poi -polygon downtown.geojson -category cafe
6 places inside the polygon matching [cafe]:
           Marketplace Cafe                 cafe
           Bijou Cafe                       cafe
```

- **Radius or polygon.** A GeoJSON `Polygon`/`MultiPolygon` (holes included) is
  searched by point-in-polygon; a point plus `-radius` by distance out to 50 km.
- **Categories match the whole taxonomy.** `restaurant` finds a
  `barbecue_restaurant`, and `food_and_drink` finds both, because the filter
  checks `basic_category`, `taxonomy.primary` and every level of
  `taxonomy.hierarchy`.
- **`-detail` costs three times the bytes.** Address/website/phone are repeated
  text columns that live in their own pages, so they are opt-in: 8.1 MB read
  with detail on, 8.1 MB total for the same row group with it off (both are
  dominated by the 5 MB footer).
- `-open` filters to `operating_status = open`, `-min-conf` drops low-confidence
  places, `-json` prints the same `api.POIResult` the REST and MCP surfaces will.

Measured, Portland, cold cache:

| query | row groups | GETs | bytes | time |
|---|---|---|---|---|
| 300 m radius, category, warm | 1 / 512 | 0 | 0 | 270 ms |
| 300 m radius, cold | 1 / 512 | 6 | 8.1 MB | 11.7 s |
| 5 km radius, cold | 7 / 512 | 12 | 12.6 MB | 13.4 s |
| 5 km radius, warm | 7 / 512 | 0 | 0 | 890 ms |

The cold numbers move with the link (the footer alone has been anywhere between
0.9 s and 8.8 s); the row-group counts and byte totals do not.

`places.pmtiles` is not the cheaper path here, even though it is for divisions:
its tiles exist only at z14, and one z14 tile is **4.97 MB** (5 106 places in
downtown Portland) against 3.15 MB for a pruned parquet row group. Parquet stays
for POI.

### Inspecting a tile

```sh
./whereami tile -lat 45.5231 -lon -122.6765 -names -maxz 12
./whereami tile -lat 45.5231 -lon -122.6765 -at "45.5231,-122.6765"
./whereami tile -scan 2     # which tile id holds which part of the world
```

## Names in other languages

Overture carries per-language names on every division and place, in a `names`
object keyed by BCP-47-ish tags: a language with optional script and region, so
`ml`, `en`, `zh-Hans`, `zh-Hant-HK`, `pt-BR`, `sr-Cyrl`. There are **no
`en_US`-style keys** — a request for `en_US` falls back to `en`, `ml_IN` to `ml`.

```sh
$ ./whereami whoami -lat 11.82979 -lon 75.56531 -lang ml
കണ്ണൂര്‍ ജില്ല, കേരളം, ഇന്ത്യ
  in   country       ഇന്ത്യ             [ml]
  in   region        കേരളം              [ml]
  in   county        കണ്ണൂര്‍ ജില്ല         [ml]
  near locality      കൂത്തുപറമ്പ്         [ml]

$ ./whereami whoami -lat 37.738478 -lon -122.144079 -lang ml,en
San Leandro, അൽമേഡ കൌണ്ടി, കാലിഫോർണിയ, അമേരിക്കന്‍ ഐക്യനാടുകള്
  in   county        അൽമേഡ കൌണ്ടി, …   [ml]
  in   locality      San Leandro                  ← no ml name for the city
```

`-lang` takes a preference list (`ml,en`), each tag falls back through its
parents (`zh-Hant-HK` → `zh-Hant` → `zh`), then to any other subtag of the same
language, then to a language-tagged rule, then to the primary name. Each
division reports `name_lang`, so a caller can see which locale it actually got
and where it fell back — San Leandro the city only exists in English, while
Alameda County has a Malayalam name.

What the data actually holds, for the three references:

| feature | languages present |
|---|---|
| Koothuparamba (locality) | `ml` കൂത്തുപറമ്പ്, `en`, `kn`, `ta`, `te` |
| Kannur (county) | ~20, incl. `ml` കണ്ണൂര്‍ ജില്ല |
| San Leandro (city) | none — primary only |
| Alameda County | ~80, incl. `ml`, `zh-Hans`, `zh-Hant`, `es`, `vi` |
| California (region) | ~200, incl. `ml`, `zh-Hant-HK` vs `zh-Hant-TW`, `pt-BR` vs `pt-PT` |
| Redlands (city) | `ko`, `zh`, `sr-Cyrl`, `uk`, `ja` |

The same parameter is `?lang=ml` on `/v1/whoami` and `/v1/geocode`, and `lang`
on the `where_am_i` and `geocode` MCP tools.

`geocode` is localized too, for the languages the index was built with:

```sh
$ ./whereami index -languages en,ml,zh-Hans,es      # 14 s, 433 MB
$ ./whereami geocode -q Kuthuparamba -lang ml
  0.50  admin        കൂത്തുപറമ്പ്, IN                          11.82979,75.56531
$ ./whereami geocode -q "കൂത്തുപറമ്പ്"                  # and searched in Malayalam
  0.50  admin        Koothuparamba, IN                        11.82979,75.56531
```

Translations are bounded by construction: the index stores names only for the
tags you ask for, so `-languages en,ml,zh-Hans,es` costs 433 MB against 356 MB
for English alone. A Malayalam query finds the place through the trigram index
below, not a scan.

### The index is built for lookups, not for reading

`divisions-<release>.idx` is a header, a fixed-size record table (32 bytes per
record), the string blob, and a trigram table. Loading it is slicing a mapping,
so what a query costs depends only on what it touches:

| query | path | peak RSS | time |
|---|---|---|---|
| `Kerala` | exact/prefix | 21 MB | 8 ms |
| `leandro` | substring, trigram → 1 candidate | 21 MB | 10 ms |
| `കൂത്തുപറമ്പ്` | localized name, trigram | 64 MB | 12 ms |
| `Kuthuparamba` | spelling correction, trigram pieces | 144 MB | 13 ms |

Before the trigram table, the last three read all 3.58 M records and pulled
~450 MB of the file through the page cache; before the fixed-size table,
loading it at all cost 1.04 GB. The remaining peaks are file-backed pages the
kernel can reclaim, not heap: Go's heap stays at 3 MB.

The trigram table costs 55 MB (488 MB total against 433 MB without it) and is
what makes three lookups indexable:

- **substring**: intersect the two rarest trigram posting lists of the query,
  then verify the survivors;
- **localized names**: the same table covers the normalized translations, so a
  Malayalam query is a lookup, not a scan;
- **spelling correction**: pigeonhole — a name within 2 edits of the query must
  contain one of three disjoint pieces verbatim, so each piece's candidates are
  a superset, capped at 4 000 verifications, rarest piece first.

## Reverse geocode

Nearest address points from the `addresses` theme, pruned to the row groups
that cover the radius, plus the administrative chain so the answer reads in
context. Radius is capped at 2 km; "no address within the radius" is a valid,
explicit answer.

## Geocode

Two sources, because they answer different questions:

- **Place names** come from the division name index: 3 581 312 country/region/
  county/locality divisions from the `division` theme, sorted by normalized
  name. Exact, then prefix, then substring, then a spelling correction of one or
  two edits for single-word queries (`Kuthuparamba` → `Koothuparamba`).
  Built once with `./whereami index`: 1 m 10 s, 378 MB on disk, resumable per
  row group (each row group's entries are cached as a part file, so an
  interrupted build continues instead of restarting).
- **Street addresses** come from the `addresses` theme and need a focus point,
  because 477 M addresses cannot be searched by name globally: pass the fix
  neighbourhood (`-lat/-lon`) and the radius.

## Spatial analysis

The geometry engine is [`peterstace/simplefeatures`](https://github.com/peterstace/simplefeatures):
pure Go, no cgo, implementing the OpenGIS Simple Features spec with the
overlay operations machine-translated from JTS and checked against it. Buffer,
intersect, union, difference, simplify, predicates, area, length, centroid and
envelope all come from there; `internal/geom` is a thin wrapper that handles the
one thing the library cannot know — that our coordinates are degrees and the
question is in metres.

```sh
$ ./whereami analyze -lat 37.738478 -lon -122.144079 -buffer 500
buffer: 784137 m2 (0.7841 km2)  3140 m perimeter/length     # π·500² = 785398

$ ./whereami analyze -op intersect -lat 37.738478 -lon -122.144079 \
    -buffer 800 -b box.geojson
intersect: 967806 m2 (0.9678 km2)  3891 m perimeter/length

$ ./whereami stats -lat 37.738478 -lon -122.144079 -radius 300
40 places over 0.2823 km2 (142 per km2)
  christian_place_of_worship   3
  gym                          3
  automotive_repair            2
```

### Buffers adapt to the distance, not to a constant

A buffered point is a circle, and a circle in GeoJSON is a polygon — so the only
question is how many segments, and the answer should depend on the radius. The
chord error is `r·(1−cos(π/(4q)))` for `q` segments per quadrant, so `q` follows
from the tolerance:

| buffer | tolerance | segments/quadrant | points | area | error |
|---|---|---|---|---|---|
| 1 m | 1 m (loose) | 1 | 5 | 2 m² (square) | 36% short |
| 1 m | 0.5% (default) | 8 | 33 | 3.1 m² | 0.7% short |
| 1 mi (1609 m) | 1 m | 23 | 93 | 8.13 km² | 0.02% short |
| 1 mi line, 1 mi buffer | 1 m | 23 | 111 | 39.75 km² | end caps and joins |

```sh
$ ./whereami analyze -lat 37.738478 -lon -122.144079 -buffer 1 -tolerance 1
buffer: 2 m2  6 m perimeter  5 vertices  within 1.00 m of a true circle

$ ./whereami analyze -lat 37.738478 -lon -122.144079 -buffer 1609 -tolerance 1
buffer: 8126888 m2 (8.1269 km2)  10108 m  93 vertices  within 1.00 m
```

The default is 0.5% of the radius, which is 8 segments per quadrant at *any*
scale — 33 points and 0.7% area error whether you buffer 1 m or 5 km — so an
agent can ignore the parameter. Pass `tolerance_m` (or `-tolerance`) when you
want fewer vertices: `tolerance_m` at or above the radius is a 4-point square.
The segment count is capped at 64 per quadrant (256 points); past that the
polygon is finer than the data behind it.

Operations that work today: **buffer** (metres, planar or geodesic), **clip/intersect**,
**union**, **difference**, **simplify**, **area**, **perimeter/length**,
**envelope**, **centroid**, **point-in-polygon** (POI polygon search, whoami
containment), **select-in-polygon with a category histogram and density**
(`stats`), **isochrones** (`isochrone`), and **routing** (`route`, below).

What it is not:

- **Planar by default.** Buffers, areas and lengths are computed on an
  equirectangular plane about the geometry's centre: within 1% at the scale of a
  neighbourhood or a city, wrong for a continent. `-op buffer_geodesic` draws a
  true geodesic circle around a point (Vincenty direct, so the vertices are exact
  ellipsoidal destinations) and reports the area on the sphere alongside the
  planar one. Buffering a *shape* on the ellipsoid is still not implemented.

  ```sh
  $ whereami analyze -op buffer_geodesic -lat 65 -lon 0 -buffer 5000
  buffer_geodesic: 77526870 m2 (77.5269 km2)  31263 m  33 vertices  [on the sphere: 77526864 m2]
  ```

  At 65° north that ring is a circle on the ground, not a stretched one. Its area
  is the inscribed polygon's, which is the honest number: a 32-gon misses πr² by
  0.65%, and the sphere-versus-ellipsoid difference adds about that again, so a
  5 km buffer reads 77.5 km² against a true 78.5. Raise `-tolerance` precision
  (or lower it) to trade vertices for that gap.
- **No topology repair.** A self-intersecting ring is rejected when parsed
  (`polygon ring not simple`) rather than repaired, so `buffer`/`intersect` on
  invalid input fails loudly instead of returning nonsense. There is no
  `MakeValid`.
- **Isochrones are hulls.** `isochrone` loads the area a time budget could reach,
  runs Dijkstra to the cutoff and draws the convex hull of the reachable
  junctions: correct about what is reachable, but it fills in concavities — across
  a river with one bridge, the hull includes the water. A contoured polygon is
  future work.
- **Routing has no turn restrictions, elevation or transit.** `prohibited_transitions`
  is in the data and not in the router, there is no DEM, there are no GTFS
  schedules, and the cost model is free-flow (no signals, no traffic). What the
  router does have: walk/bike/drive, on-demand network loading, and pluggable
  JavaScript costs (`-weight`).
- **Not streaming.** A polygon search reads the row groups that intersect the
  bounding box, then filters; a continental polygon is many row groups.

MCP tools for analysis: `geometry_op` (buffer/intersect/union/difference/
simplify/measure) and `poi_stats` (count inside an area, histogram by category,
area and density). Both are also on REST as `/v1/geometry` and `/v1/stats`.

### You rarely have to send GeoJSON

Every result carries a **`ref`**, and every input that takes a geometry accepts a
ref instead of the coordinates:

```sh
# Whoami gives you the division ids ...
$ curl -s 'localhost:8787/v1/whoami?lat=37.738478&lon=-122.144079'
  {"locality": {"name": "San Leandro", "division_id": "3f338d7e-…"}}

# ... which resolve to the real polygon (tile fragments stitched back together)
$ ./whereami analyze -op measure -division 3f338d7e-ecbb-482a-8614-ffe902363e8b \
    -lat 37.738478 -lon -122.144079
measure: 40104630 m2 (40.1046 km2)  33050 m perimeter  source division  ref geo_c8f197a75527

# ... and that ref is a handle for the next call
$ ./whereami analyze -op buffer -a-ref geo_c8f197a75527 -meters 300
buffer: 49562829 m2 (49.5628 km2)  30381 m  source ref  ref geo_b190be54664e
```

- **Refs (`geo_…`)** are the hash of the geometry's text, so the same shape always
  has the same id. They are stored in `<cache>/shapes` and capped at 2 000 files,
  oldest reaped first, so a reference survives a restart but can expire —
  the error says so and asks for the geometry instead.
- **Division ids** need a hint point, because Overture's files are indexed
  spatially, not by id: the divisions tile that contains the hint is searched for
  that `division_id`, and the neighbouring tiles are walked while the division
  keeps appearing, so a city spanning four tiles is stitched back into one
  polygon (San Leandro read 8 km² from one tile, 40.1 km² stitched, against a real
  40.2 km²).
- **Every id a result carries can be handed back**, as long as you also pass the
  point the result already gave you — that hint is what turns a scan into a
  lookup:

  | id | comes from | resolves to | how |
  |---|---|---|---|
  | `division_id` | `where_am_i`, `geocode`, `reverse_geocode` | polygon | the divisions tiles, stitched across clips |
  | `gers_id` (place) | `poi_search` | point | the z14 places tile at the hint |
  | `gers_id` (address) | `reverse_geocode` | point | the address row group at the hint |
  | `ref` (`geo_…`) | any geometry result | geometry | the shape store |

  Every result also carries a **handle** that packs the id and the hint into one
  string, so it can be passed on its own:

  ```
  ove:<kind>:<id>;<geohash>     extended: locates itself, no other arguments
  ov:<kind>:<id>                plain: needs hint_lat/hint_lon from the caller
  ```

  ```sh
  $ ./whereami poi -lat 37.738478 -lon -122.144079 -radius 300 -name koolfi -json | jq -r '.items[0].handle'
  ove:place:9fe29ef4-d2ab-4fc8-acfd-c49a3e9828e6;9q9nsw1

  $ ./whereami analyze -op buffer -handle 'ove:place:9fe29ef4-…;9q9nsw1' -meters 150
  buffer: 70233 m2  941 m  33 vertices  source place  ref geo_aed1513ef502
  ```

  The hint is a 7-character geohash (~150 m), not a coordinate: it only has to
  put the resolver in the right tile, so it stays short and does not claim more
  precision than it has. The kind stays in the string because it decides which
  archive is opened — inferring it would mean fetching a 5 MB places tile to
  discover that a division id lives in a 140 KB one.

  ```jsonc
  {"op":"buffer","place_id":"9fe29ef4-…","hint_lat":37.738478,"hint_lon":-122.144079,"meters":150}
  → {"source":"place","area_m2":70572,"ref":"geo_b8d986cdc312"}
  ```

  Without a hint there is nothing to look in: Overture is indexed spatially, not
  by id, so an id alone means scanning 99 M places. The hint is never guessed.

## Routing (first slice)

`whereami route` walks, bikes or drives between two points over Overture's own
network: connectors are the nodes, segments the edges, no OSM file involved.

```sh
$ whereami route -from 45.5231,-122.6817 -to 45.5152,-122.6784 -mode walk -pad 0.02
walk route: 1238 m, 14.7 min, 17 nodes (snapped 19 m / 3 m)
      62 m    0.7 min  Southwest Oak Street
     163 m    1.9 min  Southwest 10th Avenue
     80 m    1.0 min  Southwest Washington Street
```

Against OSRM on the same two points, downtown Portland:

| mode | ours | OSRM | distance |
|---|---|---|---|
| walk | 1238 m / 14.7 min | 1215 m / 16.2 min | +1.9% |
| bike | 1251 m / 4.6 min | 1276 m / 5.8 min | −2.0% |
| drive | 1256 m / 1.5 min | 1275 m / 3.6 min | −1.5% |

Distances agree within 2%, which is the check that matters: the graph is the
right graph. Times do not, and the reason is honest — the cost model is
free-flow at posted class speeds with no turn penalties, no traffic signals and
no crossing delays, so driving comes out ~2× optimistic downtown and walking
~10% fast. Those penalties are the next piece of work, not a bug in the search.

### It pulls the road it needs, as it needs it

A bbox up front is a guess: too small and there is no path, too big and it reads
a city it never touches. So `route` is on-demand by default — it loads the row
groups around both ends, runs A*, and when there is no path it widens around the
*six settled nodes that came closest to the destination* and tries again. One
frontier is not enough: a single one can sit behind a river with no bridge for
kilometres.

```sh
$ whereami route -from 45.5231,-122.6817 -to 45.5005,-122.4300 -mode drive
on demand: 4 loads, 190046 segments, 246558 nodes, 0.0 MB, 7.1s
  widened at [45.4061,-122.6038]
drive route: 23058 m, 21.4 min, 169 nodes (snapped 47 m / 33 m)
```

Every row group read is kept as a part file, so the next route that touches the
same ground reads nothing: **17 s cold, 7 s warm** for the same 26 km trip, and
3.8 s once the graph build dominates. Snapping tries the three nearest nodes at
each end, because the closest node to a point in a parking lot can be a
three-node footway island.

`-bbox` still exists when you want an area extracted up front.

Snapping is component-aware: a graph built from a few row groups fragments into
thousands of components, most of them two-node driveway stubs, and the nearest
node to a bar is usually one of those. Snapping therefore only considers nodes in
a component of at least 20, preferring the biggest component within a kilometre,
which took bike routing from "impossible however far the search widened" to
working everywhere it was tried.

Worked example, Taylor's Bar and Grill to The Flamingo, Redlands CA:

```sh
$ whereami route -from 34.04779886,-117.21945157 -to 34.05834824836519,-117.18221957293684 -mode bike
on demand: 1 loads, 42710 segments, 55651 nodes, 0.0 MB, 1.3s
bike route: 4007 m, 14.8 min, 38 nodes (snapped 72 m / 46 m)
   1644 m    6.1 min  Barton Road
   1755 m    6.5 min  Brookside Avenue
    268 m    1.0 min  West Citrus Avenue
    339 m    1.3 min  Orange Street
```

OSRM's bike route for the same pair is 4 092 m and 17.4 min: 2% longer, and the
time difference is the cost model again — ours has no junction delay.

Limits, measured rather than guessed:

- No turn restrictions yet (`prohibited_transitions` is in the data, not in the
  router), no elevation, no transit, no access-restriction time windows, and one
  query at a time — a country needs contraction hierarchies.

### Plugging in your own traversal cost

The cost model is a hook, not a constant: `-weight` takes a JavaScript file (or
source, run in [goja](https://github.com/dop251/goja) — pure Go, no cgo) that
defines `weight(t)` and returns a multiplier on an edge's travel time.

```js
// The UPS rule: avoid left turns by making them expensive.
function weight(t) {
  if (t.turn_deg < -45) return 15;
  return 1;
}
```

Runnable copies live in `examples/weights/`: `no-left-turns.js`,
`left-turn-budget.js` (per-path state) and `downtown-budget.js` (a metre budget
over an area).

`t` carries `metres`, `seconds`, `class`, `name`, `from`/`to` as `[lon, lat]`,
the previous edge's `prev_class`/`prev_name`, and `turn_deg` — signed, positive
to the right. Taylor's Bar and Grill to The Flamingo, Redlands:

| weight | route | real time | search objective |
|---|---|---|---|
| none | 4 007 m via Barton Rd → Brookside Ave → W Citrus Ave | 4.8 min | 4.8 min |
| no left turns | 7 126 m via California St and the 10 | 6.3 min | 6.6 min |
| downtown ×3 | 6 163 m via Alabama St and the 10 | 5.9 min | 8.6 min |

The table's last column is why the router reports both `seconds` and
`costed_seconds`: a weight function changes what the search minimises, not how
long the drive takes. Results are cached per (previous edge, edge) pair, so a
script runs once per traversal no matter how often A* relaxes it.

Weights are sanitised, not trusted: a negative or NaN result becomes 1, anything
over 1000 is clamped (a weight should discourage an edge, not forbid it), and a
script that throws fails at startup rather than mid-route.

#### Two kinds of memory: a route is a search *and* a journey

- **`journey`** is a plain JS object created fresh for each routing run and
  shared by every `weight()` call in it. Totals, caches, "have I seen this
  street" — anything JavaScript can hold.
- **`t.state`** is **per path**, numbers only. A* explores many partial paths at
  once, so one global left-turn counter would let one branch's turns leak into
  another. Each search node carries its own state, forked from its predecessor,
  and a candidate that loses (worse g) is discarded along with the state it had
  accumulated.

A journey budget — no more than a kilometre of driving inside downtown Redlands:

```js
function weight(t) {
  var used = t.state.downtown_m || 0;
  var inDowntown = t.from[0] > -117.205 && t.from[0] < -117.165 &&
                   t.from[1] > 34.040 && t.from[1] < 34.070;
  if (inDowntown) used += t.metres;
  t.state.downtown_m = used;
  return used > 1000 ? 25 : 1;
}
```

| weight | route | real time |
|---|---|---|
| none | 4 007 m straight through downtown | 4.8 min |
| 1 km downtown budget | 8 235 m, around the edge via California St | 6.8 min |

The same script shape gives the UPS rule with a per-journey left-turn budget
(`if (t.turn_deg < -45) lefts++` and penalise past the limit), a "don't return to
a street you have already used" rule, or a cumulative climb limit once
elevation exists.

## Scanning a country

`poi_search` is built for a bounded area: it projects a dozen columns and throws
most of them away. Finding *every* Denny's in the United States needs the other
shape — read three columns over the whole country, once, and keep the rows that
match:

```sh
$ whereami scan -bbox -125,24,-66,50 -name "denny's,dennys,la quinta" \
    -parts ~/.cache/whereami/scan/places -workers 8 -out us.json
   1952/1952 row groups scanned (0 from cache), 4585 matches, 2678.1 MB, 5m20s
```

- **Resumable per row group.** Each row group's matches are cached as a part
  file, including "scanned, found nothing", so an interrupted sweep continues
  instead of restarting. A second run is a merge of the parts.
- **Several patterns per pass**, tagged in the output, so Denny's and La Quinta
  cost one sweep rather than two.
- **Same data, 15× cheaper than box queries** for this job: the DFW box took
  101 s and 89 MB per chain through `poi_search`, and 13.6 s and 87 MB for both
  chains through `scan`.
- Measured cost for the whole US: 1 974 row groups, 2.7 GB, ~6 minutes at
  8.4 MB/s with 8 workers.

Worked example, with numbers and caveats: [docs/dennys-la-quinta.md](docs/dennys-la-quinta.md)
(101 Denny's/La Quinta pairs within 250 m, median 94 m).

## REST and MCP

```sh
$ ./whereami serve -addr :8787
$ curl 'localhost:8787/v1/whoami?lat=34.0366&lon=-117.2038'
$ curl 'localhost:8787/v1/reverse?lat=37.738478&lon=-122.144079'
$ curl 'localhost:8787/v1/geocode?q=Kuthuparamba'
$ curl 'localhost:8787/v1/poi?lat=37.738478&lon=-122.144079&radius_m=300&name=koolfi'
$ curl -X POST localhost:8787/v1/poi -d '{"polygon":{...},"categories":["cafe"]}'
```

| REST | MCP tool |
|---|---|
| `GET /v1/whoami` | `where_am_i` |
| `GET /v1/reverse` | `reverse_geocode` |
| `GET /v1/geocode` | `geocode` |
| `GET/POST /v1/poi` | `poi_search` |
| `POST /v1/geometry` | `geometry_op` |
| `POST /v1/stats` | `poi_stats` |

The MCP server is stdio, so stdout carries JSON-RPC only and every diagnostic
goes to stderr:

```json
{"mcpServers": {"whereami": {"command": "whereami", "args": ["mcp"]}}}
```

Tool inputs are flattened scalars (an LLM fills in `lat`/`lon` better than a
nested point), each tool returns a one-line text summary plus the full
structured result, and errors come back as `isError` results rather than
protocol errors.

## Try it

```sh
go build -o whereami ./cmd/whereami

# one-off: build the division name index (geocode by place name needs it)
./whereami index

# the four operations
./whereami whoami  -lat 34.0366 -lon -117.2038
./whereami reverse -lat 37.738478 -lon -122.144079 -radius 120
./whereami geocode -q Kuthuparamba
./whereami poi     -lat 37.738478 -lon -122.144079 -radius 300 -name koolfi

# the same thing as a service
./whereami serve -addr :8787
./whereami mcp

# time one point-radius POI query, cold then warm, over the block cache
./whereami bench -lat 45.5231 -lon -122.6765 -radius 500 -category cafe

# list the parquet parts for a theme/type
./whereami info -theme places -type place
```

Flags for `bench`: `-release` (pin a release, default tracks `latest`),
`-block` (block size), `-disk` (block cache dir, default
`$XDG_CACHE_HOME/whereami/blocks`), `-max-rg`, `-limit`.

## Layout

```
cmd/whereami          whoami / poi / tile / bench / info / version
internal/overture     catalog.go  STAC: release, items, parquet + PMTiles URLs
                      fetch.go    ranged ReaderAt: blocks, coalescing, caches
                      parquet.go  footer, row-group bbox stats, pruning
                      rows.go     column projection, bbox decode
internal/pmtiles      PMTiles v3: header, Hilbert TileID, directories, tiles
internal/mvt          Mapbox vector tiles: protobuf, geometry commands
internal/geo          Rect, haversine, WKB parse, point-in-polygon
internal/where        whoami: points pass + containment; poi: radius, polygon, categories
internal/api          request/response types shared by REST and MCP
```

The Overture feature columns this needs are already pinned in
`internal/overture`; `places` uses `basic_category` + `taxonomy` (the `categories`
property was removed in the September 2026 release).

## Tests

```sh
go test ./...
```

The fetch tests run against an `httptest` file server and assert the properties
that matter: one small read is one GET, a cached read is no GET, a small read
straddling a block boundary does not drag in the neighbours, a large read is one
GET, a fresh process over a warm disk cache makes no requests at all, and cache
entries from different block sizes never mix.

`internal/where` tests the merge rules (a containing polygon beats a nearby
point, coarse levels take the larger overlapping polygon and fine levels the
smaller, the label names only what you are inside, finest first) and the POI
rules (category and hierarchy matching, GeoJSON polygons with holes,
multi-polygons, area defaults and limits). Two opt-in
tests check the network paths against a saved blob:

```sh
WHEREAMI_URL=... WHEREAMI_REF=/tmp/z0.tile go test ./internal/overture -run Remote
WHEREAMI_PMTILES=... WHEREAMI_REF=/tmp/z0.tile go test ./internal/pmtiles -run Remote
```

## License

Source-available, **not** open source: [PolyForm
Noncommercial 1.0.0](LICENSE) — free for any noncommercial purpose (personal
study, hobby projects, research, experiment, and charitable, educational,
public research, public safety, public health, environmental and government
organisations), with commercial use reserved for a separate agreement.

Third-party modules keep their own licenses (see [THIRD_PARTY.md](THIRD_PARTY.md)),
and Overture Maps data stays under CDLA-Permissive-2.0 with its per-source
attribution terms — caching and serving that data is governed by those terms,
not by this repository's license.
