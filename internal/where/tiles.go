package where

import (
	"fmt"
	"math"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/mvt"
)

// tileRange returns the tiles at a zoom that intersect a rect, in row-major
// order. A rect that wraps the antimeridian is split into two ranges.
func tileRange(z uint32, r geo.Rect) [][2]uint32 {
	n := int64(1) << z
	x0, x1 := int64(0), n-1
	if r.XMin <= r.XMax {
		x0 = floorDivX(r.XMin, z)
		x1 = floorDivX(r.XMax, z)
	}
	// Tile y grows southwards, so the north edge gives the first row.
	y0 := floorDivY(r.YMax, z)
	y1 := floorDivY(r.YMin, z)
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	if y0 < 0 {
		y0 = 0
	}
	if y1 >= n {
		y1 = n - 1
	}
	var out [][2]uint32
	add := func(x0, x1 int64) {
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				out = append(out, [2]uint32{uint32(x), uint32(y)})
			}
		}
	}
	if r.XMin <= r.XMax {
		add(clampX(x0, n), clampX(x1, n))
		return out
	}
	add(clampX(x0, n), n-1)
	add(0, clampX(x1, n))
	return out
}

func clampX(x, n int64) int64 {
	if x < 0 {
		return 0
	}
	if x >= n {
		return n - 1
	}
	return x
}

func floorDivX(lon float64, z uint32) int64 {
	n := float64(int64(1) << z)
	return int64(math.Floor((lon + 180) / 360 * n))
}

func floorDivY(lat float64, z uint32) int64 {
	n := float64(int64(1) << z)
	lat = math.Max(-85.05112878, math.Min(85.05112878, lat))
	rad := lat * math.Pi / 180
	return int64(math.Floor((1 - math.Log(math.Tan(rad)+1/math.Cos(rad))/math.Pi) / 2 * n))
}

// lift turns a tile-space coordinate into lon/lat.
func lift(p mvt.Pt, extent float64, z, tx, ty uint32) (lon, lat float64) {
	west, north := tileLonLat(z, tx, ty)
	east, south := tileLonLat(z, tx+1, ty+1)
	fx := float64(p.X) / extent
	fy := float64(p.Y) / extent
	return west + fx*(east-west), north - fy*(north-south)
}

// divisionsFromTiles collects division points near a fix from the PMTiles
// archive: the deep zoom carries neighbourhoods and microhoods, the shallow one
// carries localities, counties and regions. It replaces reading the 586 MB
// divisions parquet (and its 5 MB footer) for a point query.
func (s *Service) divisionsFromTiles(rect geo.Rect, lon, lat, near float64) ([]div, error) {
	arch, err := s.archive("divisions")
	if err != nil {
		return nil, err
	}
	if arch.maxZoom == 0 {
		return nil, fmt.Errorf("where: divisions archive has no zoom levels")
	}
	zooms := []uint32{uint32(arch.maxZoom)}
	if arch.maxZoom >= 10 && arch.maxZoom != 10 {
		zooms = append(zooms, 10)
	}
	budget := s.budget()
	seen := map[string]bool{}
	var out []div
	for _, z := range zooms {
		tiles := tileRange(z, rect)
		if len(tiles) > 16 { // a very wide radius: fall back to the deep tile only
			tiles = tileRange(z, geo.Around(lon, lat, 1000))
		}
		for _, t := range tiles {
			if budget.over() {
				s.debugf("whoami: byte budget spent after %d points", len(out))
				return out, nil
			}
			raw, err := arch.tile(z, t[0], t[1])
			if err != nil {
				return nil, err
			}
			if raw == nil {
				continue
			}
			layers, err := mvt.Unmarshal(raw)
			if err != nil {
				return nil, err
			}
			for _, layer := range layers {
				s.debugf("  z%d %d/%d layer %q features %d", z, t[0], t[1], layer.Name, len(layer.Features))
				if layer.Name != "division" {
					continue
				}
				ext := float64(layer.Extent)
				if ext == 0 {
					ext = 4096
				}
				for _, f := range layer.Features {
					if f.Type != mvt.Point || len(f.Points) == 0 {
						s.debugf("    skip feature type %d points %d rings %d", f.Type, len(f.Points), len(f.Rings))
						continue
					}
					id, _ := layer.Prop(f, "id")
					if id != "" && seen[id] {
						continue
					}
					plon, plat := lift(f.Points[0], ext, z, t[0], t[1])
					d := geo.DistanceM(lon, lat, plon, plat)
					if d > near {
						continue
					}
					name, _ := layer.Prop(f, "@name")
					subtype, _ := layer.Prop(f, "subtype")
					country, _ := layer.Prop(f, "country")
					names, _ := layer.Prop(f, "names")
					if id != "" {
						seen[id] = true
					}
					out = append(out, div{
						id: id, subtype: subtype, name: name, country: country,
						lon: plon, lat: plat, distance: d, names: names,
					})
				}
			}
		}
	}
	s.debugf("whoami: %d division points from tiles", len(out))
	return out, nil
}
