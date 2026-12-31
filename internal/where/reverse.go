package where

import (
	"context"
	"fmt"
	"sort"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/parquet-go/parquet-go"
)

// addressLeaves are the columns a reverse/forward geocode reads.
var addressLeaves = []string{
	"id", "street", "number", "unit", "postcode", "postal_city", "country",
	"geometry", "bbox.xmin", "bbox.ymin", "bbox.xmax", "bbox.ymax",
}

// addr is one address point.
type addr struct {
	id             string
	street, number string
	unit, postcode string
	city, country  string
	lon, lat       float64
	distance       float64
}

// Label is the human form of the address.
func (a addr) Label() string {
	out := a.number
	if a.street != "" {
		if out != "" {
			out += " "
		}
		out += a.street
	}
	if a.unit != "" {
		out += " " + a.unit
	}
	if a.city != "" {
		if out != "" {
			out += ", "
		}
		out += a.city
	}
	return out
}

// Reverse finds the nearest addresses to a fix, plus the administrative chain.
func (s *Service) Reverse(ctx context.Context, req api.ReverseRequest) (api.ReverseResult, error) {
	lon, lat := req.Point.Lon, req.Point.Lat
	radius := req.RadiusM
	if radius <= 0 {
		radius = 200
	}
	if radius > 2000 {
		return api.ReverseResult{}, fmt.Errorf("where: reverse radius %.0f m is over the 2 km limit", radius)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 3
	}
	rel, err := s.Cat.Latest()
	if err != nil {
		return api.ReverseResult{}, err
	}
	rect := geo.Around(lon, lat, radius)
	addrs, err := s.addressesIn(rect, lon, lat, radius)
	if err != nil {
		return api.ReverseResult{}, err
	}
	sort.Slice(addrs, func(i, j int) bool { return addrs[i].distance < addrs[j].distance })
	if len(addrs) > limit {
		addrs = addrs[:limit]
	}

	res := api.ReverseResult{Release: rel}
	if len(addrs) > 0 {
		a := addrs[0]
		res.NearestM = round1(a.distance)
		res.Address = &api.GeocodeHit{
			Handle:  Handle("address", a.id, a.lon, a.lat),
			Label:   a.Label(),
			Address: a.Label(),
			Point:   api.Point{Lon: a.lon, Lat: a.lat},
			Score:   1 - a.distance/radius,
			Scope:   "region",
			GERS:    a.id,
			Components: map[string]string{
				"street": a.street, "housenumber": a.number, "unit": a.unit,
				"postcode": a.postcode, "city": a.city, "country": a.country,
			},
		}
	}

	// The chain makes the answer useful ("14 m away, in Redlands").
	who, err := s.WhoAmI(ctx, api.WhoAmIRequest{Point: req.Point})
	if err == nil {
		res.Divisions = who.Divisions
	}
	return res, nil
}

// addressesIn scans the address row groups covering a rect.
func (s *Service) addressesIn(rect geo.Rect, lon, lat, maxDist float64) ([]addr, error) {
	budget := s.budget()
	items, err := s.Cat.Items("addresses", "address")
	if err != nil {
		return nil, err
	}
	var out []addr
	for _, it := range items {
		if !it.BBox.Intersects(rect) {
			continue
		}
		at, size, err := s.Fetch.Reader(it.URL)
		if err != nil {
			return nil, err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return nil, err
		}
		proj, err := d.Project(addressLeaves...)
		if err != nil {
			return nil, err
		}
		idx := map[string]int{}
		for i, p := range proj.Paths {
			idx[p] = i
		}
		sel := d.Select(rect, s.maxRG())
		s.debugf("addresses: %s %d/%d row groups", clip(it.ID, 8), len(sel), len(d.RGs))
		for _, rgIdx := range sel {
			if budget.over() {
				s.debugf("addresses: byte budget spent, stopping")
				return out, nil
			}
			err := overture.Scan(d.RowGroup(rgIdx), proj, func(v []parquet.Value) {
				alon, alat, ok := geo.ParseWKBPoint(v[idx["geometry"]].ByteArray())
				if !ok {
					return
				}
				dist := geo.DistanceM(lon, lat, alon, alat)
				if dist > maxDist {
					return
				}
				out = append(out, addr{
					id:       str(v[idx["id"]]),
					street:   str(v[idx["street"]]),
					number:   str(v[idx["number"]]),
					unit:     str(v[idx["unit"]]),
					postcode: str(v[idx["postcode"]]),
					city:     str(v[idx["postal_city"]]),
					country:  str(v[idx["country"]]),
					lon:      alon, lat: alat, distance: dist,
				})
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
