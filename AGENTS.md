# AGENTS.md

How to build and run the `whereami` MCP server. Short version: build one binary,
point your MCP client at `whereami mcp`, done.

## Build

```sh
go build -o whereami ./cmd/whereami
```

Go 1.27. No cgo. No dependencies to install. It reads Overture data over HTTPS,
so it needs the network the first time it touches an area.

## Run the MCP server

The MCP server is a child process. Your client starts it and talks to it over
stdin/stdout. It does not listen on a port.

```sh
./whereami mcp
```

Flags:

| flag | default | what it does |
|---|---|---|
| `-release` | latest | pin an Overture release, e.g. `2026-12-16.0` |
| `-disk` | cache dir + `/blocks` | where the disk cache goes |
| `-budget` | 32 | megabytes one query may download |
| `-block` | 1048576 | fetch block size in bytes; leave it alone |
| `-debug` | off | one log line per phase, on stderr |

stdout carries JSON-RPC only. Logs go to stderr, so `-debug` is safe.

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

Use the full path. The client does not run your shell, so `./whereami` will not
resolve.

Tools it exposes:

- `where_am_i` — what a point is inside: city, county, state, country
- `reverse_geocode` — nearest addresses plus that admin chain
- `geocode` — place name or street address to coordinates
- `poi_search` — places by radius or polygon, filtered by category
- `category_search` — which categories exist, e.g. `dive`
- `poi_stats` — count places in an area, histogram by category
- `geometry_op` — buffer, intersect, union, difference, simplify, measure

## Run the REST server instead

Same operations over HTTP. Handy for curling and for checking a fix.

```sh
./whereami serve -addr :8787
curl 'localhost:8787/v1/whoami?lat=45.5231&lon=-122.6765'
curl 'localhost:8787/v1/categories?q=dive'
```

## Check it works

```sh
./whereami whoami  -lat 45.5231 -lon -122.6765
./whereami poi     -near Portland -radius 3000 -category restaurant
./whereami poi     -code PDX -category airport   # airport codes work with no bbox
./whereami categories -q dive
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

The category taxonomy is one small file fetched on first category use. `prune`
can evict it like anything else, and the next run fetches it again. Force it:

```sh
./whereami categories -refresh -q cafe
```

## Test

```sh
go build ./... && go vet ./... && go test ./...
```

Most tests run offline. A few hit the public data bucket and are slow; give them
a few minutes.

## Where things are

| path | what |
|---|---|
| `cmd/whereami/` | one file per command: `mcp`, `serve`, `poi`, `categories`, … |
| `internal/api/` | request and response types, REST handlers, MCP tools |
| `internal/where/` | the operations themselves |
| `internal/overture/` | parquet over HTTP ranges, block cache, catalog |
| `internal/taxonomy/` | the category tree and its cache |
| `internal/codes/` | airport IATA/ICAO codes to points, and its cache |
| `README.md` | what each operation does, with example output |

Add a REST endpoint and an MCP tool together. Both go through
`internal/api/types.go`, so the shapes cannot drift apart.
