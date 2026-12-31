// Package where answers questions about a location: what is it inside, what is
// near it, what is there.
package where

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/jscheier/where-am-i/internal/api"
	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/jscheier/where-am-i/internal/overture"
	"github.com/parquet-go/parquet-go"
)

// Service is the read side of the map: it owns a fetcher and a catalog.
type Service struct {
	Cat   *overture.Catalog
	Fetch *overture.Fetcher

	// MaxRowGroups caps how many row groups one file may contribute to a query.
	MaxRowGroups int
	// Polygons turns on the PMTiles containment pass: a few kilobytes, and it
	// turns "nearest" into "inside".
	Polygons bool
	// Debug, when set, receives one line per phase.
	Debug func(format string, args ...any)

	archerMu sync.Mutex
	archers  map[string]*pmtilesArchive
}

// subtype order, biggest first.
var subtypeRank = map[string]int{
	"country": 0, "dependency": 1, "region": 2, "macroregion": 3, "macrocounty": 4,
	"county": 5, "localadmin": 6, "locality": 7, "macrohood": 8, "neighborhood": 9,
	"microhood": 10,
}

func rankOf(subtype string) int {
	if r, ok := subtypeRank[subtype]; ok {
		return r
	}
	return 99
}

// div is one administrative feature found near the query point.
type div struct {
	id       string
	subtype  string
	name     string
	country  string
	lon      float64
	lat      float64
	distance float64
	area     float64 // bounding-box area, for telling overlapping divisions apart
	in       bool    // the point is inside this feature (containment pass only)
	land     bool    // land rather than maritime geometry
}

func (s *Service) debugf(format string, args ...any) {
	if s.Debug != nil {
		s.Debug(format, args...)
	}
}

func (s *Service) maxRG() int {
	if s.MaxRowGroups <= 0 {
		return 4
	}
	return s.MaxRowGroups
}

// WhoAmI reports the administrative chain around a fix.
func (s *Service) WhoAmI(ctx context.Context, req api.WhoAmIRequest) (api.WhoAmIResult, error) {
	lon, lat := req.Point.Lon, req.Point.Lat
	if lon == 0 && lat == 0 && req.Point == (api.Point{}) {
		return api.WhoAmIResult{}, fmt.Errorf("where: point required")
	}
	near := req.NearRadiusM
	if near <= 0 {
		near = 5000
	}
	rect := geo.Around(lon, lat, near)

	rel, err := s.Cat.Latest()
	if err != nil {
		return api.WhoAmIResult{}, err
	}
	pts, err := s.divisionPoints(rect, lon, lat, near)
	if err != nil {
		return api.WhoAmIResult{}, err
	}
	var contained []div
	if s.Polygons {
		contained, err = s.containmentPMTiles(lon, lat)
		if err != nil {
			return api.WhoAmIResult{}, err
		}
	}
	res := assemble(pts, contained, near)
	res.Release = rel
	return res, nil
}

// divisionPoints scans the divisions theme for point features near the fix.
// Polygons are not needed: each division carries a representative point, and
// that is enough to name the place and to say how far away it is.
func (s *Service) divisionPoints(rect geo.Rect, lon, lat, near float64) ([]div, error) {
	items, err := s.Cat.Items("divisions", "division")
	if err != nil {
		return nil, err
	}
	var out []div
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
		proj, err := d.Project("id", "subtype", "names.primary", "country", "geometry")
		if err != nil {
			return nil, err
		}
		geomCol := proj.Paths[len(proj.Paths)-1] // "geometry"
		sel := d.Select(rect, s.maxRG())
		s.debugf("division points: %d/%d row groups", len(sel), len(d.RGs))
		for _, rgIdx := range sel {
			rows := 0
			err := overture.Scan(d.RowGroup(rgIdx), proj, func(v []parquet.Value) {
				rows++
				plon, plat, ok := geo.ParseWKBPoint(v[4].ByteArray())
				if !ok {
					return
				}
				dist := geo.DistanceM(lon, lat, plon, plat)
				if dist > near {
					return
				}
				out = append(out, div{
					id:       v[0].String(),
					subtype:  v[1].String(),
					name:     v[2].String(),
					country:  str(v[3]),
					lon:      plon,
					lat:      plat,
					distance: dist,
				})
			})
			if err != nil {
				return nil, err
			}
			_ = geomCol
			s.debugf("  row group %d: %d rows", rgIdx, rows)
		}
	}
	return out, nil
}

// assemble merges the two passes into one ordered answer.
func assemble(pts, contained []div, near float64) api.WhoAmIResult {
	best := map[string]div{} // per subtype
	put := func(d div) {
		cur, ok := best[d.subtype]
		if !ok {
			best[d.subtype] = d
			return
		}
		// A containing polygon beats a nearest point; otherwise keep the closer.
		if d.in && !cur.in {
			best[d.subtype] = d
			return
		}
		if d.in != cur.in {
			return
		}
		if d.in {
			// Two polygons of the same subtype both hold the fix. Coarse levels
			// (a city, a county) are the bigger shape; fine levels (a
			// neighbourhood) are the smaller, more specific one.
			if (rankOf(d.subtype) <= 7) == (d.area > cur.area) && d.area != cur.area {
				best[d.subtype] = d
			}
			return
		}
		if d.distance < cur.distance {
			best[d.subtype] = d
		}
	}
	for _, d := range pts {
		put(d)
	}
	for _, d := range contained {
		put(d)
	}

	var chain []api.Division
	for _, d := range best {
		dist := d.distance
		if d.in {
			dist = 0 // "inside" is not a distance
		}
		chain = append(chain, api.Division{
			Subtype: d.subtype, Name: d.name, DivisionID: d.id,
			AdminLevel: rankOf(d.subtype), DistanceM: round1(dist), Contains: d.in,
		})
	}
	sort.Slice(chain, func(i, j int) bool {
		if chain[i].AdminLevel != chain[j].AdminLevel {
			return chain[i].AdminLevel < chain[j].AdminLevel
		}
		return chain[i].DistanceM < chain[j].DistanceM
	})

	res := api.WhoAmIResult{Divisions: chain}
	// The label names what the fix is inside; only if nothing is proven do we
	// fall back to the nearest names, so a one-line answer never says "in
	// Chinatown" when Chinatown is 300 m away.
	var names []string
	anyIn := false
	for _, d := range chain {
		if d.Subtype == "country" {
			res.Country = d.Name
		}
		if d.Contains && d.Name != "" {
			names = append(names, d.Name)
			anyIn = true
		}
	}
	if !anyIn {
		for _, d := range chain {
			if d.Name != "" {
				names = append(names, d.Name)
			}
		}
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	// Berlin's boroughs are localities inside the state of Berlin, so the same
	// name can appear twice in a row; say it once.
	var dedup []string
	for _, n := range names {
		if len(dedup) > 0 && dedup[len(dedup)-1] == n {
			continue
		}
		dedup = append(dedup, n)
	}
	res.Label = joinComma(dedup)

	// Nearby: the closest finer-grained places that do not contain the fix.
	var nearby []div
	for _, d := range pts {
		if d.in {
			continue
		}
		switch d.subtype {
		case "neighborhood", "microhood", "macrohood", "locality":
			nearby = append(nearby, d)
		}
	}
	sort.Slice(nearby, func(i, j int) bool { return nearby[i].distance < nearby[j].distance })
	for i, d := range nearby {
		if i == 3 {
			break
		}
		res.Nearby = append(res.Nearby, api.Division{
			Subtype: d.subtype, Name: d.name, DivisionID: d.id,
			AdminLevel: rankOf(d.subtype), DistanceM: round1(d.distance), Contains: false,
		})
	}
	return res
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func str(v parquet.Value) string {
	if v.IsNull() {
		return ""
	}
	return v.String()
}

func round1(f float64) float64 {
	if f == 0 {
		return 0
	}
	return float64(int(f*10+0.5)) / 10
}

func joinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}
