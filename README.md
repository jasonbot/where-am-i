# where-am-i

Answer "where am I?" from [Overture Maps](https://overturemaps.org) data, exposed
as a REST service and as a stdio MCP server. Plan: [PLAN.md](PLAN.md).

Status: the data path works and is measured. The coalescing HTTP-range parquet
reader, the catalog client, row-group pruning and the CLI exist; the four
operations (geocode, reverse, whoami, poi) come next.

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

## Try it

```sh
go build -o whereami ./cmd/whereami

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
cmd/whereami          bench / info / version
internal/overture     catalog.go  STAC: release, items, parquet URLs
                      fetch.go    ranged ReaderAt: blocks, coalescing, caches
                      parquet.go  footer, row-group bbox stats, pruning
                      rows.go     column projection, WKB point, bbox decode
internal/geo          Rect, point-in-box, haversine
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
GET, and a fresh process over a warm disk cache makes no requests at all.
