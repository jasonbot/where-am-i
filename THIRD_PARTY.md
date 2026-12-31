# Third-party dependencies

This repository is licensed under the PolyForm Noncommercial License 1.0.0 (see
LICENSE). The Go modules it builds on keep their own licenses; this file lists
the direct ones.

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

Overture Maps data is published by the Overture Maps Foundation under
**CDLA-Permissive-2.0**, with per-source attribution terms that travel with the
data. This repository reads and caches it but does not relicense it: anything you
serve from a cache of Overture data is subject to those terms, not to LICENSE.
