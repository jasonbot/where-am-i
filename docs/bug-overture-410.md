# Bug: every release-scoped Overture URL is 410 Gone, and the release-pinning path has no fallback

Status: fixed — filed and diagnosed 2027-01-02 (root cause: host move, see the Update section);
mirror list and tiles base landed, see Fix.
Area: `internal/overture` (`Catalog.Latest`, `Catalog.get`, `Catalog.ThemeArchive`), `internal/overture/fetch.go` (`Fetcher.size`)
Severity: high — on a cache-less machine (fresh clone, another host, CI) every Overture-backed
operation fails; on a warm cache the PMTiles operations (`who_am_i`, containment, tile dump) fail
permanently, because the cached href points at a deleted object.

## What happens

```sh
$ ./whereami whoami -lat 45.5231 -lon -122.6765
whereami: overture: cannot determine size of https://tiles.overturemaps.org/2026-12-16.0/divisions.pmtiles (status 410)
$ echo $?
1
```

A cold cache fails earlier, at the very first catalog document:

```sh
$ WHEREAMI_CACHE=/tmp/wm-cold ./whereami whoami -lat 45.5231 -lon -122.6765
whereami: overture: GET https://stac.overturemaps.org/2026-12-16.0/divisions/catalog.json: status 410
$ WHEREAMI_CACHE=/tmp/wm-cold ./whereami poi -code PDX -radius 2000 -category airport
whereami: overture: GET https://stac.overturemaps.org/2026-12-16.0/places/place/collection.json: status 410
```

`-release` does not help: both releases the root catalog advertises are 410, and so is every
older release probed.

## Probe results (2027-01-02, from this host)

| URL | status |
|---|---|
| `https://stac.overturemaps.org/catalog.json` | 200 — `"latest": "2026-12-16.0"`, children `2026-11-18.0`, `2026-12-16.0` |
| `https://stac.overturemaps.org/2026-12-16.0/catalog.json` | 410 |
| `https://stac.overturemaps.org/2026-11-18.0/catalog.json` | 410 |
| `https://stac.overturemaps.org/2026-12-16.0/divisions/catalog.json` | 410 |
| `https://stac.overturemaps.org/2026-12-16.0/divisions/division_area/collection.json` | 410 |
| `https://stac.overturemaps.org/2026-12-16.0/places/place/collection.json` | 410 |
| `https://tiles.overturemaps.org/2026-12-16.0/divisions.pmtiles` | 410 |
| `https://tiles.overturemaps.org/2026-12-16.0/addresses.pmtiles` | 410 |
| `https://tiles.overturemaps.org/2026-11-18.0/divisions.pmtiles` | 410 |
| `https://tiles.overturemaps.org/2025-10-22.0/divisions.pmtiles` | 410 |
| `https://overturemaps-us-west-2.s3.us-west-2.amazonaws.com/release/2026-12-16.0/theme=addresses/type=address/part-00000-…parquet` | 206 (range) / 200 (HEAD) — **healthy** |
| `https://tiles.overturemaps.org/` | 404 |

The 410 responses come back as `content-length: 0`, `server: cloudflare`, `x-cache: Error from
cloudfront` (and stay 410 with a cache-busting query string): the origin no longer holds the
release-scoped objects. The GeoParquet objects those
same documents point at are still served, so the data is there — only the catalog documents and
the PMTiles archives are gone. The root `catalog.json` still advertises `2026-12-16.0` as
`latest`, and a search-engine copy of the same document still says `2026-11-18.0`, so upstream is
mid-migration. Our side of the contract (an advertised `latest` whose children resolve) is broken
either way, and we have no answer for it.

## Update: it is a host move, not a stale pin (2027-01-02, later)

The `latest` release we read is the newest one that exists, so this is not a "we are pinning an old
dump" bug. The catalog documents and the PMTiles archives have **moved hosts**, and every href the
documents carry still names the old ones.

Evidence that nothing newer exists:

- Root catalog: `latest: 2026-12-16.0`, children `2026-11-18.0` and `2026-12-16.0`.
- `overturemaps-us-west-2`: `release/` holds exactly those two prefixes; `bridgefiles/`,
  `changelog/`, `registry/` likewise.
- The GERS registry (50 parts, ~140 GB) read through footer column statistics only: max
  `first_seen` = `2026-12-16.0`, max `last_seen` = `2026-12-16.0`. No object in the catalog is
  newer than the release we read.
- `docs.overturemaps.org/release-calendar.json`: 2026-12-16 is the last shipped release; the next
  is `2027-01-20`, still in the future on 2027-01-02.

Where the assets live now:

| what | old (410) | new (200) |
|---|---|---|
| STAC documents | `https://stac.overturemaps.org/<release>/…` | `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/stac/<release>/…` |
| root catalog | `https://stac.overturemaps.org/catalog.json` (200, still alive) | same mirror, byte-identical (10979 B) |
| PMTiles | `https://tiles.overturemaps.org/<release>/<theme>.pmtiles` | `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/tiles/<release>/<theme>.pmtiles` |

The extras bucket serves `stac/catalog.json`, `stac/latest.ddb`, `stac/2026-11-18.0/`,
`stac/2026-12-16.0/`; theme catalogs (1128 B) and collections (5240 B) come back 200. The PMTiles
are there too: `tiles/2026-12-16.0/divisions.pmtiles` is 20296367785 B and `…/places.pmtiles`
21670102807 B.

**The catch:** the mirrored documents still carry absolute hrefs to the dead hosts —
`stac/2026-12-16.0/divisions/catalog.json` links `https://tiles.overturemaps.org/2026-12-16.0/divisions.pmtiles`
and `https://stac.overturemaps.org/2026-12-16.0/divisions/division/collection.json`. So pointing
`-catalog` at the mirror fixes document fetches but not the archive:

```sh
$ WHEREAMI_CACHE=/tmp/wm2 /tmp/whereami whoami -catalog https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/stac -lat 45.5231 -lon -122.6765
whereami: overture: divisions archive of release 2026-12-16.0: overture: cannot determine the size of https://tiles.overturemaps.org/2026-12-16.0/divisions.pmtiles (status 410)
```

Hand the same cached document the extras-bucket href and it answers, which is the proof the
pipeline is sound and only the href resolution is wrong:

```sh
# write ~/.cache/whereami/catalog/https___<mirror>_2026-12-16.0_divisions_catalog.json with
#   {"links":[{"rel":"pmtiles","href":"https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/tiles/2026-12-16.0/divisions.pmtiles"}]}
$ WHEREAMI_CACHE=/tmp/wm2 /tmp/whereami whoami -catalog <mirror> -lat 45.5231 -lon -122.6765
Old Town, Portland, Multnomah County, Oregon, United States
  fix 45.52310,-122.67650  release 2026-12-16.0
  in   country       United States                              0.0 m
```

## Blast radius, measured

- Cold cache: every Overture operation dies at its first document fetch (see above).
- Warm cache, GeoParquet path (`poi`, `categories`, `reverse`): still works, because catalog
  documents are cached with `ttl = 0` (kept forever) and the parquet objects are alive.
  `poi -code PDX` and `categories -q dive` answer normally; `reverse -lat … -lon …` still returns
  "601 West Burnside Street".
- Warm cache, PMTiles path (`who_am_i`/containment, tile dump): fails every time. The cached
  `~/.cache/whereami/catalog/https___stac.overturemaps.org_2026-12-16.0_divisions_catalog.json`
  still holds `https://tiles.overturemaps.org/2026-12-16.0/divisions.pmtiles`, we hand that href
  straight to the fetcher, and the object is gone. Nothing ever re-validates it.

## Root causes, in the code

1. **`Latest()` trusts the root catalog's `latest` blindly** (`internal/overture/catalog.go:77`).
   The root document is 200 and names a release whose children are all 410. It already parses the
   child links; it just never considers a second one.
2. **`get()` has no stale fallback for a definitive "gone"** (`internal/overture/catalog.go:174`).
   On a transport error it falls back to the on-disk copy (`catalog.go:188`, "stale beats
   broken"); on a non-200 it returns immediately (`catalog.go:194`). A 410 for a document we
   already have cached is precisely the case where the stale copy is still the correct answer —
   and it is the only reason the warm cache works at all today.
3. **`ThemeArchive()` returns an href from an immutable-cached document and never re-resolves it**
   (`internal/overture/catalog.go:151`, href taken at `:165`; consumer
   `internal/where/containment.go:214`, opened via `Fetcher.Reader`). A release can retract an
   archive under a fixed release id; we cache the pointer forever.
4. **The failure surfaces as an anonymous transport detail.** `Fetcher.size`
   (`internal/overture/fetch.go:181`) prints `cannot determine size of <url> (status 410)` with no
   release, theme or remedy, and `rangeGet` (`fetch.go:405`) treats 410 as a plain permanent
   error too.
5. **No escape hatch on the command line.** `Catalog.Base` is overridable in Go
   (`internal/overture/catalog.go:63`), but `cmd/whereami/main.go:136` (`newCatalog`) never sets
   it and no CLI/MCP/REST flag exposes it, so a dead or moved host cannot be worked around without
   a rebuild.

## Fix

Two knobs, both defaulted to the moving host's new home, so an ordinary run needs
neither of them:

- `-catalog` / `$WHEREAMI_CATALOG` takes a comma-separated list of catalog bases,
  tried in order. The default is `https://stac.overturemaps.org` and then
  `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/stac`. Every
  catalog document (`root`, release, collection, theme) is fetched through that
  list, so a base that answers 410 is stepped over instead of ending the query.
  Hrefs inside the document that did answer are rewritten onto it
  (`Catalog.resolve`), because the mirrored copy keeps the dead host's absolute
  hrefs; without that the walk would die one document later.
- `-tiles` / `$WHEREAMI_TILES` is the PMTiles base, default
  `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com`. A theme
  document's `pmtiles` href is read from `<base>/tiles/<release>/<theme>.pmtiles`,
  and that derived path is carried on the `Archive` as `Fallback`: when the href
  a document names is gone, `OpenArchive` tries the document again (refresh),
  then the derived path, and only then reports the archive missing. Nothing is
  derived for a host that is not one of Overture's own, unless `-tiles` was set
  explicitly.

Each substitution is one line on stderr, once per run; stdout stays JSON-RPC for
`mcp`. Tests cover the failover, the href rewrite and the derived archive
(`internal/overture/catalog_test.go`: `TestMirrorAnswersWhenTheBaseIsGone`,
`TestThemeArchiveResolvesTheDeadTilesHost`, `TestUnknownArchiveHostGetsNoFallback`;
`internal/where/archive_test.go`: `TestOpenArchiveFallsBackToTheTilesBase`).

## Suggested fix

Ordered by how much of the outage each piece covers; the first two are enough to make the tool
work today, and they are small.

1. **Resolve hrefs against a mirror instead of trusting them.** The documents on the mirror are
   correct except that every `href` is absolute and names a dead host. Add a base-rewriting step:
   given the catalog base actually in use, rewrite any `https://stac.overturemaps.org/…` href to
   `<base>/…` and any `https://tiles.overturemaps.org/<release>/<theme>.pmtiles` href to
   `<tilesBase>/tiles/<release>/<theme>.pmtiles`. Default `tilesBase` to
   `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com`; expose `-tiles` /
   `WHEREAMI_TILES`. If an href cannot be rewritten (a host we do not know), try it as-is.
2. **Make the base a mirror list.** `-catalog` / `WHEREAMI_CATALOG` accepts a comma-separated
   list; try `https://stac.overturemaps.org` then
   `https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/stac`, and use the first that
   answers. Cache keyed by (base, path) as today, so a mirror switch does not burn the cache.
3. **Classify 410/404 on a release-scoped document as *release unavailable*, not fatal**: walk the
   root catalog's `child` releases newest-first and use the first that answers, recording the
   choice and saying so in `-debug`. Keep `-release` a hard pin that fails loudly.
4. **In `get()`, treat 410/404 like a transport error for a document already on disk**: serve the
   cached body and mark it for refresh rather than refusing.
5. **Give `ThemeArchive` a TTL (say 24 h) instead of `0`**, and on a 410 from the PMTiles object
   re-resolve the href (step 1) and retry; if the archive is gone for good, containment can fall
   back to the `divisions` GeoParquet items, which have been healthy throughout.
6. **Put the release and theme in the error text**, so `cannot determine size … (status 410)` reads
   as "release 2026-12-16.0 has no divisions.pmtiles at that host" rather than a network hiccup.

A regression test needs no network: a fake catalog base plus documents whose hrefs name the dead
hosts, and an assertion that the resolved PMTiles URL is the extras-bucket path. The `Fetcher` is
already injectable in tests.

## Adjacent observation (not root-caused here)

`geocode -q "Powell's City of Books, Portland"` returns **0 hits with exit status 0** and
`0 GET` — it answers from something local and reports "no such place" for a place that exists. A
data path that is broken should never be indistinguishable from an empty result; worth a separate
look at `internal/where/geocode.go:17`.

## Repro

```sh
go build -o /tmp/whereami ./cmd/whereami
/tmp/whereami whoami -lat 45.5231 -lon -122.6765                                   # 410 on cached href
rm -rf /tmp/wm-cold && WHEREAMI_CACHE=/tmp/wm-cold /tmp/whereami whoami -lat 45.5231 -lon -122.6765
rm -rf /tmp/wm-cold && WHEREAMI_CACHE=/tmp/wm-cold /tmp/whereami poi -code PDX -radius 2000 -category airport
curl -s -o /dev/null -w '%{http_code}\n' -I https://stac.overturemaps.org/2026-11-18.0/catalog.json
# the live mirror and the moved archives
curl -s -o /dev/null -w '%{http_code} %{size_download}\n' https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/stac/2026-12-16.0/divisions/catalog.json
curl -s -o /dev/null -w '%{http_code}\n' -I https://overturemaps-extras-us-west-2.s3.us-west-2.amazonaws.com/tiles/2026-12-16.0/divisions.pmtiles
```
