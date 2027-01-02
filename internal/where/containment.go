package where

import (
	"fmt"
	"math"
	"sync"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/mvt"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/pmtiles"
)

// PolyFeature is one decoded polygon feature from a tile, in lon/lat.
type PolyFeature struct {
	Name  string
	Props map[string]string
	Shape geo.Multi
}

// DecodeTilePolygons lifts every polygon in a tile into lon/lat. It is used by
// the containment pass and by the tile debugging command.
func DecodeTilePolygons(raw []byte, z, tx, ty uint32) ([]PolyFeature, error) {
	layers, err := mvt.Unmarshal(raw)
	if err != nil {
		return nil, err
	}
	var out []PolyFeature
	for _, layer := range layers {
		ext := float64(layer.Extent)
		if ext == 0 {
			ext = 4096
		}
		west, north := tileLonLat(z, tx, ty)
		east, south := tileLonLat(z, tx+1, ty+1)
		for _, f := range layer.Features {
			if f.Type != mvt.Polygon || len(f.Rings) == 0 {
				continue
			}
			polys := ringsToPolys(f.Rings, ext, west, north, east, south)
			if len(polys) == 0 {
				continue
			}
			pf := PolyFeature{Shape: geo.Multi(polys), Props: map[string]string{}}
			pf.Name, _ = layer.Prop(f, "@name")
			for i := 0; i+1 < len(f.Tags); i += 2 {
				ki, vi := int(f.Tags[i]), int(f.Tags[i+1])
				if ki >= len(layer.Keys) || vi >= len(layer.Values) {
					continue
				}
				v := layer.Values[vi]
				val := v.S
				if v.Kind != 's' {
					val = fmt.Sprint(v.I)
				}
				pf.Props[layer.Keys[ki]] = val
			}
			out = append(out, pf)
		}
	}
	return out, nil
}

// divisionsFromTile decodes one MVT tile and keeps the polygons holding the fix.
// Overture's divisions archive is spatially indexed, so a single tile at the
// deepest zoom carries every polygon that could contain the point.
func divisionsFromTile(raw []byte, z, tx, ty uint32, lon, lat float64) ([]div, error) {
	feats, err := DecodeTilePolygons(raw, z, tx, ty)
	if err != nil {
		return nil, fmt.Errorf("where: decode tile: %w", err)
	}
	var out []div
	for _, f := range feats {
		if !f.Shape.Contains(lon, lat) {
			continue
		}
		land, hasLand := f.Props["is_land"]
		b := f.Shape.BBox()
		// Expose the division id, not the area feature id: it is the handle a
		// caller can hand back to us (division_id) and the one that matches the
		// point layer.
		id := f.Props["division_id"]
		if id == "" {
			id = f.Props["id"]
		}
		out = append(out, div{
			id: id, subtype: f.Props["subtype"], name: f.Name,
			names:   f.Props["names"],
			country: f.Props["country"], lon: lon, lat: lat,
			in: true, land: !hasLand || land == "true",
			area: (b.XMax - b.XMin) * (b.YMax - b.YMin),
		})
	}
	return out, nil
}

// ringsToPolys lifts MVT rings into lon/lat polygons, grouping holes with their
// exterior by winding: in tile space (y down) an exterior ring has positive area.
func ringsToPolys(rings [][]mvt.Pt, ext, west, north, east, south float64) []geo.Poly {
	var out []geo.Poly
	var cur *geo.Poly
	for _, ring := range rings {
		if len(ring) < 3 {
			continue
		}
		pts := make([]geo.XY, len(ring))
		for i, p := range ring {
			fx, fy := float64(p.X)/ext, float64(p.Y)/ext
			pts[i] = geo.XY{
				X: west + fx*(east-west),
				Y: north - fy*(north-south), // tile y grows southwards
			}
		}
		if ringArea(ring) > 0 {
			if cur != nil {
				out = append(out, *cur)
			}
			cur = &geo.Poly{}
			cur.Exterior = pts
		} else if cur != nil {
			cur.Holes = append(cur.Holes, pts)
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	for i := range out {
		out[i] = geo.NewPoly(out[i].Exterior, out[i].Holes)
	}
	return out
}

// ringArea is the shoelace area in tile space (sign indicates winding).
func ringArea(ring []mvt.Pt) float64 {
	var a float64
	for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
		a += float64(ring[j].X)*float64(ring[i].Y) - float64(ring[i].X)*float64(ring[j].Y)
	}
	return a / 2
}

// tileLonLat returns the north-west corner of a tile.
func tileLonLat(z, x, y uint32) (lon, lat float64) {
	n := float64(uint32(1) << z)
	lon = float64(x)/n*360 - 180
	lat = math.Atan(math.Sinh(math.Pi*(1-2*float64(y)/n))) * 180 / math.Pi
	return lon, lat
}

// containmentPMTiles answers "which division polygons hold this point?" for a
// few kilobytes instead of the tens of megabytes the parquet row groups cost.
func (s *Service) containmentPMTiles(lon, lat float64) ([]div, error) {
	arch, err := s.archive("divisions")
	if err != nil {
		return nil, err
	}
	if arch.maxZoom == 0 {
		return nil, fmt.Errorf("where: divisions archive has no zoom levels")
	}
	s.debugf("containment: archive max zoom %d, %d root entries", arch.maxZoom, len(arch.rootEntries()))
	for z := arch.maxZoom; ; z-- {
		tx, ty := pmtiles.ZXYFor(lon, lat, uint32(z))
		raw, err := arch.tile(uint32(z), tx, ty)
		if err != nil {
			return nil, err
		}
		if raw != nil {
			s.debugf("containment: z%d/%d/%d %d bytes", z, tx, ty, len(raw))
			return divisionsFromTile(raw, uint32(z), tx, ty, lon, lat)
		}
		if z == 0 {
			return nil, nil
		}
	}
}

// archive opens (once) a theme's PMTiles archive.
func (s *Service) archive(theme string) (*pmtilesArchive, error) {
	s.archerMu.Lock()
	if s.archers == nil {
		s.archers = map[string]*pmtilesArchive{}
	}
	a := s.archers[theme]
	s.archerMu.Unlock()
	if a != nil {
		if err := a.open(); err != nil {
			return nil, err
		}
		return a, nil
	}
	a = &pmtilesArchive{svc: s, theme: theme}
	if err := a.open(); err != nil {
		return nil, err
	}
	s.archerMu.Lock()
	s.archers[theme] = a
	s.archerMu.Unlock()
	return a, nil
}

type pmtilesArchive struct {
	svc     *Service
	theme   string
	mu      sync.Mutex
	arch    *pmtiles.Archive
	maxZoom uint8
}

func (a *pmtilesArchive) open() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.arch != nil {
		return nil
	}
	f := a.svc.Fetch
	if a.svc.ArchiveFetch != nil {
		f = a.svc.ArchiveFetch
	}
	arch, _, _, err := OpenArchive(a.svc.Cat, f, a.theme)
	if err != nil {
		return err
	}
	a.arch = arch
	a.maxZoom = arch.H.MaxZoom
	return nil
}

// ArchiveFetch is the fetcher a Service reads PMTiles archives with.
func (s *Service) archiveFetcher() *overture.Fetcher {
	if s.ArchiveFetch != nil {
		return s.ArchiveFetch
	}
	return s.Fetch
}

// OpenArchive resolves a theme's PMTiles archive and opens it. A release can
// move or withdraw the archive a document names while the document keeps its
// cached copy, so an archive that is gone is resolved again before the failure
// is reported: the second document usually names a live object, and if it does
// not, the archive's derived location is tried before giving up.
func OpenArchive(cat *overture.Catalog, f *overture.Fetcher, theme string) (*pmtiles.Archive, int64, overture.Archive, error) {
	arc, err := cat.ThemeArchive(theme)
	if err != nil {
		return nil, 0, arc, err
	}
	at, size, err := f.Reader(arc.URL)
	if err != nil && overture.IsGone(err) {
		if rerr := cat.Refresh(theme); rerr == nil {
			if again, e := cat.ThemeArchive(theme); e == nil && again.URL != arc.URL {
				arc = again
				at, size, err = f.Reader(arc.URL)
			}
		}
		// Still gone: the document names a host that no longer has the
		// object, so fall back to where archives live under the tiles base.
		for _, u := range arc.Candidates() {
			if err == nil || !overture.IsGone(err) {
				break
			}
			if u == arc.URL {
				continue
			}
			if at, size, err = f.Reader(u); err == nil {
				arc.URL = u
			}
		}
	}
	if err != nil {
		return nil, 0, arc, fmt.Errorf("overture: %s archive of release %s: %w", theme, arc.Release, err)
	}
	a, err := pmtiles.Open(at, size)
	if err != nil {
		return nil, 0, arc, fmt.Errorf("overture: %s archive of release %s: %w", theme, arc.Release, err)
	}
	return a, size, arc, nil
}

func (a *pmtilesArchive) rootEntries() []pmtiles.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.arch == nil {
		return nil
	}
	return a.arch.Root()
}

func (a *pmtilesArchive) tile(z, x, y uint32) ([]byte, error) {
	a.mu.Lock()
	arch := a.arch
	a.mu.Unlock()
	if arch == nil {
		return nil, fmt.Errorf("where: archive not open")
	}
	return arch.Tile(z, x, y)
}
