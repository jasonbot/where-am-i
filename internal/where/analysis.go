package where

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jscheier/where-am-i/internal/api"
	"github.com/jscheier/where-am-i/internal/geom"
)

// GeometryOp runs one analytical operation on GeoJSON input: buffer (metres),
// intersect, union, difference, simplify, plus measurements of any geometry.
func (s *Service) GeometryOp(ctx context.Context, req api.GeometryRequest) (api.GeometryResult, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if len(req.A) == 0 {
		return api.GeometryResult{}, fmt.Errorf("where: geometry needs A")
	}
	a, err := geom.ParseGeoJSON(req.A)
	if err != nil {
		return api.GeometryResult{}, err
	}
	var out geom.Geometry = a
	switch op {
	case "", "measure", "area":
		// measurement only
	case "buffer":
		if req.Meters <= 0 {
			return api.GeometryResult{}, fmt.Errorf("where: buffer needs meters > 0")
		}
		out, err = geom.Buffer(a, req.Meters)
	case "simplify":
		out, err = geom.Simplify(a, req.Meters)
	case "intersect", "intersection", "clip":
		b, err2 := second(req.B)
		if err2 != nil {
			return api.GeometryResult{}, err2
		}
		out, err = geom.Intersection(a, b)
	case "union":
		b, err2 := second(req.B)
		if err2 != nil {
			return api.GeometryResult{}, err2
		}
		out, err = geom.Union(a, b)
	case "difference", "erase":
		b, err2 := second(req.B)
		if err2 != nil {
			return api.GeometryResult{}, err2
		}
		out, err = geom.Difference(a, b)
	default:
		return api.GeometryResult{}, fmt.Errorf("where: unknown op %q (buffer, intersect, union, difference, simplify, measure)", req.Op)
	}
	if err != nil {
		return api.GeometryResult{}, err
	}

	res := api.GeometryResult{Op: op, Empty: geom.IsEmpty(out)}
	res.AreaM2 = geom.AreaM2(out)
	res.LengthM = geom.LengthM(out)
	minLon, minLat, maxLon, maxLat := geom.Envelope(out)
	res.BBox = []float64{minLon, minLat, maxLon, maxLat}
	if !res.Empty {
		raw, err := geom.MarshalGeoJSON(out)
		if err != nil {
			return api.GeometryResult{}, err
		}
		res.GeoJSON = string(raw)
	}
	s.debugf("geometry %s: %.0f m2, %.0f m", op, res.AreaM2, res.LengthM)
	return res, nil
}

func second(b json.RawMessage) (geom.Geometry, error) {
	if len(b) == 0 {
		return geom.Geometry{}, fmt.Errorf("where: this op needs B (a second GeoJSON geometry)")
	}
	return geom.ParseGeoJSON(b)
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
	shape, err := shapeOf(req.Point, req.RadiusM, req.Polygon)
	if err != nil {
		return api.StatsResult{}, err
	}
	// A histogram is only meaningful if it is not silently capped at the POI
	// endpoint's default page size.
	limit := req.Limit
	if limit <= 0 {
		limit = 5000
	}
	res, err := s.POI(ctx, api.POIRequest{
		Point: req.Point, RadiusM: req.RadiusM, Polygon: req.Polygon,
		Categories: req.Categories, Name: req.Name, OpenOnly: req.OpenOnly,
		Limit: limit, MinConfidence: req.MinConfidence,
	})
	if err != nil {
		return api.StatsResult{}, err
	}

	out := api.StatsResult{Release: res.Release, Count: res.Count, Truncated: res.Truncated}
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
