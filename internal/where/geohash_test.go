package where

import (
	"math"
	"testing"
)

func TestGeohashRoundTrip(t *testing.T) {
	cases := []struct{ lon, lat float64 }{
		{-122.144079, 37.738478}, // San Leandro
		{75.56531, 11.82979},     // Kuthuparamba
		{-117.2038, 34.0366},     // Redlands
		{0, 0},
		{-179.9, -85},
	}
	for _, c := range cases {
		h := encodeGeohash(c.lon, c.lat, 7)
		if len(h) != 7 {
			t.Fatalf("geohash %q length %d", h, len(h))
		}
		lon, lat, ok := decodeGeohash(h)
		if !ok {
			t.Fatalf("%q did not decode", h)
		}
		// A 7 character cell is about 153 m; the centre is within ~80 m.
		if d := distanceMeters(lon, lat, c.lon, c.lat); d > 120 {
			t.Errorf("%q centre is %.0f m from the original point", h, d)
		}
	}
	if _, _, ok := decodeGeohash("not-a-geohash!"); ok {
		t.Fatal("junk decoded")
	}
}

func TestHandleFormat(t *testing.T) {
	h := Handle("place", "9fe29ef4-d2ab-4fc8", -122.144079, 37.738478)
	want := "ove:place:9fe29ef4-d2ab-4fc8;"
	if len(h) <= len(want) || h[:len(want)] != want {
		t.Fatalf("handle = %q", h)
	}
	ph, err := ParseHandle(h)
	if err != nil {
		t.Fatal(err)
	}
	if ph.Kind != "place" || ph.ID != "9fe29ef4-d2ab-4fc8" || !ph.HasHint {
		t.Fatalf("parsed = %+v", ph)
	}
	if d := distanceMeters(ph.Lon, ph.Lat, -122.144079, 37.738478); d > 120 {
		t.Fatalf("hint is %.0f m out", d)
	}

	// A handle with no hint gets the plain prefix.
	if plain := Handle("division", "abc", 0, 0); plain != "ov:division:abc" {
		t.Fatalf("plain form = %q", plain)
	}
	if plain := Handle("division", "", 0, 0); plain != "" {
		t.Fatalf("empty id produced %q", plain)
	}
	// The plain form carries no hint.
	plain, err := ParseHandle("ov:division:abc-123")
	if err != nil {
		t.Fatal(err)
	}
	if plain.HasHint || plain.ID != "abc-123" || plain.Kind != "division" {
		t.Fatalf("plain = %+v", plain)
	}

	// The long prefixes from the first draft still parse.
	for _, old := range []string{"overture:place:abc", "overture-extended:place:abc;9q8xh2j"} {
		if _, err := ParseHandle(old); err != nil {
			t.Errorf("long form %q rejected: %v", old, err)
		}
	}
	// So does a hinted handle under the short plain prefix: the hint decides.
	if ph, err := ParseHandle("ov:place:abc;9q8xh2j"); err != nil || !ph.HasHint || ph.ID != "abc" {
		t.Fatalf("plain prefix with a hint = %+v %v", ph, err)
	}
	if ph, err := ParseHandle("ove:place:abc"); err != nil || ph.HasHint || ph.ID != "abc" {
		t.Fatalf("extended prefix without a hint = %+v %v", ph, err)
	}

	for _, bad := range []string{
		"", "place:1", "ove:", "ove:place", "ove:nonsense:1", "ov:place:1;zzzzzzz!",
		"overture-extended:place:1;zzzzzzz!", "extended:place:1", "x:place:1",
	} {
		if _, err := ParseHandle(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func distanceMeters(lon1, lat1, lon2, lat2 float64) float64 {
	const rad = math.Pi / 180
	dlat := (lat2 - lat1) * rad
	dlon := (lon2 - lon1) * rad
	a := math.Sin(dlat/2)*math.Sin(dlat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dlon/2)*math.Sin(dlon/2)
	return 2 * 6371008.8 * math.Asin(math.Sqrt(a))
}
