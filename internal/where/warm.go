package where

import (
	"context"
	"fmt"
	"time"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/jscheier/where-am-i/internal/overture"
	"github.com/parquet-go/parquet-go"
)

// WarmOptions says which region and which layers to pull down.
type WarmOptions struct {
	Rect geo.Rect
	// Layers to warm; all three default to true.
	Divisions bool
	Places    bool
	Addresses bool
	// MaxRowGroups caps row groups per file (0 = every row group intersecting
	// the region, which is what makes the warmed region truly offline-ready).
	MaxRowGroups int
}

// WarmStats reports what a warm run pulled.
type WarmStats struct {
	Divisions int // tiles
	Places    int // row groups
	Addresses int // row groups
	Bytes     int64
	Elapsed   time.Duration
}

// String renders the stats for a CLI.
func (w WarmStats) String() string {
	return fmt.Sprintf("%d division tiles, %d place row groups, %d address row groups: %.1f MB in %s",
		w.Divisions, w.Places, w.Addresses, float64(w.Bytes)/1e6, w.Elapsed.Round(time.Millisecond))
}

// Warm pulls every byte a query in this region would need, so the same region
// answers without the network afterwards. It is the same code paths a query
// takes: division tiles at the zooms whoami uses, and the pruned places and
// addresses row groups that POI and reverse geocoding read.
func (s *Service) Warm(ctx context.Context, opt WarmOptions) (WarmStats, error) {
	var st WarmStats
	t0 := time.Now()
	placesBefore := s.Fetch.Stats().Bytes
	archiveBefore := int64(0)
	if s.ArchiveFetch != nil {
		archiveBefore = s.ArchiveFetch.Stats().Bytes
	}

	if opt.Divisions {
		n, err := s.warmDivisions(opt.Rect)
		if err != nil {
			return st, err
		}
		st.Divisions = n
	}
	if opt.Places {
		n, err := s.warmRowGroups("places", opt.Rect, opt.MaxRowGroups, func(d *overture.Dataset) (*overture.Projection, error) {
			proj, err := d.Project(placesLeaves...)
			if err != nil {
				return nil, err
			}
			return proj, proj.AddMulti(d, placesMulti...)
		})
		if err != nil {
			return st, err
		}
		st.Places = n
	}
	if opt.Addresses {
		n, err := s.warmRowGroups("addresses", opt.Rect, opt.MaxRowGroups, func(d *overture.Dataset) (*overture.Projection, error) {
			return d.Project(addressLeaves...)
		})
		if err != nil {
			return st, err
		}
		st.Addresses = n
	}

	st.Bytes = s.Fetch.Stats().Bytes - placesBefore
	if s.ArchiveFetch != nil {
		st.Bytes += s.ArchiveFetch.Stats().Bytes - archiveBefore
	}
	st.Elapsed = time.Since(t0)
	return st, nil
}

// DefaultNearRadiusM is how far whoami looks for nearby neighbourhoods when the
// caller does not say, which is therefore how far a warm run must cover.
const DefaultNearRadiusM = 5000

// warmDivisions fetches every division tile the region touches, at the same
// zooms whoami reads. The region is widened to whoami's default look radius,
// otherwise a warmed 1 km box still misses the tiles a bare whoami reads.
func (s *Service) warmDivisions(rect geo.Rect) (int, error) {
	cx := (rect.XMin + rect.XMax) / 2
	cy := (rect.YMin + rect.YMax) / 2
	if look := geo.Around(cx, cy, DefaultNearRadiusM); !rectCovers(rect, look) {
		rect = look
	}
	arch, err := s.archive("divisions")
	if err != nil {
		return 0, err
	}
	if arch.maxZoom == 0 {
		return 0, fmt.Errorf("where: divisions archive has no zoom levels")
	}
	zooms := []uint32{uint32(arch.maxZoom)}
	if arch.maxZoom >= 10 && arch.maxZoom != 10 {
		zooms = append(zooms, 10)
	}
	var n int
	for _, z := range zooms {
		for _, t := range tileRange(z, rect) {
			if _, err := arch.tile(z, t[0], t[1]); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// rectCovers reports whether a covers b.
func rectCovers(a, b geo.Rect) bool {
	return a.XMin <= b.XMin && a.XMax >= b.XMax && a.YMin <= b.YMin && a.YMax >= b.YMax
}

// warmRowGroups reads the row groups of a theme that intersect the rect.
func (s *Service) warmRowGroups(theme string, rect geo.Rect, maxRG int, project func(*overture.Dataset) (*overture.Projection, error)) (int, error) {
	typ := "place"
	if theme == "addresses" {
		typ = "address"
	}
	items, err := s.Cat.Items(theme, typ)
	if err != nil {
		return 0, err
	}
	var n int
	for _, it := range items {
		if !it.BBox.Intersects(rect) {
			continue
		}
		at, size, err := s.Fetch.Reader(it.URL)
		if err != nil {
			return n, err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return n, err
		}
		proj, err := project(d)
		if err != nil {
			return n, err
		}
		for _, rgIdx := range d.Select(rect, maxRG) {
			err := overture.ScanMulti(d.RowGroup(rgIdx), proj, func([]parquet.Value, [][]parquet.Value) {})
			if err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}
