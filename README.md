# where-am-i

Answer "where am I?" from [Overture Maps](https://overturemaps.org) data, exposed
as a REST service and as a stdio MCP server. Plan: [PLAN.md](PLAN.md).

Status: `whoami` and `poi` work. Reverse geocode and geocode are next, then the
REST and MCP transports.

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

## where am I?

```sh
$ ./whereami whoami -lat 45.5231 -lon -122.6765 -polygons
Old Town, Portland, Multnomah County, Oregon, United States
  fix 45.52310,-122.67650  release 2026-12-16.0
  in   country       United States                          0.0 m
  in   region        Oregon                                 0.0 m
  in   county        Multnomah County                       0.0 m
  in   locality      Portland                               0.0 m
  in   macrohood     Old Town                               0.0 m
  near neighborhood  Chinatown                            274.7 m
  near microhood     Ankeny Square                        179.5 m
```

Two passes, because they answer different questions:

1. **Points** (`internal/where/whoami.go`, parquet). The `divisions` theme puts a
   representative point on every division, so one pruned row group (22 337 rows,
   1 of 256) names the nearest locality/neighbourhood/microhood and how far away
   each is. Cheap, works anywhere in the world, says "near", never "in".
2. **Containment** (`internal/where/containment.go`, PMTiles). Real point-in-polygon
   against `divisions.pmtiles`: the fix's z12 tile is **140 KB** and carries the
   polygons of the neighbourhoods, the city, the county, the state and the
   country. That is what turns "Chinatown is 275 m away" into "you are in Old
   Town", and it costs one GET instead of the 68 MB the `division_area` parquet
   row groups wanted for the same answer.

Measured on this machine, Portland:

| | GETs | bytes | time |
|---|---|---|---|
| whoami, points only, cold | 7 | 6.8 MB | 4.2 s |
| whoami, points only, warm | 0 | 0 | 250 ms |
| whoami with polygons, cold | 8 | 7.9 MB | 5.5 s |
| whoami with polygons, warm | 0 | 0 | 320 ms |

Almost all of the cold cost is the ~5 MB parquet footer for the points pass.
Since a PMTiles z12 tile already carries the division points as well, the next
optimisation is to drop the parquet pass from this path entirely — that should
make whoami one ~150 KB request, cold.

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

## Try it

```sh
go build -o whereami ./cmd/whereami

# the administrative chain around a fix
./whereami whoami -lat 45.5231 -lon -122.6765 -polygons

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
