# Routing on Overture data: what the data has

Checked against release 2026-12-16.0 on 2026-12-31 by reading the release
catalog, the schema reference and the schema sources.

## The transportation theme

| type | features | files | bytes/file |
|---|---|---|---|
| `segment` | 355 982 260 | 128 | ~479 MB |
| `connector` | 427 989 573 | 32 | not recorded |

`segment` columns: `id, names, subtype, class, subclass, subclass_rules,
connectors, road_surface, road_flags, rail_flags, width_rules, level_rules,
access_restrictions, speed_limits, prohibited_transitions, routes, destinations,
sources, geometry, version, bbox`.

What the theme provides:

- **Explicit topology.** `connectors` holds the connector ids at each end, and
  `connector` is its own feature type. The graph is a join, not a guess from
  geometry.
- **Mode classes.** `class` ranges over `motorway, trunk, primary, secondary,
  tertiary, residential, living_street, unclassified, service, pedestrian,
  footway, steps, path, cycleway, track, bridleway`. Walking and cycling have
  their own network, not a filter applied to roads.
- **Access rules, with time windows.** `access_restrictions` carries
  `access_type` (allowed, denied, designated) plus temporal, heading,
  purpose-of-use and status scopes, so "no entry 4–6 pm", "buses only" and
  "residents only" can be written down. `speed_limits` also carry time scopes.
- **Turn restrictions.** `prohibited_transitions` names the turns that are not
  allowed.
- **Surface and width.** `road_surface` and `width_rules`, which matter for
  cycling and for large vehicles.

What the theme does not provide:

- **No public transit.** No stops, routes, trips or timetables. The `routes`
  column is the road designation ("US 101"), not a bus line. Schedules live in
  GTFS.
- **No elevation**, so hills cannot be scored without an outside elevation
  model.
- **No traffic.** `speed_limits` are posted limits, not observed speeds.
- **No lanes.** Junction layout and turn lanes are not modelled, so turn costs
  have to be chosen by hand.

## Feasibility by mode

| mode | possible from Overture alone | what it needs beyond the data |
|---|---|---|
| **Driving** | yes | graph over segments and connectors, cost = length over limit, with turn restrictions. No traffic data, so times are free flow |
| **Walking** | yes | the same graph over foot classes (`footway, pedestrian, path, steps, living_street`), with step and crossing costs |
| **Cycling** | yes, roughly | bike classes plus surface and access rules. Hills need elevation data |
| **Transit with times** | **no** | GTFS: stops, trips and calendars. Nothing in Overture replaces it |
| **Bike plus transit** | **no**, for the transit part | GTFS, joined to the street graph at stops |

Overture comes from OpenStreetMap for these themes, so an Overture router can
reach the same result as an OSM router (OSRM, Valhalla, GraphHopper). Those
engines are written in C++, Rust and Java, and are the ones to compare against.

## What this repository does with it

`internal/where` builds a graph from `segment` and `connector` and routes with
A*, loading only the row groups near the route. Modes are walk, bike and drive.
Cost is distance over speed, with per-mode class rules, one-ways and access
restrictions. Times are free flow.

Not implemented: turn restrictions (they are in the data, not in the router),
elevation, transit, and time-windowed access. A country-wide route needs
contraction hierarchies.
