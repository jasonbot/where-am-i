# Every Denny's within two blocks of a La Quinta Inn (United States)

Produced with `whereami scan` over Overture release 2026-12-16.0, sweeping
CONUS, Alaska and Hawaii. Two blocks taken as **250 m** (US city blocks run
80–200 m, so two blocks is anywhere from 160 to 400 m; the run also records
pairs out to 400 m).

## Method

```sh
# one sweep for both chains, ~6 minutes and 2.7 GB of place row groups
whereami scan -bbox -125,24,-66,50  -name "denny's,dennys,la quinta" \
    -parts ~/.cache/whereami/scan/places -workers 8 -out us.json
whereami scan -bbox -170,51,-130,72 -name "denny's,dennys,la quinta" -parts ... -out ak.json
whereami scan -bbox -161,18,-155,23 -name "denny's,dennys,la quinta" -parts ... -out hi.json
```

Then filter and pair by haversine:

- Denny's: name contains `denny's`/`dennys` and the category is a restaurant one
  (`restaurant`, `casual_eatery`, `american_restaurant`, `diner`,
  `family_restaurant`, `burger_restaurant`).
- La Quinta: name contains `la quinta` and the category is `hotel` or `resort`.

## Numbers

| | |
|---|---|
| row groups swept | 1 974 (CONUS 1 952, AK 6, HI 16) |
| bytes read | 2.7 GB (id, name, category, point only) |
| name matches | 4 607 |
| Denny's restaurants | 2 322 |
| La Quinta hotels/resorts | 1 327 |
| **pairs ≤ 250 m** | **101** (101 distinct hotels, 96 distinct restaurants) |
| pairs 250–400 m | 41 more |
| distance | min 0 m, median 94 m, max 249 m |

## What it looks like

Every pair is the same phenomenon: a Denny's and a La Quinta sharing a lot at a
highway exit.

| distance | Denny's | La Quinta |
|---|---|---|
| 26 m | Denny's Restaurant (27.8029,-97.4523) | La Quinta Inn |
| 33 m | Denny's (33.5901,-101.8552) | La Quinta Inn Lubbock Downtown Civic Center |
| 39 m | Denny's Restaurant (31.7458,-106.3329) | La Quinta Inn El Paso East Lomaland |
| 51 m | Denny's Restaurant (32.8193,-96.7867) | La Quinta Inn Dallas Uptown |
| 59 m | Denny's (32.7947,-96.6989) | La Quinta Inn Dallas East |
| 139 m | Denny's (33.4215,-111.9763) | La Quinta Inn Phoenix Sky Harbor Airport |

## Caveats worth stating

- **Chain sizes are inflated.** 2 322 Denny's and 1 327 La Quintas against
  roughly 1 500 and 900 real US locations: Overture carries duplicate records per
  site, and some unrelated businesses whose name happens to match ("Big Denny's
  Tiki Bar" is filtered out by category, "Velocity La Quinta" is not). The pair
  list is robust to this — the 101 hotels are distinct — but the base counts are
  not real-world counts.
- **Name matching, not brand matching.** Overture carries
  `brand.names.primary`, which would be exact; the scan does not project it yet.
- **Country is implied by the box**, not checked per row, so a Denny's just over
  the Canadian or Mexican border inside the CONUS rectangle would be included.
