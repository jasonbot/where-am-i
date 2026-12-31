# whereami — Overture-backed geocoding service (REST + stdio MCP)

Status: proposal, v0. Everything in §1 was measured on this machine against the live
public bucket, not guessed.

---

## 1. What I verified first (numbers are real)

Overture's public bucket answers unauthenticated HTTP `Range` requests (`206 Partial
Content`, `Accept-Ranges: bytes`). That is the whole trick: a Go process can read a
planet-scale GeoParquet dataset with no DuckDB, no CGO, no ETL.

Latest release, from `https://stac.overturemaps.org/catalog.json`:

| theme / type | files | bytes/file | rows/file | rowgroups | planet rows | planet size |
|---|---|---|---|---|---|---|
| places / place | 16 | 816 MB | 6.20 M | 512 | ~99 M | ~13 GB |
| addresses / address | 64 | 395 MB | 7.46 M | 256 | ~477 M | ~25 GB |
| divisions / division (points) | 1 | 586 MB | 4.71 M | 256 | 4.71 M | 586 MB |
| divisions / division_area (polygons) | 8 | 790 MB | 143 k (`id` unique) | 128 | ~1.1 M | ~6.3 GB |

Release `2026-12-16.0` (`latest`). Two facts that make the design work:

1. **Row groups are spatially clustered.** Reading only the footer (no data pages)
   gives a per-row-group bbox index. Sampled from a places file:
   `rg96 x[-99.145,-99.126] y[19.282,19.397]`, `rg48 x[-100.756,-99.245]`. A 1 km
   POI query therefore touches 1–2 row groups ≈ **1.9 MB compressed**, not 816 MB.
2. **Footer + row-group stats are cheap and already a spatial index.** Opening a
   file = 3 HTTP calls, 3.2 MB, ~0.5–1.4 s. Cache 16 footers and you have a
   planet-wide spatial index for places in ~48 MB of RAM.

The bad news, also measured: parquet-go over a naive `ReadAt` does **145 HTTP GETs
to read one 1.9 MB row group (11.6 s)** — one tiny GET per page, latency-bound.
That is the one component that must be written carefully (§3.2). Target after
coalescing: **6–10 GETs, < 1 s per row group**.

Column sets confirmed from the footers (only what we need, per type):

- `place`: `id, geometry, bbox, names.primary, names.common, brand, addresses,
  basic_category, taxonomy.primary, taxonomy.hierarchy, operating_status,
  confidence, websites, phones`
- `address`: `id, geometry, bbox, street, number, unit, postcode, postal_city,
  address_levels, country`
- `division`: `id, geometry, bbox, subtype, admin_level, class, names.primary,
  names.common, country, region, hierarchies[].{division_id,subtype,name},
  parent_division_id, population, capital_division_ids, is_land`
- `division_area`: `id, geometry, bbox, subtype, admin_level, class, names.primary,
  country, region, division_id, is_land, is_territorial`

`division.hierarchies` is a precomputed ancestor chain — it makes "where am I"
mostly a lookup, not a graph walk.

Note for v0: places `categories` was **removed in the September 2026 release**;
filtering uses `basic_category` + `taxonomy.hierarchy`.

---

## 2. Shape of the service

One module, one binary, one core package; REST and MCP are thin adapters over the
same four functions.

```
whereami
├── serve            # REST on :8787
├── mcp              # MCP over stdio (JSON-RPC 2.0, newline delimited)
├── warm --bbox|--region   # pre-fetch tiles for an area (optional, same code path)
├── geocode|reverse|whoami|poi   # one-shot CLI, for debugging/scripts
└── prune            # cache GC
```

| core fn | REST | MCP tool |
|---|---|---|
| `Geocode(q, focus, limit)` | `GET /v1/geocode?q=&focus=lat,lon&limit=` | `geocode` |
| `Reverse(lat,lon,radius,limit)` | `GET /v1/reverse?lat=&lon=&radius=` | `reverse_geocode` |
| `WhoAmI(lat,lon)` | `GET /v1/whoami?lat=&lon=` | `where_am_i` |
| `POI(query)` | `POST /v1/poi` (point+radius or GeoJSON polygon, +categories) | `poi_search` |

MCP framing rules: **stdout carries only JSON-RPC**; every log line goes to stderr.
Use the official `github.com/modelcontextprotocol/go-sdk` v1.9.1 with
`mcp.StdioTransport` — tool JSON schemas come from the input structs, so REST and
MCP can share the same request types. Fallback if we want zero framework: ~200
lines of `initialize` / `tools/list` / `tools/call` handling.

REST is `net/http` with Go 1.27 method patterns (`GET /v1/geocode`), no router dep.
Every response carries `"release":"2026-12-16.0"` so results are reproducible and
a schema change is visible to callers.

Bound the blast radius on both transports: max row groups per request (24), max
bytes fetched (32 MB), request timeout 10 s, `Retry-After`-style 429 when the
fetcher is saturated.

---

## 3. Data access: on-demand, cached per row group

### 3.1 Catalog layer (`internal/overture/catalog.go`)

1. `GET stac.overturemaps.org/catalog.json` → `latest` (cached 24 h, disk).
2. `GET /<release>/<theme>/<type>/collection.json` → items, each with the AWS/Azure
   `href` and a bbox. Cache on disk per release (immutable).
3. Map query bbox → candidate file set. For places/addresses this is normally one
   file; for division_area, up to 8.

`--release` pins a release; default tracks `latest` but only after a warm cache hit
(never silently mix releases inside one cache dir — the dir is keyed by release).

### 3.2 Parquet-over-HTTP layer (`internal/overture/fetch.go`) — the one real piece of work

- `httpReaderAt`: implements `io.ReaderAt` over HTTP range GETs with
  - **range coalescing**: one GET per contiguous span, spans merged when the gap is
    < 256 KB and extended to a 1 MB minimum, so 145 page GETs collapse to a handful;
  - **block cache**: 4 MB blocks, in-memory LRU (`tidwall/hashmap` + intrusive list),
    default 256 MB, plus optional on-disk block cache with `O_DIRECT`-free plain
    files keyed by `(file, block)`;
  - bounded parallelism (`errgroup`, 4–8 GETs in flight) and per-request byte budget.
- **row-group pruning**: from the footer, keep row groups whose `bbox.{xmin,ymin,xmax,ymax}`
  stats intersect the query rect (stats are DOUBLE — decode accordingly). No spatial
  index files to build; the Parquet footer *is* the index.
- **column projection**: build a narrow struct per type and read through
  `parquet.NewGenericReader[T]`, or `parquet.ConvertRowGroup(rg, conv)` to drop
  unneeded leaves. Must confirm skipped columns are never paged in — if parquet-go
  can't guarantee it, fall back to `apache/arrow-go/v18/pqarrow` (supports explicit
  column selection) at the cost of a bigger dependency tree.

### 3.3 Tile cache (`internal/store`)

Unit = one row group of one type. A cold query in a new area downloads 1–3 row
groups (~2–6 MB) and writes a decoded shard:

```
~/.cache/whereami/2026-12-16.0/place/<file-hash>/rg00x1.sqlite-ish
```

v0 writes `jsonl.gz` per row group (inspectable, ~5 min of work) and loads it into
memory structures on demand; v1 can switch to a fixed-width binary + mmap if the
numbers justify it. `warm --bbox` is just "walk the same pruning logic and
materialise every tile in the rect", so there is exactly **one** fetch code path —
no separate ingest pipeline to keep in sync.

Memory per hot tile: ~30 k addresses or ~15 k places → a few MB as Go structs plus
an `rtred` R-tree. Hot-set cap with LRU eviction (`--mem`, default 512 MB).

Why not DuckDB(CGO) or overturemaps-py: both are fine for analysis, but this needs
a single static binary with no Python and no CGO, and the footer-pruning path above
already gives per-request locality.

---

## 4. The four modalities

### 4.1 `whoami(lat, lon)` — "where am I"

Two passes, cheap first:

1. **Points pass** (fast, always available): in-memory/`rtred` index over
   `division` points (4.71 M, ~200 MB compact, one 586 MB file — a one-time warm).
   Nearest point per subtype within 5 km gives an instant answer including the
   `hierarchies` chain.
2. **Polygon pass** (authoritative): candidate `division_area` row groups from bbox
   stats → bbox prefilter → exact point-in-polygon (`tidwall/geojson`
   `Polygon.WithinPoint`), prefer `is_land = true`, drop maritime/territorial
   duplicates, keep the best rank per subtype
   (`country > dependency > region > county > localadmin > locality > macrohood > neighborhood`).

Response: an ordered list, each entry `{subtype, name, division_id, admin_level,
distance_m, contains: bool}` — `contains` distinguishes "you are in X" from "X is
1.2 km away", which is what makes neighborhood answers actually useful when the
address sits just outside a named district. Plus:

- `label`: `"Alberta Arts District, Portland, Multnomah County, Oregon, United States"`
  built from the containment chain (one line, LLM-friendly; also what the MCP tool
  returns first).
- `nearby`: up to 3 nearest neighborhoods/localities within 5 km by distance.
- `country_code`, `release`.

### 4.2 `poi(point|polygon, radius_m, categories, limit)`

- Geometry: point+radius or GeoJSON `Polygon`/`MultiPolygon` (bbox from geometry,
  then exact pip).
- Prune by row-group bbox stats, decode only the place columns needed.
- Category filter over `taxonomy.primary` **and** `taxonomy.hierarchy` (`contains`
  semantics), so `restaurant` matches a `casual_eatery`, and `--category
  food_and_drink` catches the whole subtree. `basic_category` for coarse lists.
- Default `operating_status = open` (overridable), drop `confidence < 0.4`
  (overridable).
- Rank by distance (`tidwall/geojson` point distance) or confidence.
- Each hit: `name, primary_category, hierarchy, distance_m, address, confidence,
  phones, websites, gers_id, lon, lat`.

### 4.3 `reverse(lat, lon, radius_m)` — reverse geocode

Nearest address points in the row-group tiles covering the radius, exact haversine,
interpolate nothing (Overture has no street ranges). Response includes the address
components, `distance_m`, and the whoami containment chain (locals call it "the
nearest address to you is 14 m away, in X"). No address within the radius → return
the divisions and an explicit `"nearest_address": null`, never a fabricated one.

### 4.4 `geocode(q, focus?)` — address → point

Honest about scope, because global fuzzy geocoding over 477 M addresses is a
different product:

- Parse to `{number, street, unit, locality, region, postcode}` with a small
  heuristic parser (`internal/addr`); tolerate abbreviations (`St/Street`, `NE`,
  `Apt/#`), fold case, strip punctuation.
- **With `focus` or `bbox`** (or a cached warm region): prune row groups by bbox,
  match normalized street (token-set + Levenshtein ≤ 1 per token) and exact house
  number, then rank: number+street exact > street > postcode/locality.
- **Without a scope**: match against the *divisions* name index only (4.71 M names,
  `tidwall/btree` prefix index, built once) → "Portland, Oregon" style results
  with a representative point. Global address geocoding arrives only as warmed
  regions grow; the API says which mode it used via `"scope":"region|admin"`.
- Response entries: `matched_address, lon, lat, components, confidence,
  gers_id, scope, score`.

---

## 5. Repo layout

```
where-am-i/
  go.mod
  cmd/whereami/main.go              # subcommands
  internal/overture/catalog.go      # STAC: release, items, file bbox
  internal/overture/fetch.go        # httpReaderAt: coalesce, blocks, budget
  internal/overture/prune.go        # footer stats -> rowgroups, column projection
  internal/overture/types.go        # narrow structs per feature type
  internal/store/store.go           # cache dir layout, tiles, LRU, prune
  internal/index/rtree.go           # rtred wrapper (rect + kNN ring search)
  internal/index/names.go           # btree prefix/trigram index (divisions, streets)
  internal/geo/whoami.go
  internal/geo/poi.go
  internal/geo/reverse.go
  internal/geo/geocode.go
  internal/geo/addr.go              # address parser/normalizer
  internal/api/http.go              # REST
  internal/api/mcp.go               # MCP stdio
  internal/api/types.go             # shared request/response structs
  docs/PLAN.md
```

Dependencies (all pure Go, no CGO):

| module | version | use |
|---|---|---|
| `github.com/parquet-go/parquet-go` | v0.34.2 | GeoParquet footer + row groups over `io.ReaderAt` |
| `github.com/modelcontextprotocol/go-sdk` | v1.9.1 | MCP stdio server |
| `github.com/tidwall/rtred` | v0.1.2 | R-tree (rects, kNN rings) |
| `github.com/tidwall/btree` | v1.8.2 | sorted name/postings index |
| `github.com/tidwall/geojson` | v1.4.6 | pip, distance, rect, GeoJSON parse/encode |
| `github.com/tidwall/gjson` | v1.22.3 | JSON field extraction on GeoJSON payloads |
| `github.com/tidwall/hashmap` | latest | block/tile LRU |

(`apache/arrow-go/v18` v18.9.0 only if column projection forces it.)

---

## 5a. What the whoami milestone changed in the design

- **PMTiles is the access path for point queries, not parquet.** `divisions.pmtiles`
  is 20.3 GB over range requests, but a z12 tile is 140 KB and holds every
  polygon that can contain a fix, neighbourhoods included. The parquet
  `division_area` row groups wanted 68 MB for the same answer. The parquet path
  stays for things PMTiles can't do: bulk extracts, the address index, and the
  global division point index.
- **Cold whoami is still dominated by the ~5 MB parquet footer** of the points
  pass, and that pass is now redundant for point queries: the z12 tile carries
  the division points too. Dropping it should make whoami a single ~150 KB
  request. That is the next 2–3 hours of work, not a milestone.
- Two silent-corruption traps worth remembering: the PMTiles tile index is a
  **Hilbert** position (not z-order), and a block cache must key on block size.

## 5b. Offline, eviction and locales

- **`warm`** pulls a region: division tiles at the zooms whoami reads (widened to
  the 5 km default look radius) plus the places and addresses row groups that
  intersect it. After `warm -lat 37.738478 -lon -122.144079 -radius 1000`
  (18.5 MB, 7.7 s), whoami, poi and reverse in that box all report **0 GETs**.
- **`prune`** trims the block cache: first every directory belonging to a release
  other than the pinned one, then oldest blocks until under a size cap
  (`-max`, default 2048 MB). The real cache went 611 → 314 MB and a second run
  is a no-op. Block directories carry a `.url` file so the reaper knows which
  release they belong to.
- **Budgets** — a per-query byte budget (32 MB default, `-budget`) stops a query
  mid-scan and sets `truncated`, and the fetcher now has a global in-flight cap
  (16) on top of the per-file one (6), so a burst of requests cannot open
  unbounded GETs.
- **Locales are in the data.** `names` carries per-language names keyed by
  BCP-47-ish tags (`ml`, `zh-Hans`, `pt-BR`, `zh-Hant-HK`); `whoami -lang ml`
  answers കണ്ണൂര്‍ ജില്ല, കേരളം, ഇന്ത്യ for Kuthuparamba. Every division reports
  `name_lang` so callers see where it fell back.
- **Name index** — v3 layout: header, a fixed-size record table (32 bytes per
  record: four offsets and two coordinates), then the string blob. Loading is
  now slicing the mapping instead of walking 3.58 M entries, so an exact or
  prefix geocode peaks at **20 MB RSS** (it was 1.04 GB when the file was read
  and every string copied). Only a query that falls back to the whole-index
  substring or localized-name scan pulls the blob through the page cache, and
  that shows up as ~446 MB of *file-backed, reclaimable* pages rather than heap.
- **Trigram index** — the fallback lookups (substring, localized names, spelling
  correction) used to scan all 3.58 M records and pull ~450 MB through the page
  cache. A trigram table (+55 MB) turns them into candidate generation:
  intersect the two rarest posting lists, verify the survivors; fuzzy search uses
  the pigeonhole split of the query into disjoint pieces. Measured peaks: 21 MB
  exact, 21 MB substring, 64 MB Malayalam, 144 MB fuzzy — all 8–13 ms.
- **Localized names in the index** — `index -languages en,ml,zh-Hans,es` stores
  those tags per division (bounded by construction: 433 MB against 356 MB for
  English alone), `geocode -lang ml` labels the hit കൂത്തുപറമ്പ്, and a Malayalam
  query finds the place even though the primary name is English.

## 5c. Geometry: what the ecosystem offers, and what we took

Survey of cgo-free Go options, for the record:

| library | what it gives | verdict |
|---|---|---|
| `peterstace/simplefeatures` | OpenGIS Simple Features, buffer/intersect/union/difference/simplify, predicates, prepared geometries, WKB/WKT/GeoJSON; overlay ops are a machine translation of JTS checked against JVM JTS | **chosen** — the only one that does real overlay *and* buffer in pure Go |
| `akavel/polyclip-go`, `engelsjk/polygol` | Martinez-Rueda boolean clipping (union/intersect/difference/xor) on polygons | good and small if you only need clipping; no buffer, no lines/points |
| `golang/geo/s2` | spherical geometry: cell covering, polygon boolean ops on the sphere, caps | the right tool for planet-scale radius/index work; no planar buffer, different mental model |
| `tidwall/geojson` + `tidwall/geometry` | predicates (within/intersects), point-to-line distance, circles (Tile38's guts) | what we already use for cheap predicates; no overlay |
| `paulmach/orb` | geometry types, planar helpers, geojson/mvt encodings | handy, but overlay came from an external clipper |

Taken: simplefeatures behind `internal/geom`, which projects to a local metre
plane for buffers/areas (an equirectangular plane about the geometry's centre:
<1% error at city scale) and leaves the overlay maths to the library.

New surface: `geometry_op` (buffer/intersect/union/difference/simplify/measure)
and `poi_stats` (select-in-polygon with a category histogram and density), on
MCP and as `/v1/geometry` and `/v1/stats`.

Handles instead of payloads: every result returns a content-addressed `ref`
(`geo_…`, stored under `<cache>/shapes`, capped oldest-first) and every geometry
input accepts one; division ids resolve to real polygons by searching the tile
that holds the hint point and stitching the neighbouring tiles (tile geometry is
clipped, so a single tile under-reported San Leandro as 8 km² against a real
40.2 — stitched it reads 40.1). All three id kinds resolve
given the hint point every result carries: `division_id` to a stitched polygon,
place `gers_id` to its point from the z14 tile, address `gers_id` to its point
from the address row group. Without a hint there is nothing to look in —
Overture is indexed spatially, so an id alone is a scan over 99 M places.

Results carry a handle that packs the hint in: `ove:<kind>:<id>;<geohash>`
(extended, self-locating) or `ov:<kind>:<id>` (plain, needs the caller's hint).
The hint is a 7-character geohash (~150 m) because it only has to choose a tile;
the kind stays explicit because inferring it costs a 5 MB place tile instead of a
140 KB division tile.

## 5d. Buffer segment count follows the tolerance

The buffer was a fixed 64-segment circle, which is wrong at both ends: absurd
detail for a 1 m buffer, and a 12 m error for a 10 km one. The chord error is
`r·(1−cos(π/(4q)))`, so `q` is solved from a tolerance instead: default 0.5% of
the radius (8 segments/quadrant, 33 points, 0.7% area error at every scale),
`tolerance_m ≥ radius` gives a 4-point square, and a mile buffered within a metre
gets 23 per quadrant. Results report `vertices` and `tolerance_m` so a caller can
see what it got.

## 5e. Routing: the third-party picture

Surveyed for cgo-free Go, checking each `go.mod` for C dependencies:

| library | what it is | cgo | fit |
|---|---|---|---|
| `tidwall/tinyqueue` | binary-heap priority queue, zero deps | no | drop-in for `container/heap` in the A* |
| `tidwall/geodesic` | GeographicLib port, 5–15 nm distances | no | if geodesic length ever matters |
| `tidwall/cell`, `rtree`, `rtred`, `geoindex` | z-order cells, R-trees, spatial index | no | snapping and spatial joins |
| `tidwall/tile38` | geofencing server, not a router | no | — |
| `LdDl/ch` | contraction hierarchies + bidirectional Dijkstra, maneuver restrictions, isochrones, 55★, Apache-2.0 | no | the upgrade for country scale |
| `LdDl/osm2ch` | OSM PBF → CH input CSV, turn restrictions | no | preprocessing if we ever import OSM |
| `LdDl/horizon` | map matching + routing over a road graph | no | snapping GPS traces later |
| `LdDl/go-raptor` | RAPTOR (timetable routing) | no | the transit leg |
| `Vector-Hector/bifrost` | all-in-one street + transit router (A*, RAPTOR, GTFS, OSM) | no | reference design; 4★, last push 2024, don't depend on it |
| `fzipp/astar`, `soniakeys/graph`, `gonum/graph/path`, `yourbasic/graph` | generic A*/Dijkstra/K-shortest | no | ours already beats these on turn costs and modes |
| `coopgo/gtfs`, `sutanmufti/gtfs-parser` | GTFS schedule parsers | no | transit ingest |

Nothing in the ecosystem reads Overture's transportation theme; every router
above expects OSM PBF. Given our graph is already built from Overture and the
hand-rolled A* matches OSRM within 2% on distance, the libraries are worth
taking for the *parts* — a better heap, contraction hierarchies at scale, RAPTOR
for timetables — rather than replacing the pipeline.

## 5f. Pluggable traversal cost

The router's cost model is injectable: `CostFunc func(Traversal) float64` returns
a multiplier on an edge's travel time, and `-weight` compiles a JavaScript
function into one with goja (pure Go). The traversal carries class, name, metres,
seconds, endpoints and the signed turn angle, so the UPS no-left-turns rule is
four lines of script and so is penalising a downtown box. Weights are sanitised
(negatives→1, >1000 clamped) and a script that throws is rejected before the
route starts. Routes report real `seconds` and the `costed_seconds` the search
actually minimised.

State is split two ways, because A* is a search and a route is a journey.
`journey` is one JS object per routing run (totals, caches, seen sets). `t.state`
is per *path*: numbers keyed by name, forked from the predecessor on every
relaxation, committed only if the candidate wins, and the cache is keyed by
(entry node, state version, edge) so a node whose best path changes cannot serve
stale weights. That is what makes "at most two left turns" or "no more than a
kilometre downtown" correct rather than approximate.

## 5g. The three "nots" investigated

- **Geodesic buffer — done for points.** `buffer_geodesic` samples the circle with
  Vincenty's direct formula, so each vertex is an exact ellipsoidal destination
  and the shape is right at any latitude; the area is reported both planar and on
  the sphere. Buffering a *polygon* geodesically needs geodesic offset curves,
  which is a real piece of work and still absent. Note for the record: the planar
  buffer is not as wrong at 65°N as one might expect (78.0 vs 77.5 km²) because it
  already scales longitude by cos(latitude); the geodesic version's win is
  correctness of shape at scale and pole-ward, not a big number.
- **Topology repair — not available.** `simplefeatures` v0.60 has per-type
  `Validate` but no `MakeValid`/`Repair`, and our GeoJSON path rejects a
  self-intersecting ring at parse time ("polygon ring not simple"). Verified by
  feeding it a bowtie: the parse fails before any overlay runs, which is the
  behaviour the README now claims.
- **Isochrones — done as hulls.** Load the area the budget could reach (radius =
  budget × fastest speed), Dijkstra with a cutoff, convex hull of the reachable
  junctions. Correct about reachability, overestimates at concavities; a contoured
  polygon (union of buffers along the frontier, then simplify) is the next step.
  Measured at Redlands, 10 minutes from Taylor's: walk 34 junctions / 0.98 km²,
  bike 646 / 14.0 km², drive 4957 / 198.5 km² — the ratios track the speeds.

## 6. Milestones

0. **Spike: done.** Verified range reads, release layout, row-group spatial
   clustering, footer index, per-file sizes and column sets. Built the coalescing
   `ReaderAt` and measured it on a real Portland query — see "Spike result" below.
1. **Fetcher + store (1 day).** Catalog client, prune, tile cache, `warm`.
2. **whoami — done.** Points pass (pruned parquet row group) plus PMTiles
   containment; label chain. Measured: cold 4.2 s / 6.8 MB (points only),
   5.5 s / 7.9 MB (with polygons), warm 250–320 ms, and the answer is right in
   Portland, Chicago and Berlin.
3. **poi — done.** Radius and polygon (GeoJSON, holes included), category filter
   over `basic_category`/`taxonomy.primary`/`taxonomy.hierarchy`, `operating_status`
   and confidence filters, `-detail` for the expensive contact columns. Measured:
   300 m warm 270 ms / 0 GET, 300 m cold 8.1 MB, 5 km cold 12.6 MB over 7 row
   groups. `places.pmtiles` needs no visit: its tiles exist only at z14 and one
   is 4.97 MB, against 3.15 MB for a pruned parquet row group.
4. **reverse + geocode — done.** Nearest address from pruned address row groups
   plus the admin chain; place names from a built-once division name index
   (3.58 M entries, 378 MB, 70 s, resumable), with exact → prefix → substring →
   small-edit-distance ranking, and street addresses matched against the
   address theme inside a focus radius.
5. **Transports — done.** `whereami serve` (net/http, one route per tool) and
   `whereami mcp` (official Go SDK, stdio), both over the same four operations
   and the same request/response types, so they cannot drift.
6. **Hardening.** Golden tests against a fixed bbox (opt-in `-tags network`),
   cache GC, metrics (GETs, bytes, p95), rate limits.

Total: roughly one focused week to something usable, with the fetch layer as the
only genuinely interesting engineering.

---

### Spike result (measured against release 2026-12-16.0)

One 500 m POI query at 45.5231,-122.6765, over the 887 MB places part:

| | GETs | bytes | time |
|---|---|---|---|
| naive ReaderAt, one row group | 145 | 1.9 MB | 11.6 s |
| footer, cold | 3–5 | 5.0 MB | 0.9–8.8 s |
| one row group (15 798 rows) | 3 | 3.15 MB | 2.2–2.9 s |
| query, cold cache | 6–8 | 8.1 MB | 3.5–10.7 s |
| query, warm block cache | 0 | 0 | 130–300 ms |

Conclusions that change the plan:

- **1 MiB blocks, not 4 MiB.** Bigger blocks were worse (10.2 MB, 6.3 s): they
  pull in bytes nobody reads. `SkipPageIndex` made no difference.
- **The footer, not the data, is the cold cost.** ~5 MB per part means first
  contact with a part costs seconds. Hence: the on-disk block cache is mandatory,
  not an optimisation, and the service should open the parts it expects to serve
  in the background at startup. A parsed-footer cache is the next lever.
- **Pruning is as good as promised**: 1 of 512 row groups, 3.15 MB, for a 500 m
  radius. That is the whole design working.
- Correctness sanity check: 3 750 places within 500 m of downtown Portland,
  nearest 3 m away.

## 7. Risks and limits, stated up front

- **Cold latency.** Measured 3.5–10.7 s cold, 130–300 ms warm. The variance is
  the link, and the bill is the ~5 MB footer per part. Next levers, in order:
  cache parsed footers (skip the parse and the read), prefetch the parts for a
  served region at startup, and only then parallel per-column-chunk GETs.
- **Egress/requests.** Public bucket, no requester-pays, but GET counts matter for
  politeness: tier-1 cache must make repeats zero-GET. Never re-fetch a tile.
- **Schema churn.** Overture renamed places categories in Sep 2026. Pin the release
  in the cache dir and in every response; keep the field mapping in one file.
- **Address quality.** `addresses` has no city (only `postal_city`) and no street
  ranges: reverse geocode is nearest-point only, and geocode needs a spatial scope.
  Say so in the API rather than pretending.
- **Polar/antimeridian.** division/area bboxes cross ±180; clip query rects and
  split polygons at the antimeridian before pruning.
- **RAM.** Global division points (4.7 M) + areas (1.1 M polygons) resident is
  ~1–2 GB if fully loaded. Default: only points resident, polygons on-demand per
  tile; `--resident-areas` opts in.
- **Licensing.** Overture data is CDLA-Permissive-2.0 and sources vary; cache
  egress redistribution is fine, but re-serve must attribute Overture.

## 8. Decisions I'd like from you

1. Binary/route naming: `whereami` + `/v1/...` + tools `geocode`,
   `reverse_geocode`, `where_am_i`, `poi_search` — or something else?
2. Global admin index resident by default (fast whoami everywhere, ~700 MB RSS),
   or strictly lazy per tile (small RSS, slower first answer)?
3. MCP: official Go SDK (my default) versus hand-rolled JSON-RPC with no framework?
4. Cache location/format: `~/.cache/whereami/<release>/` with `jsonl.gz` tiles for
   v0, binary+mmap later — acceptable?
