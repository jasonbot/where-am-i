package where

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/mvt"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/pmtiles"
	"github.com/parquet-go/parquet-go"
)

// The verbs the CLI grew first and the two transports did not have: scan, tile,
// info, warm, prune, index, bench and health. Each is argument checking plus
// result shaping over machinery that already lives in this package, so the REST
// handlers and the MCP tools stay thin and the three surfaces answer alike.

// scanDefaultLimit bounds a sweep that did not ask for a bound. A whole-country
// sweep can match millions of rows, and a transport that returns them all is a
// transport that hangs.
const scanDefaultLimit = 200

// maxRadiusM is the same cap the CLI puts on a radius around a point.
const maxRadiusM = 200000

// rectFor turns a request's bbox or point-plus-radius into a rectangle, with the
// CLI's defaults and its 200 km cap.
func rectFor(bbox []float64, p *api.Point, radiusM, defRadius float64) (geo.Rect, error) {
	if len(bbox) != 0 {
		if len(bbox) != 4 {
			return geo.Rect{}, fmt.Errorf("bbox needs minlon,minlat,maxlon,maxlat")
		}
		if bbox[0] > bbox[2] || bbox[1] > bbox[3] {
			return geo.Rect{}, fmt.Errorf("bbox is inside out: %v", bbox)
		}
		return geo.Rect{XMin: bbox[0], YMin: bbox[1], XMax: bbox[2], YMax: bbox[3]}, nil
	}
	if p == nil {
		return geo.Rect{}, fmt.Errorf("give bbox, or point with radius_m")
	}
	if radiusM <= 0 {
		radiusM = defRadius
	}
	if radiusM > maxRadiusM {
		radiusM = maxRadiusM
	}
	return geo.Around(p.Lon, p.Lat, radiusM), nil
}

func rectSlice(r geo.Rect) []float64 {
	return []float64{r.XMin, r.YMin, r.XMax, r.YMax}
}

// ScanRegion sweeps a region for places whose name matches any pattern.
func (s *Service) ScanRegion(ctx context.Context, req api.ScanRequest) (api.ScanResult, error) {
	_ = ctx
	if len(req.Names) == 0 {
		return api.ScanResult{}, fmt.Errorf("names is required: one or more name substrings")
	}
	rect, err := rectFor(req.BBox, req.Point, req.RadiusM, 5000)
	if err != nil {
		return api.ScanResult{}, err
	}
	theme, typ := req.Theme, req.Type
	if theme == "" {
		theme, typ = "places", "place"
	}
	if typ == "" {
		typ = "place"
	}
	workers := req.Workers
	if workers <= 0 {
		workers = 6
	}
	matches, st, err := s.Scan(ScanOptions{
		Theme: theme, Type: typ, Rect: rect,
		Names: req.Names, Categories: req.Categories, Workers: workers,
	})
	if err != nil {
		return api.ScanResult{}, err
	}
	out := api.ScanResult{
		Theme:  theme,
		Region: rectSlice(rect),
		Names:  req.Names,
		Stats: api.ScanStats{
			RowGroups: st.RowGroups, Cached: st.Cached, Matches: st.Matches,
			Bytes: st.Bytes, ElapsedMS: st.Elapsed.Milliseconds(),
		},
		Total: len(matches),
	}
	limit := req.Limit
	if limit == 0 {
		limit = scanDefaultLimit
	}
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
		out.Truncated = true
	}
	for _, m := range matches {
		out.Matches = append(out.Matches, api.ScanMatch{
			ID: m.ID, Name: m.Name, Category: m.Category,
			Lon: m.Lon, Lat: m.Lat, Pattern: m.Pattern,
		})
	}
	if rel, err := s.Cat.Latest(); err == nil {
		out.Release = rel
	}
	if s.IndexDir != "" {
		out.PartsDir = filepath.Join(s.IndexDir, "scan", theme)
	}
	return out, nil
}

// ThemeInfo lists the parquet parts a theme and type are made of.
func (s *Service) ThemeInfo(ctx context.Context, req api.ThemeInfoRequest) (api.ThemeInfoResult, error) {
	_ = ctx
	theme, typ := req.Theme, req.Type
	if theme == "" {
		theme, typ = "places", "place"
	}
	if typ == "" {
		typ = "place"
	}
	rel, err := s.Cat.Latest()
	if err != nil {
		return api.ThemeInfoResult{}, err
	}
	items, err := s.Cat.Items(theme, typ)
	if err != nil {
		return api.ThemeInfoResult{}, err
	}
	out := api.ThemeInfoResult{Release: rel, Theme: theme, Type: typ}
	for _, it := range items {
		out.Parts = append(out.Parts, api.ThemePart{
			ID:   it.ID,
			BBox: []float64{it.BBox.XMin, it.BBox.YMin, it.BBox.XMax, it.BBox.YMax},
		})
	}
	return out, nil
}

// TileDump reports what a theme's PMTiles archive holds for one point, zoom by
// zoom, or lists every tile at one zoom when Scan is set.
func (s *Service) TileDump(ctx context.Context, req api.TileRequest) (api.TileResult, error) {
	_ = ctx
	theme := req.Theme
	if theme == "" {
		theme = "divisions"
	}
	url, err := s.Cat.ThemeArchive(theme)
	if err != nil {
		return api.TileResult{}, err
	}
	f := s.Fetch
	if s.ArchiveFetch != nil {
		f = s.ArchiveFetch
	}
	at, size, err := f.Reader(url)
	if err != nil {
		return api.TileResult{}, err
	}
	a, err := pmtiles.Open(at, size)
	if err != nil {
		return api.TileResult{}, err
	}
	out := api.TileResult{
		Theme: theme, URL: url, SizeBytes: size,
		MinZoom: int(a.H.MinZoom), MaxZoom: int(a.H.MaxZoom),
		TileType: int(a.H.TileType), TileCompression: int(a.H.TileCompression),
		Bounds: []float64{a.H.MinLon, a.H.MinLat, a.H.MaxLon, a.H.MaxLat},
	}

	if req.Scan > 0 {
		z := uint32(req.Scan)
		if int(z) > int(a.H.MaxZoom) {
			return api.TileResult{}, fmt.Errorf("zoom %d is past the archive's max zoom %d", z, a.H.MaxZoom)
		}
		n := uint32(1) << z
		for x := uint32(0); x < n; x++ {
			for y := uint32(0); y < n; y++ {
				raw, err := a.Tile(z, x, y)
				if err != nil || raw == nil {
					continue
				}
				layers, _ := mvt.Unmarshal(raw)
				row := api.TileScanRow{Zoom: int(z), X: int(x), Y: int(y), TileID: pmtiles.TileID(z, x, y)}
				for _, l := range layers {
					for _, ft := range l.Features {
						if v, ok := l.Prop(ft, "@name"); ok && len(row.Names) < 2 {
							row.Names = append(row.Names, v)
						}
					}
				}
				out.ScanTiles = append(out.ScanTiles, row)
			}
		}
		return out, nil
	}

	maxZoom := req.MaxZoom
	if maxZoom <= 0 {
		maxZoom = 13
	}
	for z := uint32(a.H.MinZoom); z <= uint32(a.H.MaxZoom) && int(z) <= maxZoom; z++ {
		x, y := pmtiles.ZXYFor(req.Lon, req.Lat, z)
		zoom := api.TileZoom{Zoom: int(z), X: int(x), Y: int(y), TileID: pmtiles.TileID(z, x, y)}
		raw, err := a.Tile(z, x, y)
		if err != nil {
			zoom.Error = err.Error()
			out.Zooms = append(out.Zooms, zoom)
			continue
		}
		if raw == nil {
			zoom.Empty = true
			out.Zooms = append(out.Zooms, zoom)
			continue
		}
		zoom.Bytes = len(raw)
		layers, derr := mvt.Unmarshal(raw)
		if derr != nil {
			zoom.Error = "decode: " + derr.Error()
			out.Zooms = append(out.Zooms, zoom)
			continue
		}
		if req.At != nil {
			feats, ferr := DecodeTilePolygons(raw, z, x, y)
			if ferr != nil {
				zoom.Error = "decode: " + ferr.Error()
				out.Zooms = append(out.Zooms, zoom)
				continue
			}
			for i, ft := range feats {
				if i >= 20 {
					zoom.FeaturesTruncated = true
					break
				}
				b := ft.Shape[0].BBox()
				zoom.Features = append(zoom.Features, api.TileFeature{
					Name: ft.Name, Subtype: ft.Props["subtype"],
					BBox:     []float64{b.XMin, b.YMin, b.XMax, b.YMax},
					Polygons: len(ft.Shape),
					Contains: ft.Shape.Contains(req.At.Lon, req.At.Lat),
				})
			}
		}
		for _, l := range layers {
			tl := api.TileLayer{Name: l.Name, Extent: int(l.Extent), Features: len(l.Features)}
			if req.Props || req.Names {
				tl.Keys = l.Keys
			}
			if req.Names {
				for _, ft := range l.Features {
					v, _ := l.Prop(ft, "@name")
					if v == "" {
						v, _ = l.Prop(ft, "name")
					}
					if len(tl.Names) >= 12 {
						tl.NamesTruncated = true
						break
					}
					tl.Names = append(tl.Names, v)
				}
			}
			if req.Props && len(l.Features) > 0 {
				f0 := l.Features[0]
				tl.Sample = map[string]string{}
				for i := 0; i+1 < len(f0.Tags); i += 2 {
					ki, vi := int(f0.Tags[i]), int(f0.Tags[i+1])
					if ki >= len(l.Keys) || vi >= len(l.Values) {
						continue
					}
					v := l.Values[vi]
					vs := v.S
					if v.Kind != 's' {
						vs = fmt.Sprint(v.I, v.F, v.B)
					}
					if len(vs) > 60 && !req.Full {
						vs = vs[:60] + "…"
					}
					tl.Sample[l.Keys[ki]] = vs
				}
			}
			zoom.Layers = append(zoom.Layers, tl)
		}
		out.Zooms = append(out.Zooms, zoom)
	}
	return out, nil
}

// WarmRegion pulls a region's tiles and row groups down so it works offline.
func (s *Service) WarmRegion(ctx context.Context, req api.WarmRequest) (api.WarmResult, error) {
	rect, err := rectFor(req.BBox, req.Point, req.RadiusM, 5000)
	if err != nil {
		return api.WarmResult{}, err
	}
	divisions, places, addresses := req.Divisions, req.Places, req.Addresses
	if !divisions && !places && !addresses {
		divisions, places, addresses = true, true, true
	}
	st, err := s.Warm(ctx, WarmOptions{
		Rect: rect, Divisions: divisions, Places: places, Addresses: addresses,
		MaxRowGroups: req.MaxRowGroups,
	})
	if err != nil {
		return api.WarmResult{}, err
	}
	out := api.WarmResult{
		Region:    rectSlice(rect),
		Divisions: st.Divisions, Places: st.Places, Addresses: st.Addresses,
		Bytes: st.Bytes, ElapsedMS: st.Elapsed.Milliseconds(),
	}
	if s.BlockDir != "" {
		out.Note = "queries in this region now read no network; trim with prune (block cache " + s.BlockDir + ")"
	} else {
		out.Note = "queries in this region now read no network"
	}
	return out, nil
}

// PruneCache trims the on-disk block cache: other releases first, then the
// oldest blocks over the size cap.
func (s *Service) PruneCache(ctx context.Context, req api.PruneRequest) (api.PruneResult, error) {
	_ = ctx
	dir := s.BlockDir
	if dir == "" {
		return api.PruneResult{}, fmt.Errorf("no block cache directory is configured")
	}
	keep := req.Release
	if keep == "" && !req.AllReleases {
		rel, err := s.Cat.Latest()
		if err != nil {
			return api.PruneResult{}, fmt.Errorf("cannot resolve the current release (pass release or all_releases): %w", err)
		}
		keep = rel
	}
	st, err := overture.Reap(overture.ReapOptions{
		Dir: dir, MaxBytes: req.MaxMB << 20, KeepRelease: keep, DryRun: req.DryRun,
	})
	if err != nil {
		return api.PruneResult{}, err
	}
	return api.PruneResult{
		Dirs: st.Dirs, Files: st.Files, Removed: st.Removed, RemovedDirs: st.RemovedDirs,
		BeforeBytes: st.BeforeBytes, AfterBytes: st.AfterBytes, Freed: st.Freed,
		KeptRelease: keep, DryRun: req.DryRun,
	}, nil
}

// BuildIndex builds the division name index that geocode reads.
func (s *Service) BuildIndex(ctx context.Context, req api.IndexRequest) (api.IndexResult, error) {
	_ = ctx
	if s.IndexDir == "" {
		return api.IndexResult{}, fmt.Errorf("no index directory is configured")
	}
	rel := req.Release
	if rel == "" {
		var err error
		if rel, err = s.Cat.Latest(); err != nil {
			return api.IndexResult{}, err
		}
	}
	langs := req.Languages
	if len(langs) == 0 {
		langs = []string{"en"}
	}
	path := IndexPath(s.IndexDir, rel)
	t0 := time.Now()
	n, err := s.BuildNameIndex(path, rel, langs, func(done, total int) {
		if s.Debug != nil && (done%16 == 0 || done == total) {
			s.Debug("index %d/%d row groups, %s", done, total, time.Since(t0).Round(time.Second))
		}
	})
	if err != nil {
		return api.IndexResult{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return api.IndexResult{}, err
	}
	return api.IndexResult{
		Release: rel, Path: path, Entries: n, SizeBytes: st.Size(),
		Languages: langs, ElapsedMS: time.Since(t0).Milliseconds(),
	}, nil
}

// Bench times one point-radius place query end to end, cold then warm, so a
// caller can see what a fix costs before asking for a real answer.
func (s *Service) Bench(ctx context.Context, req api.BenchRequest) (api.BenchResult, error) {
	_ = ctx
	radius := req.RadiusM
	if radius <= 0 {
		radius = 500
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 8
	}
	maxRG := req.MaxRowGroups
	if maxRG <= 0 {
		maxRG = 12
	}
	rel, err := s.Cat.Latest()
	if err != nil {
		return api.BenchResult{}, err
	}
	items, err := s.Cat.Items("places", "place")
	if err != nil {
		return api.BenchResult{}, err
	}
	rect := geo.Around(req.Point.Lon, req.Point.Lat, radius)
	var files []overture.Item
	for _, it := range items {
		if it.BBox.Intersects(rect) {
			files = append(files, it)
		}
	}
	if len(files) == 0 {
		return api.BenchResult{}, fmt.Errorf("no place file covers that point")
	}
	out := api.BenchResult{
		Release: rel, Region: rectSlice(rect),
		Parts: len(files), PartsUsed: len(files),
	}
	used := files
	if len(used) > 1 {
		used = used[:1] // one part is enough for the spike
		out.PartsUsed = 1
	}

	var found []api.BenchItem
	for pass := 1; pass <= 2; pass++ {
		label := "cold"
		if pass == 2 {
			label = "warm"
		}
		found = found[:0]
		for _, it := range used {
			s.Fetch.ResetStats()
			t0 := time.Now()
			at, size, err := s.Fetch.Reader(it.URL)
			if err != nil {
				return api.BenchResult{}, err
			}
			d, err := overture.OpenDataset(at, size, it)
			if err != nil {
				return api.BenchResult{}, err
			}
			openMS := time.Since(t0)
			openStats := s.Fetch.Stats()

			s.Fetch.ResetStats()
			tRead := time.Now()
			sel := d.Select(rect, maxRG)
			if len(sel) == 0 {
				return api.BenchResult{}, fmt.Errorf("no row group covers the query in %s", it.ID)
			}
			proj, err := d.Project("id", "names.primary", "basic_category", "taxonomy.primary",
				"geometry", "bbox.xmin", "bbox.ymin", "bbox.xmax", "bbox.ymax")
			if err != nil {
				return api.BenchResult{}, err
			}
			idx := map[string]int{}
			for i, p := range proj.Paths {
				idx[p] = i
			}
			var rowsScanned int64
			matches := 0
			for _, i := range sel {
				rg := d.RowGroup(i)
				err := overture.Scan(rg, proj, func(v []parquet.Value) {
					rowsScanned++
					plon, plat, ok := geo.ParseWKBPoint(v[idx["geometry"]].ByteArray())
					if !ok {
						return
					}
					if !rect.Contains(plon, plat) {
						return
					}
					dist := geo.DistanceM(req.Point.Lon, req.Point.Lat, plon, plat)
					if dist > radius {
						return
					}
					p := api.BenchItem{
						ID:       v[idx["id"]].String(),
						Name:     v[idx["names.primary"]].String(),
						Category: v[idx["basic_category"]].String(),
						Primary:  v[idx["taxonomy.primary"]].String(),
						Lon:      plon, Lat: plat, DistanceM: dist,
					}
					if req.Category != "" && !strings.EqualFold(p.Category, req.Category) &&
						!strings.EqualFold(p.Primary, req.Category) {
						return
					}
					matches++
					found = append(found, p)
				})
				if err != nil {
					return api.BenchResult{}, err
				}
			}
			readMS := time.Since(tRead)
			readStats := s.Fetch.Stats()
			out.Passes = append(out.Passes, api.BenchPass{
				Label: label, File: it.ID, SizeBytes: size, Rows: d.NumRows(),
				RowGroups: len(d.RGs), RowGroupsUsed: len(sel), RowsScanned: rowsScanned,
				Matches: matches,
				OpenMS:  float64(openMS.Microseconds()) / 1000,
				ReadMS:  float64(readMS.Microseconds()) / 1000,
				TotalMS: float64((openMS + readMS).Microseconds()) / 1000,
				Gets:    int(openStats.Gets + readStats.Gets),
				Bytes:   openStats.Bytes + readStats.Bytes,
			})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].DistanceM < found[j].DistanceM })
	if len(found) > limit {
		found = found[:limit]
	}
	out.Items = found
	return out, nil
}

// Health reports the release the server tracks and the directories and budgets
// it works within.
func (s *Service) Health(ctx context.Context, req api.HealthRequest) (api.HealthResult, error) {
	_ = ctx
	out := api.HealthResult{
		Status: "ok", Version: api.Version,
		IndexDir: s.IndexDir, BlockDir: s.BlockDir,
		ByteBudgetMB: s.ByteBudget >> 20, MaxRowGroups: s.MaxRowGroups,
	}
	if s.Cat != nil {
		out.CacheDir = s.Cat.CacheDir
		if rel, err := s.Cat.Latest(); err == nil {
			out.Release = rel
		} else {
			out.Status = "degraded"
		}
	}
	if s.IndexDir != "" {
		if out.Release != "" {
			out.IndexPath = IndexPath(s.IndexDir, out.Release)
			if st, err := os.Stat(out.IndexPath); err == nil {
				out.IndexBuilt = true
				out.IndexBytes = st.Size()
			}
		} else if m, _ := filepath.Glob(filepath.Join(s.IndexDir, "index", "divisions-*.idx")); len(m) > 0 {
			out.IndexPath = m[0]
			if st, err := os.Stat(m[0]); err == nil {
				out.IndexBuilt = true
				out.IndexBytes = st.Size()
			}
		}
	}
	return out, nil
}
