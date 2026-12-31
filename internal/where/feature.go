package where

import (
	"fmt"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/jscheier/where-am-i/internal/geom"
	"github.com/jscheier/where-am-i/internal/pmtiles"
)

// Overture's own handle for a feature is its GERS id (the `id` column). Asking
// for a feature by that id is not something the data can answer by itself: the
// GeoParquet files and the PMTiles archives are indexed spatially, not by id, so
// resolving an id needs a place to look. Two of them work here:
//
//   - a division id plus a hint point, because the divisions archive holds every
//     polygon that could contain that point, and those features carry their
//     division_id;
//   - a shape reference (geo_*), which is this service's own content-addressed
//     handle for a geometry that has already been returned.

// DivisionPolygon returns the area geometry of a division, using a hint point
// to find the tiles that hold it.
//
// Tile geometry is clipped at tile boundaries, so a city that spans four tiles
// arrives as four fragments: this stitches them back together by walking into
// the neighbouring tiles while the division keeps appearing, then unioning the
// pieces. Without the stitch a division's area comes out as whatever fit inside
// one tile (San Leandro read 8 km2 instead of 34).
func (s *Service) DivisionPolygon(lon, lat float64, divisionID string) (string, error) {
	if divisionID == "" {
		return "", fmt.Errorf("where: a division id is required")
	}
	arch, err := s.archive("divisions")
	if err != nil {
		return "", err
	}
	if arch.maxZoom == 0 {
		return "", fmt.Errorf("where: divisions archive has no zoom levels")
	}
	z := uint32(arch.maxZoom)
	n := int64(1) << z
	startX, startY := pmtiles.ZXYFor(lon, lat, z)

	type tile struct{ x, y int64 }
	queue := []tile{{int64(startX), int64(startY)}}
	seen := map[tile]bool{}
	var pieces []geom.Geometry
	tilesRead := 0

	for len(queue) > 0 && tilesRead < 64 {
		t := queue[0]
		queue = queue[1:]
		if seen[t] || t.x < 0 || t.y < 0 || t.x >= n || t.y >= n {
			continue
		}
		seen[t] = true
		raw, err := arch.tile(z, uint32(t.x), uint32(t.y))
		if err != nil || raw == nil {
			continue
		}
		tilesRead++
		found := false
		feats, err := DecodeTilePolygons(raw, z, uint32(t.x), uint32(t.y))
		if err != nil {
			continue
		}
		for _, f := range feats {
			if f.Props["division_id"] != divisionID {
				continue
			}
			found = true
			g, err := geom.ParseGeoJSON([]byte(polysToGeoJSON(f.Shape)))
			if err != nil {
				continue
			}
			pieces = append(pieces, g)
		}
		if found {
			for dx := int64(-1); dx <= 1; dx++ {
				for dy := int64(-1); dy <= 1; dy++ {
					if nt := (tile{t.x + dx, t.y + dy}); !seen[nt] {
						queue = append(queue, nt)
					}
				}
			}
		}
	}
	if len(pieces) == 0 {
		return "", fmt.Errorf("where: division %q not found near %.5f,%.5f (a hint point inside it is needed)", divisionID, lat, lon)
	}

	merged := pieces[0]
	for _, p := range pieces[1:] {
		u, err := geom.Union(merged, p)
		if err != nil {
			continue
		}
		merged = u
	}
	s.debugf("division %s: %d fragment(s) over %d tiles, %.2f km2",
		clip(divisionID, 8), len(pieces), tilesRead, geom.AreaM2(merged)/1e6)
	raw, err := geom.MarshalGeoJSON(merged)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// polysToGeoJSON writes polygons as a GeoJSON Polygon or MultiPolygon.
func polysToGeoJSON(polys geo.Multi) string {
	ring := func(pts []geo.XY) string {
		out := "["
		for i, p := range pts {
			if i > 0 {
				out += ","
			}
			out += fmt.Sprintf("[%g,%g]", p.X, p.Y)
		}
		if len(pts) > 0 {
			first, last := pts[0], pts[len(pts)-1]
			if first != last {
				out += fmt.Sprintf(",[%g,%g]", first.X, first.Y)
			}
		}
		return out + "]"
	}
	poly := func(p geo.Poly) string {
		body := "[" + ring(p.Exterior)
		for _, h := range p.Holes {
			body += "," + ring(h)
		}
		return body + "]"
	}
	if len(polys) == 1 {
		return `{"type":"Polygon","coordinates":` + poly(polys[0]) + `}`
	}
	body := "["
	for i, p := range polys {
		if i > 0 {
			body += ","
		}
		body += poly(p)
	}
	return `{"type":"MultiPolygon","coordinates":` + body + `]}`
}
