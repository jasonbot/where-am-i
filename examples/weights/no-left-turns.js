// The UPS rule: a left turn across traffic is expensive, so the router will go
// out of its way to make three rights instead.
//
// The router calls this once per candidate edge traversal and multiplies that
// edge's travel time by the return value. Everything below is the whole API:
//
//   t.turn_deg    signed angle onto this edge in degrees, positive = right,
//                 0 when there is no previous edge (the first edge of a route)
//   t.class       road class, e.g. "residential", "tertiary", "footway"
//   t.name        street name, often empty
//   t.metres      length of this edge
//   t.seconds     free-flow time for this edge
//   t.from/t.to   [lon, lat] of the edge's ends
//   t.prev_class  class of the edge we are turning off
//   t.prev_name   name of the edge we are turning off
//   t.at          Date the journey reaches this edge, null without -start
//   t.at_unix     the same instant in epoch seconds, for arithmetic
//   t.elapsed     seconds since the journey started
//   t.state       per-path numbers, forked from the previous edge
//   journey       one object per routing run, shared by every call
//
// The return value is usually a number: a multiplier on the edge's travel time.
// Returning {weight, seconds} instead also replaces that edge's travel time, and
// so moves the journey clock — see rush-hour.js.
//
// A left turn costs fifteen times its own travel time. A u-turn (-180) and a
// oblique left (-46) count; a bear left (-20) does not, because -45 is the line.
function weight(t) {
  if (t.turn_deg < -45) return 15;
  return 1;
}
