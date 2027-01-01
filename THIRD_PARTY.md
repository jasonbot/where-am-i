# Third-party dependencies

This repository is licensed under the MIT License (see LICENSE). The Go modules
it builds on keep their own licenses; this file lists the direct ones, then the
data sources it reads.

| module | license | used for |
|---|---|---|
| `github.com/parquet-go/parquet-go` | Apache-2.0 | reading Overture GeoParquet over HTTP ranges |
| `github.com/peterstace/simplefeatures` | MIT | geometry engine: buffer, overlay, predicates |
| `github.com/dop251/goja` | MIT | JavaScript weight functions for routing |
| `github.com/modelcontextprotocol/go-sdk` | Apache-2.0 | MCP stdio server |
| `github.com/tidwall/gjson` | MIT | JSON field extraction |

Transitive dependencies are listed in `go.sum`; run `go mod licenses` or
`go-licenses csv ./...` to enumerate them.

## Data

The airport code table (`internal/codes`) is **OurAirports**
(`ourairports-data/airports.csv`), released into the public domain: no
restrictions, no attribution required, credited here anyway. The repository
downloads it into its cache on first code lookup; it is not vendored.

Overture Maps data is published by the Overture Maps Foundation under
**CDLA-Permissive-2.0**, with per-source attribution terms that travel with the
data. This repository reads and caches it but does not relicense it: anything you
serve from a cache of Overture data is subject to those terms, not to LICENSE.

The Overture **place taxonomy** (`internal/taxonomy`) is a separate artefact
with a separate licence: CC BY 4.0, © Overture Maps Foundation, from
`OvertureMaps/web-tools`
(`tools/taxonomy-explorer/public/taxonomy/<version>/taxonomy.json`). This
repository downloads it into its cache rather than vendoring it, and must be
attributed wherever the categories are served. It is not covered by
CDLA-Permissive-2.0, which applies to the place data, not to the category list.
