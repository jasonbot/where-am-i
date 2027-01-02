# AGENTS.md

How to build, run and test this repository, and how to connect an MCP client.

## Build

```sh
go build -o whereami ./cmd/whereami
```

Go 1.27. No cgo. No dependencies to install. It reads Overture data over HTTPS,
so it needs the network the first time it touches an area.

## Run the MCP server

The MCP server is a child process. Your client starts it and talks over
stdin/stdout. There is no port.

```sh
./whereami mcp
```

Flags:

| flag | default | what it does |
|---|---|---|
| `-release` | latest | pin an Overture release, e.g. `2026-12-16.0` |
| `-catalog` | `$WHEREAMI_CATALOG`, else `https://stac.overturemaps.org`, then `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/stac` | STAC catalog base URL, or a comma-separated list of them tried in order |
| `-tiles` | `$WHEREAMI_TILES`, else `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com` | PMTiles archive base; archives are at `<base>/tiles/<release>/<theme>.pmtiles` |
| `-disk` | cache dir + `/blocks` | where the disk cache goes |
| `-budget` | 32 | megabytes one query may download |
| `-block` | 1048576 | fetch block size in bytes; leave it alone |
| `-debug` | off | one log line per phase, on stderr |

stdout carries JSON-RPC only. Logs go to stderr, so `-debug` is safe to leave on.

Every Overture-reading command takes `-catalog`, `-tiles` and `-release`, so a
mirror or a pin works the same from the CLI, the REST server and MCP. Unpinned, the newest
release is used; if its release document is gone (410) the catalog's older
releases are tried newest first.

## Hook it to a client

Claude Desktop or any client that takes a command and args:

```json
{
  "mcpServers": {
    "whereami": {
      "command": "/full/path/to/whereami",
      "args": ["mcp", "-disk", "/full/path/to/cache"]
    }
  }
}
```

Use the full path. The client does not run a shell, so `./whereami` will not
work.

Tools it exposes:

- `where_am_i` — what a point is inside: city, county, state, country
- `reverse_geocode` — nearest addresses plus that admin chain
- `geocode` — place name or street address to coordinates
- `poi_search` — places by radius or polygon, filtered by category
- `category_search` — which categories exist, e.g. `dive`
- `poi_stats` — count places in an area, histogram by category
- `geometry_op` — buffer, intersect, union, difference, simplify, measure
- `transit_agencies` — transit authorities covering a point, box or name
- `transit_feed` — download one authority's GTFS feed and index its stops
- `transit_stops` — one authority's stops, by name, radius or box
- `transit_departures` — scheduled calls at a stop from a moment on
- `transit_route` — a transit itinerary from one point to another, walks included

## Run the REST server instead

The same operations over HTTP, for curl and for checking a fix.

```sh
./whereami serve -addr :8787
curl 'localhost:8787/v1/whoami?lat=45.5231&lon=-122.6765'
curl 'localhost:8787/v1/categories?q=dive'
curl 'localhost:8787/v1/transit/agencies?lat=34.05&lon=-118.25'
curl 'localhost:8787/v1/transit/departures?agency=mdb-29&stop_id=3300&minutes=60'
curl 'localhost:8787/v1/transit/route?from=34.0522,-118.2437&to=34.0195,-118.4912&start=2027-01-05T08:00:00-08:00'
```

## Check it works

```sh
./whereami whoami  -lat 45.5231 -lon -122.6765
./whereami poi     -near Portland -radius 3000 -category restaurant
./whereami poi     -code PDX -category airport   # airport codes work with no bbox
./whereami categories -q dive
./whereami transit agencies -q 'LA Metro'          # fetches the feed catalog once
./whereami transit stops -agency mdb-29 -q 'Union Station'
./whereami transit departures -agency mdb-29 -stop 3300
./whereami transit route -from 34.0522,-118.2437 -to 34.0195,-118.4912 \
    -start 2027-01-05T08:00:00-08:00
```

Each command prints a few lines. A point query on a cold cache takes under a
second; a cold POI search over a big area can take 10 s or more. After that it
reads the cache and answers in milliseconds.

## Cache

Default cache: `$WHEREAMI_CACHE`, else the OS cache dir (Linux `~/.cache/whereami`,
macOS `~/Library/Caches/whereami`). Everything it downloads lands there:
parquet blocks, PMTiles, the name index, and the category taxonomy JSON.

```sh
./whereami prune -max 2048      # keep it under 2 GB, drop other releases
./whereami warm  -lat 45.5 -lon -122.6 -radius 5000   # pull an area before you need it
```

`poi -near <name>` needs the division name index; build it once with
`./whereami index` (~16 s, 490 MB).

Transit is not in Overture: schedules are published by each authority as GTFS,
so transit reads them from a second catalog. That cache lives under
`$WHEREAMI_CACHE/transit`: the MobilityData/mobility-database-catalogs manifests,
unpacked from the repository's source archive on first agency search (no git
binary needed; `WHEREAMI_CATALOG_TARBALL` points it at a mirror), and one
downloaded, indexed GTFS feed per authority under `feeds/mdb-<id>/`. It is not
touched by `prune`. A feed re-downloads when its zip is a month old; if its
calendar has run out, `transit_feed -refresh` gets a current one.

A publisher whose feed is only on its own portal is handled in
`internal/transit/portal.go`, as a synthetic entry keyed by catalog id — the
table names, the portal's CKAN API, and the feed's bounding box, read off its
own stops. AC Transit (`mdb-2455`) is the one so far: its tables are zipped
locally and tried before the catalog's URLs, and the box lets a search place the
agency with no download. No API key is involved, and the entry is never written
into the catalog. A new one takes the portal's CKAN root, its dataset name, the
tables a feed cannot be built without, and the box.

The category taxonomy is one small file fetched on first category use. `prune`
can evict it like anything else, and the next run fetches it again. Force it:

```sh
./whereami categories -refresh -q cafe
```

## Test

```sh
go build ./... && go vet ./... && go test ./...
```

Most tests run offline. A few read the public bucket and are slow. The transit
index is tested against a fixture feed; the real feeds are opt-in:

```sh
WHEREAMI_LIVE=1 go test ./internal/transit -run TestLiveFeeds
```


## Where things are

| path | what |
|---|---|
| `cmd/whereami/` | one file per command: `mcp`, `serve`, `poi`, `categories`, … |
| `internal/api/` | request and response types, REST handlers, MCP tools |
| `internal/where/` | the operations themselves |
| `internal/overture/` | parquet over HTTP ranges, block cache, catalog |
| `internal/transit/` | the GTFS feed catalog, feed parsing, the stop_times index |
| `internal/taxonomy/` | the category tree and its cache |
| `internal/codes/` | airport IATA/ICAO codes to points, and its cache |
| `README.md` | what each operation does, with example output |

Add a REST endpoint and an MCP tool together. Both go through
`internal/api/types.go`, so the shapes cannot drift apart.
