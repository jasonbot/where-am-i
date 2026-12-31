// A journey budget in metres: no more than 1 km of driving inside a box, then
// the rest of downtown becomes expensive. Swap the box for a polygon test, a
// name match, or a class check to express "avoid the school run", "stay off
// arterials", "prefer protected lanes".
function weight(t) {
  var used = t.state.downtown_m || 0;
  var inDowntown = t.from[0] > -117.205 && t.from[0] < -117.165 &&
                   t.from[1] > 34.040 && t.from[1] < 34.070;
  if (inDowntown) used += t.metres;
  t.state.downtown_m = used;
  return used > 1000 ? 25 : 1;
}
