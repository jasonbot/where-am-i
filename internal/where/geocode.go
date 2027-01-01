package where

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
)

// Geocode resolves a place name or address. Two sources answer it: the division
// name index (global, instant, coarse) and the address theme (needs a focus,
// exact to the house number).
func (s *Service) Geocode(ctx context.Context, req api.GeocodeRequest) (api.GeocodeResult, error) {
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return api.GeocodeResult{}, fmt.Errorf("where: geocode needs a query")
	}
	rel, err := s.Cat.Latest()
	if err != nil {
		return api.GeocodeResult{}, err
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	res := api.GeocodeResult{Query: q, Release: rel}

	// Division names: fast, worldwide, no scope needed.
	langs := parseLanguages(req.Lang)
	if idx, err := s.nameIndex(); err == nil {
		for _, e := range idx.Lookup(q, limit) {
			name, country := idx.Name(e), idx.Country(e)
			nameLang := ""
			if len(langs) > 0 {
				if n, l := idx.Localized(e, langs); n != "" {
					name, nameLang = n, l
				}
			}
			label := name
			if country != "" {
				label += ", " + country
			}
			res.Hits = append(res.Hits, api.GeocodeHit{
				Handle: Handle("division", idx.ID(e), e.lon, e.lat),
				Label:  label, Point: api.Point{Lon: e.lon, Lat: e.lat},
				Score: scoreName(q, idx.Norm(e)), Scope: "admin", GERS: idx.ID(e),
				Components: map[string]string{
					"subtype": idx.Subtype(e), "country": country, "name_lang": nameLang,
					"population": strconv.FormatInt(idx.Population(e), 10),
				},
			})
		}
	}

	// Addresses: needs a focus, and answers exactly.
	if req.Focus != nil {
		radius := req.Radius
		if radius <= 0 {
			radius = 25000
		}
		if radius > 50000 {
			radius = 50000
		}
		aq := parseAddressQuery(q)
		rect := geo.Around(req.Focus.Lon, req.Focus.Lat, radius)
		addrs, err := s.addressesIn(rect, req.Focus.Lon, req.Focus.Lat, radius)
		if err != nil {
			return api.GeocodeResult{}, err
		}
		s.debugf("geocode: %d addresses in the focus area", len(addrs))
		for _, a := range addrs {
			score, ok := matchAddress(aq, a)
			if !ok {
				continue
			}
			// Break ties in favour of what is nearer the focus.
			score -= a.distance / 400000
			res.Hits = append(res.Hits, api.GeocodeHit{
				Handle: Handle("address", a.id, a.lon, a.lat),
				Label:  a.Label(), Address: a.Label(),
				Point: api.Point{Lon: a.lon, Lat: a.lat},
				Score: score, Scope: "region", GERS: a.id,
				Components: map[string]string{
					"street": a.street, "housenumber": a.number, "unit": a.unit,
					"postcode": a.postcode, "city": a.city, "country": a.country,
				},
			})
		}
	}

	// Stable: equal scores keep the order the sources gave, which for divisions
	// is biggest population first.
	sort.SliceStable(res.Hits, func(i, j int) bool { return res.Hits[i].Score > res.Hits[j].Score })
	if len(res.Hits) > limit {
		res.Hits = res.Hits[:limit]
	}
	return res, nil
}

// addrQuery is a query split into the parts that can be matched exactly.
type addrQuery struct {
	number, street, city, postcode string
}

func parseAddressQuery(q string) addrQuery {
	var aq addrQuery
	for _, f := range strings.Split(q, " ") {
		if looksLikePostcode(f) && aq.postcode == "" {
			aq.postcode = f
		}
	}
	parts := strings.Split(q, ",")
	street := strings.TrimSpace(parts[0])
	if len(parts) > 1 {
		aq.city = strings.TrimSpace(parts[1])
	}
	toks := strings.Fields(street)
	if len(toks) > 1 && isNumber(toks[0]) {
		aq.number = toks[0]
		toks = toks[1:]
	}
	aq.street = strings.Join(toks, " ")
	aq.city = strings.TrimSpace(strings.TrimSuffix(aq.city, " "+aq.postcode))
	return aq
}

func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func looksLikePostcode(s string) bool {
	digits := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	return digits >= 4 && digits == len([]rune(s))
}

// matchAddress scores an address against a parsed query.
func matchAddress(aq addrQuery, a addr) (float64, bool) {
	qStreet := normalizeName(aq.street)
	qCity := normalizeName(aq.city)
	if qStreet == "" && qCity == "" {
		return 0, false
	}
	if aq.number != "" && !strings.EqualFold(aq.number, a.number) {
		return 0, false
	}
	if aq.postcode != "" && a.postcode != "" && aq.postcode != a.postcode {
		return 0, false
	}
	if qCity != "" {
		haveCity := normalizeName(a.city)
		if haveCity != "" && !strings.Contains(haveCity, qCity) && !strings.Contains(qCity, haveCity) {
			return 0, false
		}
	}
	score := 0.0
	have := normalizeName(a.street)
	switch {
	case qStreet == "":
		score = 0.4 // city-only query: weak
	case have == qStreet:
		score = 1
	case strings.HasPrefix(have, qStreet) || strings.HasPrefix(qStreet, have):
		score = 0.9
	case strings.Contains(have, qStreet) || strings.Contains(qStreet, have):
		score = 0.7
	default:
		return 0, false
	}
	if aq.number != "" {
		score += 0.05
	}
	return score, true
}

// scoreName ranks a name match.
func scoreName(q, norm string) float64 {
	nq := normalizeName(q)
	switch {
	case norm == nq:
		return 1
	case strings.HasPrefix(norm, nq):
		return 0.85
	case strings.Contains(norm, nq):
		return 0.6
	}
	return 0.5
}
