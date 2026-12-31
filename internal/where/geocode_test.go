package where

import "testing"

func TestParseAddressQuery(t *testing.T) {
	aq := parseAddressQuery("599 MacArthur Blvd, San Leandro, CA 94577")
	if aq.number != "599" {
		t.Errorf("number = %q", aq.number)
	}
	if aq.street != "MacArthur Blvd" {
		t.Errorf("street = %q", aq.street)
	}
	if aq.city != "San Leandro" {
		t.Errorf("city = %q", aq.city)
	}
	if aq.postcode != "94577" {
		t.Errorf("postcode = %q", aq.postcode)
	}

	aq = parseAddressQuery("kuthuparamba")
	if aq.number != "" || aq.street != "kuthuparamba" || aq.city != "" {
		t.Errorf("bare name parsed as %+v", aq)
	}
}

func TestMatchAddress(t *testing.T) {
	a := addr{number: "599", street: "MacArthur Blvd", city: "San Leandro", postcode: "94577", country: "US"}
	cases := []struct {
		q     string
		ok    bool
		score float64
	}{
		{"599 MacArthur Blvd, San Leandro", true, 1.05},
		{"MacArthur Blvd, San Leandro", true, 1.0}, // no number asked
		{"600 MacArthur Blvd, San Leandro", false, 0},
		{"599 MacArthur Blvd, Oakland", false, 0},
		{"599 MacArthur Blvd, San Leandro, 94578", false, 0},
		{"599 Grand Ave, San Leandro", false, 0},
		{"599 MacArthur Boulevard, San Leandro", false, 0}, // different street text
	}
	for _, c := range cases {
		score, ok := matchAddress(parseAddressQuery(c.q), a)
		if ok != c.ok {
			t.Errorf("%q matched = %v, want %v", c.q, ok, c.ok)
			continue
		}
		if ok && (score < c.score-0.01 || score > c.score+0.01) {
			t.Errorf("%q score = %.2f, want %.2f", c.q, score, c.score)
		}
	}
}

func TestScoreNameOrdering(t *testing.T) {
	if scoreName("Kuthuparamba", "kuthuparamba") <= scoreName("Kuthuparamba", "kuthuparamba area") {
		t.Fatal("an exact name did not outrank a longer one")
	}
	if scoreName("Kuthuparamba", "kuthuparamba area") <= scoreName("Kuthuparamba", "north kuthuparamba") {
		t.Fatal("a prefix did not outrank a substring")
	}
}

func TestNormalizeName(t *testing.T) {
	for _, c := range [][2]string{
		{"San  Leandro", "san leandro"},
		{"São Tomé", "são tomé"},
		{"Kuthuparamba - Kerala", "kuthuparamba kerala"},
		{"  Redlands,  CA ", "redlands ca"},
	} {
		if got := normalizeName(c[0]); got != c[1] {
			t.Errorf("normalizeName(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}
