package where

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/geom"
)

// shape resolves one side of a geometry request: an inline GeoJSON geometry, a
// geo_* reference to an earlier result, or an Overture division id plus a hint
// point. It returns the geometry and where it came from.
func (s *Service) shape(inline json.RawMessage, ref, kind, id string, lon, lat *float64) (geom.Geometry, string, error) {
	switch {
	case ref != "":
		text, err := s.loadShape(ref)
		if err != nil {
			return geom.Geometry{}, "", err
		}
		g, err := geom.ParseGeoJSON([]byte(text))
		return g, "ref", err
	case id != "":
		if lon == nil || lat == nil {
			return geom.Geometry{}, "", fmt.Errorf("where: an id needs hint_lat and hint_lon (the point the search returned)")
		}
		text, err := s.FeatureShape(kind, id, *lon, *lat)
		if err != nil {
			return geom.Geometry{}, "", err
		}
		g, err := geom.ParseGeoJSON([]byte(text))
		return g, kind, err
	case len(inline) > 0:
		g, err := geom.ParseGeoJSON(inline)
		return g, "geojson", err
	}
	return geom.Geometry{}, "", fmt.Errorf("where: give inline GeoJSON, a ref, or a division_id")
}

// GeometryOp runs one analytical operation on GeoJSON input: buffer (metres),
// intersect, union, difference, simplify, plus measurements of any geometry.
func (s *Service) GeometryOp(ctx context.Context, req api.GeometryRequest) (api.GeometryResult, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	kind, id := featureOf(req)
	var hintLon, hintLat *float64
	hintLon, hintLat = req.HintLon, req.HintLat
	if req.Handle != "" {
		ph, err := ParseHandle(req.Handle)
		if err != nil {
			return api.GeometryResult{}, err
		}
		kind, id = ph.Kind, ph.ID
		if ph.HasHint {
			lon, lat := ph.Lon, ph.Lat
			hintLon, hintLat = &lon, &lat
		}
	}
	a, source, err := s.shape(req.A, req.ARef, kind, id, hintLon, hintLat)
	if err != nil {
		return api.GeometryResult{}, err
	}
	var out geom.Geometry = a
	var geodesicArea float64
	switch op {
	case "", "measure", "area":
		// measurement only
	case "buffer":
		if req.Meters <= 0 {
			return api.GeometryResult{}, fmt.Errorf("where: buffer needs meters > 0")
		}
		out, err = geom.BufferTol(a, req.Meters, req.ToleranceM)
	case "buffer_geodesic", "geodesic_buffer", "buffer_sphere":
		if req.Meters <= 0 {
			return api.GeometryResult{}, fmt.Errorf("where: a geodesic buffer needs meters > 0")
		}
		pt, ok := a.AsPoint()
		if !ok {
			return api.GeometryResult{}, fmt.Errorf("where: a geodesic buffer takes a point; buffering a shape on the ellipsoid is not implemented")
		}
		xy, _ := pt.XY()
		ring := geom.GeodesicPointBuffer(xy.X, xy.Y, req.Meters, req.ToleranceM)
		text := geodesicRingGeoJSON(ring)
		g, err2 := geom.ParseGeoJSON([]byte(text))
		if err2 != nil {
			return api.GeometryResult{}, err2
		}
		out = g
		geodesicArea = geom.SphericalPolygonArea(ring)
		op = "buffer_geodesic"
	case "simplify":
		out, err = geom.Simplify(a, req.Meters)
	case "intersect", "intersection", "clip", "union", "difference", "erase":
		b, _, err2 := s.shape(req.B, req.BRef, "", "", nil, nil)
		if err2 != nil {
			return api.GeometryResult{}, err2
		}
		switch op {
		case "intersect", "intersection", "clip":
			out, err = geom.Intersection(a, b)
		case "union":
			out, err = geom.Union(a, b)
		default:
			out, err = geom.Difference(a, b)
		}
	default:
		return api.GeometryResult{}, fmt.Errorf("where: unknown op %q (buffer, intersect, union, difference, simplify, measure)", req.Op)
	}
	if err != nil {
		return api.GeometryResult{}, err
	}

	res := api.GeometryResult{Op: op, Empty: geom.IsEmpty(out), Source: source}
	if geodesicArea > 0 {
		res.Geodesic = true
		res.AreaOnSphereM2 = geodesicArea
	}
	res.AreaM2 = geom.AreaM2(out)
	res.LengthM = geom.LengthM(out)
	res.Vertices = out.DumpCoordinates().Length()
	if op == "buffer" {
		radius := req.Meters
		if req.ToleranceM > 0 {
			res.ToleranceM = req.ToleranceM
		} else {
			res.ToleranceM = radius * geom.DefaultTolerance
		}
	}
	minLon, minLat, maxLon, maxLat := geom.Envelope(out)
	res.BBox = []float64{minLon, minLat, maxLon, maxLat}
	if !res.Empty {
		raw, err := geom.MarshalGeoJSON(out)
		if err != nil {
			return api.GeometryResult{}, err
		}
		res.GeoJSON = string(raw)
		if ref, err := s.saveShape(res.GeoJSON); err == nil {
			res.Ref = ref
		}
	}
	s.debugf("geometry %s: %.0f m2, %.0f m", op, res.AreaM2, res.LengthM)
	return res, nil
}

// featureOf picks the id (and its kind) a geometry request names.
func featureOf(req api.GeometryRequest) (kind, id string) {
	switch {
	case req.DivisionID != "":
		return "division", req.DivisionID
	case req.PlaceID != "":
		return "place", req.PlaceID
	case req.AddressID != "":
		return "address", req.AddressID
	}
	return "", ""
}

// statsShape resolves the area a stats request counts inside: a polygon, a ref,
// a division id, or a circle around a point.
func (s *Service) statsShape(req api.StatsRequest) (geom.Geometry, error) {
	if req.PolygonRef != "" || req.DivisionID != "" || req.PlaceID != "" {
		kind, id := "division", req.DivisionID
		if req.PlaceID != "" {
			kind, id = "place", req.PlaceID
		}
		g, _, err := s.shape(req.Polygon, req.PolygonRef, kind, id, lonOf(req.Point), latOf(req.Point))
		return g, err
	}
	return shapeOf(req.Point, req.RadiusM, req.Polygon)
}

func lonOf(p *api.Point) *float64 {
	if p == nil {
		return nil
	}
	return &p.Lon
}

func latOf(p *api.Point) *float64 {
	if p == nil {
		return nil
	}
	return &p.Lat
}

// geodesicRingGeoJSON renders a lon/lat ring as a GeoJSON Polygon.
func geodesicRingGeoJSON(ring [][2]float64) string {
	out := `{"type":"Polygon","coordinates":[[`
	for i, p := range ring {
		if i > 0 {
			out += ","
		}
		out += fmt.Sprintf("[%g,%g]", p[0], p[1])
	}
	return out + "]]}"
}

// shapeOf turns a stats request into the geometry the counts refer to: the
// polygon as given, or a circle around the point.
func shapeOf(p *api.Point, radius float64, polygon json.RawMessage) (geom.Geometry, error) {
	if len(polygon) > 0 {
		return geom.ParseGeoJSON(polygon)
	}
	if p == nil {
		return geom.Geometry{}, fmt.Errorf("where: stats needs a point with radius_m, or a polygon")
	}
	if radius <= 0 {
		radius = 250
	}
	pt, err := geom.ParseGeoJSON([]byte(fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, p.Lon, p.Lat)))
	if err != nil {
		return geom.Geometry{}, err
	}
	return geom.Buffer(pt, radius)
}

// PolygonStats counts POIs inside an area and reports density: the "how many
// coffee shops are in this polygon" question an agent asks of a map.
func (s *Service) PolygonStats(ctx context.Context, req api.StatsRequest) (api.StatsResult, error) {
	shape, err := s.statsShape(req)
	if err != nil {
		return api.StatsResult{}, err
	}
	// A histogram is only meaningful if it is not silently capped at the POI
	// endpoint's default page size.
	limit := req.Limit
	if limit <= 0 {
		limit = 5000
	}
	// Search the area as a polygon: the request may have named it by reference,
	// by division id or as a circle, and only the polygon form covers all three.
	areaJSON, err := geom.MarshalGeoJSON(shape)
	if err != nil {
		return api.StatsResult{}, err
	}
	res, err := s.POI(ctx, api.POIRequest{
		Polygon:    areaJSON,
		Categories: req.Categories, Name: req.Name, OpenOnly: req.OpenOnly,
		Limit: limit, MinConfidence: req.MinConfidence,
	})
	if err != nil {
		return api.StatsResult{}, err
	}

	out := api.StatsResult{Release: res.Release, Count: res.Count, Truncated: res.Truncated}
	if ref, err := s.saveShape(string(areaJSON)); err == nil {
		out.Ref = ref
	}
	if res.Count >= limit {
		out.Truncated = true
		out.Note = fmt.Sprintf("count capped at %d features", limit)
	}
	out.AreaKM2 = geom.AreaM2(shape) / 1e6
	if out.AreaKM2 > 0 {
		out.DensityPerKM2 = float64(res.Count) / out.AreaKM2
	}

	counts := map[string]int{}
	for _, item := range res.Items {
		counts[item.PrimaryCategory]++
	}
	for cat, n := range counts {
		out.ByCategory = append(out.ByCategory, api.CategoryCount{Category: cat, Count: n})
	}
	sort.Slice(out.ByCategory, func(i, j int) bool {
		if out.ByCategory[i].Count != out.ByCategory[j].Count {
			return out.ByCategory[i].Count > out.ByCategory[j].Count
		}
		return out.ByCategory[i].Category < out.ByCategory[j].Category
	})
	if len(res.Items) > 0 && len(res.Items) <= 50 {
		out.Items = res.Items
	}
	if len(out.Items) == 0 && res.Count > 0 && out.Note == "" {
		out.Note = "item list omitted above 50 results; the counts are complete"
	}
	return out, nil
}
