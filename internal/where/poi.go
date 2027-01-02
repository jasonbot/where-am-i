package where

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/codes"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/taxonomy"
	"github.com/parquet-go/parquet-go"
)

// placesLeaves are the columns a POI query reads. Repeated leaves are listed
// separately because parquet hands them back one value per list element.
var placesLeaves = []string{
	"id", "names.primary", "basic_category", "taxonomy.primary",
	"operating_status", "confidence", "geometry",
	"bbox.xmin", "bbox.ymin", "bbox.xmax", "bbox.ymax",
}

var placesMulti = []string{"taxonomy.hierarchy.list.element"}

// placesDetail are the contact columns, which are expensive: they roughly
// triple the bytes read, so only fetch them when the caller wants them.
var placesDetail = []string{
	"websites.list.element",
	"phones.list.element",
	"addresses.list.element.freeform",
}

// Area is the region a POI query searches: a circle around a point, or a
// polygon. Exactly one of the two is set.
type Area struct {
	Center  *api.Point
	RadiusM float64
	Polygon geo.Multi // empty when searching a circle
}

// BBox is the bounding box to prune row groups with.
func (a Area) BBox() geo.Rect {
	if len(a.Polygon) > 0 {
		return a.Polygon.BBox()
	}
	return geo.Around(a.Center.Lon, a.Center.Lat, a.RadiusM)
}

// Contains reports whether a point is inside the search area.
func (a Area) Contains(lon, lat float64) (bool, float64) {
	if len(a.Polygon) > 0 {
		return a.Polygon.Contains(lon, lat), 0
	}
	d := geo.DistanceM(a.Center.Lon, a.Center.Lat, lon, lat)
	return d <= a.RadiusM, d
}

// POI searches places by radius or polygon, filtered by category.
func (s *Service) POI(ctx context.Context, req api.POIRequest) (api.POIResult, error) {
	note, err := s.resolveArea(ctx, &req)
	if err != nil {
		return api.POIResult{}, err
	}
	area, err := ParseArea(req)
	if err != nil {
		return api.POIResult{}, err
	}
	rel, err := s.Cat.Latest()
	if err != nil {
		return api.POIResult{}, err
	}
	items, err := s.Cat.Items("places", "place")
	if err != nil {
		return api.POIResult{}, err
	}
	rect := area.BBox()
	var hits []api.POIHit
	var truncated bool
	budget := s.budget()

	for _, it := range items {
		if !it.BBox.Intersects(rect) {
			continue
		}
		at, size, err := s.Fetch.Reader(it.URL)
		if err != nil {
			return api.POIResult{}, err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return api.POIResult{}, err
		}
		proj, err := d.Project(placesLeaves...)
		if err != nil {
			return api.POIResult{}, err
		}
		if err := proj.AddMulti(d, placesMulti...); err != nil {
			return api.POIResult{}, err
		}
		if req.Detail {
			if err := proj.AddMulti(d, placesDetail...); err != nil {
				return api.POIResult{}, err
			}
		}
		sel := d.Select(rect, s.maxRG())
		s.debugf("poi: %s %d/%d row groups", clip(it.ID, 8), len(sel), len(d.RGs))
		if len(sel) < len(d.Select(rect, 0)) {
			truncated = true
		}
		if len(sel) == 0 {
			continue
		}

		idx := map[string]int{}
		for i, p := range proj.Paths {
			idx[p] = i
		}
		hidx := proj.MultiIndex("taxonomy.hierarchy.list.element")
		widx := proj.MultiIndex("websites.list.element")
		pidx := proj.MultiIndex("phones.list.element")
		aidx := proj.MultiIndex("addresses.list.element.freeform")

		for _, rgIdx := range sel {
			if budget.over() {
				truncated = true
				break
			}
			err := overture.ScanMulti(d.RowGroup(rgIdx), proj, func(v []parquet.Value, reps [][]parquet.Value) {
				lon, lat, ok := geo.ParseWKBPoint(v[idx["geometry"]].ByteArray())
				if !ok {
					return
				}
				in, dist := area.Contains(lon, lat)
				if !in {
					return
				}
				primary := str(v[idx["taxonomy.primary"]])
				basic := str(v[idx["basic_category"]])
				var hierarchy []string
				for _, hv := range reps[hidx] {
					hierarchy = append(hierarchy, hv.String())
				}
				if !matchesCategory(req.Categories, basic, primary, hierarchy) {
					return
				}
				if req.Name != "" && !strings.Contains(normalizeName(str(v[idx["names.primary"]])), normalizeName(req.Name)) {
					return
				}
				status := str(v[idx["operating_status"]])
				if req.OpenOnly && status != "" && status != "open" {
					return
				}
				conf := v[idx["confidence"]].Double()
				if req.MinConfidence > 0 && conf < req.MinConfidence {
					return
				}
				name := str(v[idx["names.primary"]])
				gers := str(v[idx["id"]])
				hit := api.POIHit{
					Handle:          Handle("place", gers, lon, lat),
					Name:            name,
					PrimaryCategory: primary,
					Categories:      append([]string{basic}, hierarchy...),
					Point:           api.Point{Lon: lon, Lat: lat},
					DistanceM:       round1(dist),
					Confidence:      conf,
					OperatingStatus: status,
					GERS:            gers,
				}
				hit.Website = firstRep(reps, widx)
				hit.Phone = firstRep(reps, pidx)
				hit.Address = firstRep(reps, aidx)
				hits = append(hits, hit)
			})
			if err != nil {
				return api.POIResult{}, err
			}
		}
	}

	// Nearest first when we have a centre; otherwise the most confident first.
	if area.Center != nil {
		sort.Slice(hits, func(i, j int) bool { return hits[i].DistanceM < hits[j].DistanceM })
	} else {
		sort.Slice(hits, func(i, j int) bool { return hits[i].Confidence > hits[j].Confidence })
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 25
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	res := api.POIResult{Count: len(hits), Release: rel, Items: hits, Truncated: truncated, Note: note}
	// Nothing found and the category was not a category: say which, so a typo
	// does not read as "no places here".
	if len(hits) == 0 {
		res.UnknownCategories, res.DidYouMean = s.categoryHint(ctx, req.Categories)
	}
	return res, nil
}

// resolveArea fills in a point for requests that name where they mean instead of
// giving coordinates, and returns a line saying what it resolved to.
//
// Two well-known classes need this: an airport code (Overture places do not
// carry codes, so the point comes from the cached code table) and a division
// name (from the name index, biggest population first, so "Oakland" is the one
// in California).
func (s *Service) resolveArea(ctx context.Context, req *api.POIRequest) (string, error) {
	if req.Point != nil || len(req.Polygon) > 0 {
		return "", nil
	}
	if code := strings.TrimSpace(req.Code); code != "" {
		tab, err := s.codes(ctx)
		if err != nil {
			return "", err
		}
		a, ok := tab.Lookup(code)
		if !ok {
			return "", fmt.Errorf("%w: unknown airport code %q", api.ErrNotFound, code)
		}
		if req.RadiusM <= 0 {
			req.RadiusM = 5000
		}
		req.Point = &api.Point{Lon: a.Lon, Lat: a.Lat}
		note := fmt.Sprintf("%s is %s (%.4f,%.4f)", strings.ToUpper(code), a.Name, a.Lat, a.Lon)
		return note, nil
	}
	if near := strings.TrimSpace(req.Near); near != "" {
		idx, err := s.nameIndex()
		if err != nil {
			return "", fmt.Errorf("near %q: %w", near, err)
		}
		hits := idx.Lookup(near, 1)
		if len(hits) == 0 {
			return "", fmt.Errorf("%w: no place named %q", api.ErrNotFound, near)
		}
		e := hits[0]
		if req.RadiusM <= 0 {
			req.RadiusM = 10000
		}
		req.Point = &api.Point{Lon: e.lon, Lat: e.lat}
		note := fmt.Sprintf("%q is %s, %s (%.4f,%.4f)", near, idx.Name(e), idx.Country(e), e.lat, e.lon)
		return note, nil
	}
	return "", nil
}

// codes returns the airport code table, loading it once.
func (s *Service) codes(ctx context.Context) (*codes.Table, error) {
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	if s.codeTab != nil {
		return s.codeTab, nil
	}
	tab, err := codes.Cache{Dir: s.TaxDir, URL: s.CodeURL}.Load(ctx)
	if err != nil {
		return nil, err
	}
	s.debugf("codes: %d airport codes", tab.Len())
	s.codeTab = tab
	return tab, nil
}

// ParseArea turns a request into a search area, accepting either a point with a
// radius or a GeoJSON polygon.
func ParseArea(req api.POIRequest) (Area, error) {
	if len(req.Polygon) > 0 {
		shape, err := ParseGeoJSONPolygons(req.Polygon)
		if err != nil {
			return Area{}, err
		}
		return Area{Polygon: shape}, nil
	}
	if req.Point == nil {
		return Area{}, fmt.Errorf("where: poi needs a point or a polygon")
	}
	r := req.RadiusM
	if r <= 0 {
		r = 250
	}
	if r > 50000 {
		return Area{}, fmt.Errorf("where: radius %.0f m is larger than the 50 km limit", r)
	}
	return Area{Center: req.Point, RadiusM: r}, nil
}

// ParseGeoJSONPolygons decodes a GeoJSON Polygon or MultiPolygon into the
// lon/lat multi-polygon the point-in-polygon test wants. The test is topological,
// not metric — inside or outside does not need a plane — so lon/lat degrees serve
// it as they are.
func ParseGeoJSONPolygons(raw []byte) (geo.Multi, error) {
	var fc struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
	}
	if err := json.Unmarshal(raw, &fc); err != nil {
		return nil, fmt.Errorf("where: polygon: %w", err)
	}
	var out geo.Multi
	toRing := func(r [][2]float64) []geo.XY {
		pts := make([]geo.XY, len(r))
		for i, p := range r {
			pts[i] = geo.XY{X: p[0], Y: p[1]}
		}
		return pts
	}
	poly := func(rings [][][2]float64) (geo.Poly, bool) {
		if len(rings) == 0 || len(rings[0]) < 3 {
			return geo.Poly{}, false
		}
		var holes [][]geo.XY
		for _, h := range rings[1:] {
			if len(h) >= 3 {
				holes = append(holes, toRing(h))
			}
		}
		return geo.NewPoly(toRing(rings[0]), holes), true
	}
	switch fc.Type {
	case "Polygon":
		var rings [][][2]float64
		if err := json.Unmarshal(fc.Coordinates, &rings); err != nil {
			return nil, fmt.Errorf("where: polygon coordinates: %w", err)
		}
		if p, ok := poly(rings); ok {
			out = append(out, p)
		}
	case "MultiPolygon":
		var polys [][][][2]float64
		if err := json.Unmarshal(fc.Coordinates, &polys); err != nil {
			return nil, fmt.Errorf("where: multipolygon coordinates: %w", err)
		}
		for _, rings := range polys {
			if p, ok := poly(rings); ok {
				out = append(out, p)
			}
		}
	default:
		return nil, fmt.Errorf("where: polygon must be a GeoJSON Polygon or MultiPolygon, got %q", fc.Type)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("where: polygon is empty")
	}
	return out, nil
}

// firstRep returns the first value of a repeated column, or "" when the column
// was not projected or the list is empty.
func firstRep(reps [][]parquet.Value, idx int) string {
	if idx < 0 || idx >= len(reps) || len(reps[idx]) == 0 {
		return ""
	}
	return reps[idx][0].String()
}

// matchesCategory reports whether a place matches the requested categories.
// A request matches the basic category, the primary category, or any level of
// the taxonomy hierarchy, so "restaurant" finds a "casual_eatery". A term with a
// '*' is a wildcard, as it is in category search: "*bar" finds dive_bar.
func matchesCategory(want []string, basic, primary string, hierarchy []string) bool {
	if len(want) == 0 {
		return true
	}
	for _, w := range want {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		if taxonomy.Match(w, basic) || taxonomy.Match(w, primary) {
			return true
		}
		for _, h := range hierarchy {
			if taxonomy.Match(w, h) {
				return true
			}
		}
	}
	return false
}
