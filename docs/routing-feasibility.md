# Routing on Overture data: what is there, what is missing

Checked against release 2026-12-16.0 on 2026-12-31 by reading the STAC catalog,
the schema reference, and the schema sources.

## The transportation theme, as it actually is

| type | features | files | bytes/file |
|---|---|---|---|
| `segment` | 355 982 260 | 128 | ~479 MB |
| `connector` | 427 989 573 | 32 | ~? |

`segment` columns (complete list): `id, names, subtype, class, subclass,
subclass_rules, connectors, road_surface, road_flags, rail_flags, width_rules,
level_rules, access_restrictions, speed_limits, prohibited_transitions, routes,
destinations, sources, geometry, version, bbox`.

What that buys:

- **Topology is explicit.** `connectors` names the connector ids at each end, and
  `connector` is its own feature type, so the routable graph is a join, not a
  geometric guess.
- **Mode classes.** `class` ranges over `motorway, trunk, primary, secondary,
  tertiary, residential, living_street, unclassified, service, pedestrian,
  footway, steps, path, cycleway, track, bridleway` — walking and cycling have
  first-class network, not a filter over roads.
- **Access rules with time windows.** `access_restrictions` carries
  `access_type` (allowed/denied/designated) plus temporal, heading, purpose-of-use
  and recognised-status scopes, so "no entry 4–6 pm", "buses only", "residents
  only" are representable. `speed_limits` carry temporal scope too.
- **Turn restrictions.** `prohibited_transitions` points at the connectors and
  segments a transition may not make.
- **Surface and width.** `road_surface`, `width_rules` — relevant for cycling and
  for heavy vehicles.

What is not there:

- **No public transit of any kind.** No stops, no routes, no trips, no
  timetables. The `routes` column is the road's route designation ("US 101"), not
  a bus line. Overture is a base map; schedules live in GTFS.
- **No elevation**, so cycling effort and pedestrian routing cannot account for
  hills without an external DEM.
- **No live or historical traffic.** `speed_limits` are posted limits, not
  observed speeds.
- **No lane-level detail.** Junction geometry and turn lanes are not modelled, so
  turn penalties have to be invented rather than derived.

## Feasibility by mode

| mode | possible from Overture alone | what it needs beyond the data |
|---|---|---|
| **Driving** | yes | a graph over segment/connector, cost = length/limit, honour `prohibited_transitions` and time-windowed access; no traffic means free-flow times only |
| **Walking** | yes | same graph with the foot classes (`footway, pedestrian, path, steps, living_street`), step penalties, crossing penalties inferred |
| **Cycling** | yes, roughly | bike classes plus surface and access (purpose-of-use = bicycle); hills need a DEM |
| **Transit with date/time** | **no** | GTFS: stop_times, trips, calendars — nothing in Overture substitutes |
| **Mixed bike/transit** | **no**, on the transit leg | GTFS plus the walking/cycling graph for access and egress |

Overture is derived from OpenStreetMap for these themes, so anything an OSM
router (OSRM, Valhalla, GraphHopper) can do, an Overture-based router can do —
those engines are the reference implementations to beat, and all three are
C++/Rust/Java, not cgo-free Go.

## What it would take here

1. **Extraction** (reuse `scan`): sweep `transportation/segment` and
   `connector` for a bbox, keeping `id, connectors, class, road_flags,
   access_restrictions, speed_limits, prohibited_transitions, geometry`. Row
   groups are spatially clustered, so a city is a handful of megabytes. The scan
   currently projects a fixed places column list; this needs a per-theme column
   set.
2. **Graph build**: nodes = connectors (dedupe by id), edges = segments with both
   direction costs; drop edges whose access rules deny the mode at the requested
   time.
3. **Router**: A* with per-mode costs, turn restrictions applied on the connector
   transitions. For a city this is enough; for a country it needs contraction
   hierarchies or a partition-based router.
4. **Transit**: ingest GTFS feeds (public; ~2 000 US agencies via the Mobility
   Database), build a time-expanded graph or RAPTOR, and join it to the street
   graph at stop locations. That is the only piece Overture cannot supply.
