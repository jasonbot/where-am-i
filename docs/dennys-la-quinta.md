# Denny's within two blocks of a La Quinta Inn

Example output of `whereami scan`, over Overture release 2026-12-16.0. Covers
the lower 48, Alaska and Hawaii. One block is taken as 125 m, so two blocks is
250 m. Pairs out to 400 m are also recorded.

## How the list was made

```sh
whereami scan -bbox -125,24,-66,50  -name "denny's,dennys,la quinta" \
    -parts ~/.cache/whereami/scan/places -workers 8 -out us.json
whereami scan -bbox -170,51,-130,72 -name "denny's,dennys,la quinta" -parts ... -out ak.json
whereami scan -bbox -161,18,-155,23 -name "denny's,dennys,la quinta" -parts ... -out hi.json
```

Then pair by distance:

- Denny's: the name contains `denny's` or `dennys`, and the category is a
  restaurant: `restaurant`, `casual_eatery`, `american_restaurant`, `diner`,
  `family_restaurant` or `burger_restaurant`.
- La Quinta: the name contains `la quinta`, and the category is `hotel` or
  `resort`.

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

## The closest pairs

All of them are a Denny's and a La Quinta on the same lot, at a highway exit.

| distance | Denny's | La Quinta |
|---|---|---|
| 26 m | Denny's Restaurant (27.8029,-97.4523) | La Quinta Inn |
| 33 m | Denny's (33.5901,-101.8552) | La Quinta Inn Lubbock Downtown Civic Center |
| 39 m | Denny's Restaurant (31.7458,-106.3329) | La Quinta Inn El Paso East Lomaland |
| 51 m | Denny's Restaurant (32.8193,-96.7867) | La Quinta Inn Dallas Uptown |
| 59 m | Denny's (32.7947,-96.6989) | La Quinta Inn Dallas East |
| 139 m | Denny's (33.4215,-111.9763) | La Quinta Inn Phoenix Sky Harbor Airport |

## Limits of these numbers

- **The counts are high.** 2 322 Denny's and 1 327 La Quintas, against about
  1 500 and 900 real US sites. Overture holds more than one record per site, and
  a few unrelated businesses match on name: "Velocity La Quinta" is counted,
  while "Big Denny's Tiki Bar" is dropped by the category filter. The pair list
  survives this because the 101 hotels are distinct. The totals are not
  real-world totals.
- **Matching is by name, not by brand.** Overture has `brand.names.primary`,
  which would match exactly. `scan` does not read that column yet.
- **Country comes from the box**, not from each row, so a site just across the
  Canadian or Mexican border inside the rectangle would be counted.
