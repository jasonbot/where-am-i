package where

import (
	"fmt"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/jscheier/where-am-i/internal/geom"
	"github.com/jscheier/where-am-i/internal/mvt"
	"github.com/jscheier/where-am-i/internal/overture"
	"github.com/jscheier/where-am-i/internal/pmtiles"
	"github.com/parquet-go/parquet-go"
)

// Overture's handle for a feature is its GERS id, but the data cannot be asked
// for a feature by id: GeoParquet and PMTiles are indexed spatially, not by id.
// What makes an id usable is a hint — a point inside or at the feature, which
// every search result already carries. With the hint, each kind resolves:
//
//	division  the tiles that hold the division_id, stitched across tile clips
//	place     the z14 places tile at the point, matched by id
//	address   the addresses row group at the point, matched by id

// FeatureShape resolves an Overture feature id to GeoJSON, using a hint point.
func (s *Service) FeatureShape(kind, id string, lon, lat float64) (string, error) {
	if id == "" {
		return "", fmt.Errorf("where: an id is required")
	}
	switch kind {
	case "", "division":
		return s.DivisionPolygon(lon, lat, id)
	case "place":
		return s.placeShape(lon, lat, id)
	case "address":
		return s.addressShape(lon, lat, id)
	}
	return "", fmt.Errorf("where: unknown id kind %q (division, place or address)", kind)
}

// placeShape finds a place by id in the tile that holds the hint point.
func (s *Service) placeShape(lon, lat float64, placeID string) (string, error) {
	arch, err := s.archive("places")
	if err != nil {
		return "", err
	}
	if arch.maxZoom == 0 {
		return "", fmt.Errorf("where: places archive has no zoom levels")
	}
	z := uint32(arch.maxZoom)
	x, y := pmtiles.ZXYFor(lon, lat, z)
	for _, d := range [][2]int32{{0, 0}, {1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
		tx, ty := int32(x)+d[0], int32(y)+d[1]
		if tx < 0 || ty < 0 {
			continue
		}
		raw, err := arch.tile(z, uint32(tx), uint32(ty))
		if err != nil || raw == nil {
			continue
		}
		layers, err := mvt.Unmarshal(raw)
		if err != nil {
			continue
		}
		ext := 4096.0
		for _, layer := range layers {
			if layer.Extent != 0 {
				ext = float64(layer.Extent)
			}
			for _, f := range layer.Features {
				id, _ := layer.Prop(f, "id")
				if id != placeID || len(f.Points) == 0 {
					continue
				}
				plon, plat := lift(f.Points[0], ext, z, uint32(tx), uint32(ty))
				return fmt.Sprintf(`{"type":"Point","coordinates":[%g,%g]}`, plon, plat), nil
			}
		}
	}
	return "", fmt.Errorf("where: place %q not found near %.5f,%.5f", placeID, lat, lon)
}

// addressShape finds an address by id in the row group that holds the hint.
func (s *Service) addressShape(lon, lat float64, addressID string) (string, error) {
	rect := geo.Around(lon, lat, 25) // one address is small; the row group covers far more
	items, err := s.Cat.Items("addresses", "address")
	if err != nil {
		return "", err
	}
	for _, it := range items {
		if !it.BBox.Intersects(rect) {
			continue
		}
		at, size, err := s.Fetch.Reader(it.URL)
		if err != nil {
			return "", err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return "", err
		}
		proj, err := d.Project("id", "geometry")
		if err != nil {
			return "", err
		}
		sel := d.Select(rect, s.maxRG())
		for _, rgIdx := range sel {
			var found string
			err := overture.Scan(d.RowGroup(rgIdx), proj, func(v []parquet.Value) {
				if found != "" || str(v[0]) != addressID {
					return
				}
				if alon, alat, ok := geo.ParseWKBPoint(v[1].ByteArray()); ok {
					found = fmt.Sprintf(`{"type":"Point","coordinates":[%g,%g]}`, alon, alat)
				}
			})
			if err != nil {
				return "", err
			}
			if found != "" {
				return found, nil
			}
		}
	}
	return "", fmt.Errorf("where: address %q not found near %.5f,%.5f", addressID, lat, lon)
}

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
		if len(pts) > 1 {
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
