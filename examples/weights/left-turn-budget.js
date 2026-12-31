// A journey budget: at most two left turns, then each further left is penalised
// hard. This is what needs per-path state rather than a global counter — A*
// explores many partial routes at once, and one branch's left turns must not
// count against another's.
function weight(t) {
  journey.calls = (journey.calls || 0) + 1;   // persists for the whole run
  var lefts = t.state.lefts || 0;             // this path's left turns so far
  if (t.turn_deg < -45) lefts += 1;
  t.state.lefts = lefts;                      // committed only if this path wins
  if (t.turn_deg < -45 && lefts > 2) return 40;
  return 1;
}
