// A time-aware rule: the evening peak on the arterials. Pair it with
// -start "2026-07-04T17:30:00-07:00" so weight() sees t.at. Both numbers can be
// returned: `weight` multiplies the cost the search minimises, `seconds` is how
// long the segment actually takes, which is what moves the journey's clock.
function weight(t) {
  var hour = t.at ? t.at.getHours() : 12;
  var peak = hour >= 16 && hour < 19;
  if (peak && (t.class === "primary" || t.class === "secondary")) {
    return {weight: 3, seconds: t.seconds * 2.5};
  }
  return 1;
}
