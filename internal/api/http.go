package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Handler serves the operations over REST. Every endpoint mirrors one MCP tool,
// so the two surfaces cannot drift.
//
// Endpoints that take a request struct accept it three ways: as query
// parameters over GET, as a JSON body over POST, and as the same JSON body over
// QUERY (RFC 9110's safe, idempotent method with a body), so a client that wants
// a structured request and a cacheable one can have both.
func Handler(svc Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/whoami", func(w http.ResponseWriter, r *http.Request) {
		p, ok := pointParam(w, r)
		if !ok {
			return
		}
		req := WhoAmIRequest{Point: p, Lang: r.URL.Query().Get("lang")}
		if v := r.URL.Query().Get("near_radius_m"); v != "" {
			req.NearRadiusM = atof(v)
		}
		res, err := svc.WhoAmI(r.Context(), req)
		respond(w, res, err)
	})
	mux.HandleFunc("GET /v1/poi", handlePOI(svc))
	mux.HandleFunc("POST /v1/poi", handlePOI(svc))
	mux.HandleFunc("QUERY /v1/poi", handlePOI(svc))
	mux.HandleFunc("GET /v1/categories", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := CategoryRequest{
			Query:   q.Get("q"),
			Parent:  q.Get("parent"),
			Basic:   q.Get("basic") == "true",
			Depth:   int(atof(q.Get("depth"))),
			Limit:   int(atof(q.Get("limit"))),
			Refresh: q.Get("refresh") == "true",
		}
		res, err := svc.Categories(r.Context(), req)
		respond(w, res, err)
	})
	mux.HandleFunc("GET /v1/categories/{name}", func(w http.ResponseWriter, r *http.Request) {
		res, err := svc.Categories(r.Context(), CategoryRequest{Name: r.PathValue("name")})
		respond(w, res, err)
	})
	mux.HandleFunc("GET /v1/reverse", func(w http.ResponseWriter, r *http.Request) {
		p, ok := pointParam(w, r)
		if !ok {
			return
		}
		req := ReverseRequest{Point: p}
		if v := r.URL.Query().Get("radius_m"); v != "" {
			req.RadiusM = atof(v)
		}
		if v := r.URL.Query().Get("limit"); v != "" {
			req.Limit = int(atof(v))
		}
		res, err := svc.Reverse(r.Context(), req)
		respond(w, res, err)
	})
	geometryBody := func(w http.ResponseWriter, r *http.Request) {
		var req GeometryRequest
		if !decodeBody(w, r, &req) {
			return
		}
		res, err := svc.GeometryOp(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/geometry", geometryBody)
	mux.HandleFunc("QUERY /v1/geometry", geometryBody)
	statsBody := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			StatsRequest
			pointAlias
		}
		if !decodeBody(w, r, &body) {
			return
		}
		req := body.StatsRequest
		body.pointAlias.apply(&req.Point)
		res, err := svc.PolygonStats(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/stats", statsBody)
	mux.HandleFunc("QUERY /v1/stats", statsBody)
	mux.HandleFunc("GET /v1/geocode", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := GeocodeRequest{Query: q.Get("q"), Limit: int(atof(q.Get("limit"))), Lang: q.Get("lang")}
		if q.Get("radius_m") != "" {
			req.Radius = atof(q.Get("radius_m"))
		}
		if q.Get("lat") != "" && q.Get("lon") != "" {
			req.Focus = &Point{Lon: atof(q.Get("lon")), Lat: atof(q.Get("lat"))}
		}
		res, err := svc.Geocode(r.Context(), req)
		respond(w, res, err)
	})
	routeBody := func(w http.ResponseWriter, r *http.Request) {
		var req RouteRequest
		if !decodeBody(w, r, &req) {
			return
		}
		res, err := svc.Route(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/route", routeBody)
	mux.HandleFunc("QUERY /v1/route", routeBody)
	mux.HandleFunc("GET /v1/route", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := RouteRequest{
			From:     Point{Lon: atof(q.Get("from_lon")), Lat: atof(q.Get("from_lat"))},
			To:       Point{Lon: atof(q.Get("to_lon")), Lat: atof(q.Get("to_lat"))},
			Mode:     q.Get("mode"),
			Workers:  int(atof(q.Get("workers"))),
			MaxLoads: int(atof(q.Get("max_loads"))),
			Weight:   q.Get("weight"),
			Start:    q.Get("start"),
		}
		if v := q.Get("bbox"); v != "" {
			for _, p := range splitComma(v) {
				req.BBox = append(req.BBox, atof(p))
			}
		}
		res, err := svc.Route(r.Context(), req)
		respond(w, res, err)
	})
	isochroneBody := func(w http.ResponseWriter, r *http.Request) {
		var req IsochroneRequest
		if !decodeBody(w, r, &req) {
			return
		}
		res, err := svc.Isochrone(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/isochrone", isochroneBody)
	mux.HandleFunc("QUERY /v1/isochrone", isochroneBody)
	mux.HandleFunc("GET /v1/isochrone", func(w http.ResponseWriter, r *http.Request) {
		p, ok := pointParam(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		req := IsochroneRequest{
			Point:   p,
			Minutes: atof(q.Get("minutes")),
			Seconds: atof(q.Get("seconds")),
			Mode:    q.Get("mode"),
			Workers: int(atof(q.Get("workers"))),
		}
		res, err := svc.Isochrone(r.Context(), req)
		respond(w, res, err)
	})

	// The verbs the CLI grew first. They are shaped the same way: the GET forms
	// take query parameters, the POST forms take the request struct as JSON.
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		res, err := svc.Health(r.Context(), HealthRequest{})
		respond(w, res, err)
	})
	mux.HandleFunc("GET /v1/info", handleInfo(svc))
	mux.HandleFunc("POST /v1/info", handleInfo(svc))
	mux.HandleFunc("QUERY /v1/info", handleInfo(svc))
	mux.HandleFunc("GET /v1/scan", handleScan(svc))
	mux.HandleFunc("POST /v1/scan", handleScan(svc))
	mux.HandleFunc("QUERY /v1/scan", handleScan(svc))
	mux.HandleFunc("GET /v1/tile", handleTile(svc))
	mux.HandleFunc("POST /v1/tile", handleTile(svc))
	mux.HandleFunc("QUERY /v1/tile", handleTile(svc))
	warmBody := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			WarmRequest
			pointAlias
		}
		if !decodeBody(w, r, &body) {
			return
		}
		req := body.WarmRequest
		body.pointAlias.apply(&req.Point)
		res, err := svc.WarmRegion(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/warm", warmBody)
	mux.HandleFunc("QUERY /v1/warm", warmBody)
	pruneBody := func(w http.ResponseWriter, r *http.Request) {
		var req PruneRequest
		if !decodeBody(w, r, &req) {
			return
		}
		res, err := svc.PruneCache(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/prune", pruneBody)
	mux.HandleFunc("QUERY /v1/prune", pruneBody)
	indexBody := func(w http.ResponseWriter, r *http.Request) {
		var req IndexRequest
		if !decodeBody(w, r, &req) {
			return
		}
		res, err := svc.BuildIndex(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/index", indexBody)
	mux.HandleFunc("QUERY /v1/index", indexBody)
	mux.HandleFunc("GET /v1/bench", handleBench(svc))
	mux.HandleFunc("POST /v1/bench", handleBench(svc))
	mux.HandleFunc("QUERY /v1/bench", handleBench(svc))
	registerTransit(mux, svc)
	return mux
}

func handleInfo(svc Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req ThemeInfoRequest
		if hasBody(r) {
			if !decodeBody(w, r, &req) {
				return
			}
		} else {
			req.Theme = r.URL.Query().Get("theme")
			req.Type = r.URL.Query().Get("type")
		}
		res, err := svc.ThemeInfo(r.Context(), req)
		respond(w, res, err)
	}
}

// pointAlias lets the POST forms take a flat lat/lon the way the MCP tools do,
// as well as the nested point the request struct documents. Without it a client
// that sends lat/lon would sweep around 0,0 instead.
type pointAlias struct {
	Lat *float64 `json:"lat,omitempty"`
	Lon *float64 `json:"lon,omitempty"`
}

func (p pointAlias) apply(dst **Point) {
	if *dst == nil && p.Lat != nil && p.Lon != nil {
		*dst = &Point{Lon: *p.Lon, Lat: *p.Lat}
	}
}

func handleScan(svc Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req ScanRequest
		if hasBody(r) {
			var body struct {
				ScanRequest
				pointAlias
			}
			if !decodeBody(w, r, &body) {
				return
			}
			req = body.ScanRequest
			body.pointAlias.apply(&req.Point)
		} else {
			q := r.URL.Query()
			req.Theme, req.Type = q.Get("theme"), q.Get("type")
			req.Names = splitList(q.Get("names"))
			req.Categories = splitComma(q.Get("categories"))
			req.BBox = bboxParam(q.Get("bbox"))
			req.Point = pointOrNil(q)
			req.RadiusM = atof(q.Get("radius_m"))
			req.Workers = int(atof(q.Get("workers")))
			req.Limit = int(atof(q.Get("limit")))
		}
		res, err := svc.ScanRegion(r.Context(), req)
		respond(w, res, err)
	}
}

func handleTile(svc Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req TileRequest
		if hasBody(r) {
			if !decodeBody(w, r, &req) {
				return
			}
		} else {
			q := r.URL.Query()
			req.Theme = q.Get("theme")
			req.Lon, req.Lat = atof(q.Get("lon")), atof(q.Get("lat"))
			req.Scan = int(atof(q.Get("scan")))
			req.MaxZoom = int(atof(q.Get("max_zoom")))
			req.Props = q.Get("props") == "true"
			req.Names = q.Get("names") == "true"
			req.Full = q.Get("full") == "true"
			if q.Get("at_lat") != "" && q.Get("at_lon") != "" {
				req.At = &Point{Lon: atof(q.Get("at_lon")), Lat: atof(q.Get("at_lat"))}
			}
		}
		res, err := svc.TileDump(r.Context(), req)
		respond(w, res, err)
	}
}

func handleBench(svc Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req BenchRequest
		if hasBody(r) {
			var body struct {
				BenchRequest
				pointAlias
			}
			if !decodeBody(w, r, &body) {
				return
			}
			req = body.BenchRequest
			if req.Point.Lat == 0 && req.Point.Lon == 0 && body.Lat != nil && body.Lon != nil {
				req.Point = Point{Lon: *body.Lon, Lat: *body.Lat}
			}
		} else {
			q := r.URL.Query()
			p := pointOrNil(q)
			if p == nil {
				writeError(w, http.StatusBadRequest, "lat and lon are required")
				return
			}
			req.Point = *p
			req.RadiusM = atof(q.Get("radius_m"))
			req.Category = q.Get("category")
			req.Limit = int(atof(q.Get("limit")))
			req.MaxRowGroups = int(atof(q.Get("max_rg")))
		}
		res, err := svc.Bench(r.Context(), req)
		respond(w, res, err)
	}
}

// methodQuery is the HTTP QUERY method: safe and idempotent like GET, but with
// a request body, which is what the structured requests here want. net/http has
// no constant for it, and ServeMux takes any method token in a pattern.
const methodQuery = "QUERY"

// hasBody reports whether this request carries the JSON request struct, as
// opposed to the query parameters of the GET form.
func hasBody(r *http.Request) bool {
	return r.Method == http.MethodPost || r.Method == methodQuery
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("bad JSON body: %v", err))
		return false
	}
	return true
}

// pointOrNil reads lat and lon, or nothing at all when either is missing.
func pointOrNil(q map[string][]string) *Point {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if get("lat") == "" || get("lon") == "" {
		return nil
	}
	return &Point{Lon: atof(get("lon")), Lat: atof(get("lat"))}
}

// splitList splits a comma-separated query value and trims the edges, but keeps
// the spaces inside an item: a place name like "la quinta" has one.
func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func bboxParam(s string) []float64 {
	if s == "" {
		return nil
	}
	var out []float64
	for _, p := range splitComma(s) {
		out = append(out, atof(p))
	}
	return out
}

func handlePOI(svc Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req POIRequest
		if hasBody(r) {
			var body struct {
				POIRequest
				pointAlias
			}
			if !decodeBody(w, r, &body) {
				return
			}
			req = body.POIRequest
			body.pointAlias.apply(&req.Point)
		} else {
			q := r.URL.Query()
			if q.Get("lat") != "" && q.Get("lon") != "" {
				req.Point = &Point{Lon: atof(q.Get("lon")), Lat: atof(q.Get("lat"))}
			}
			req.RadiusM = atof(q.Get("radius_m"))
			req.Limit = int(atof(q.Get("limit")))
			req.OpenOnly = q.Get("open_only") == "true"
			req.Detail = q.Get("detail") == "true"
			req.Name = q.Get("name")
			req.Near = q.Get("near")
			req.Code = q.Get("code")
			req.MinConfidence = atof(q.Get("min_confidence"))
			if v := q.Get("category"); v != "" {
				req.Categories = []string{v}
			}
			if v := q.Get("categories"); v != "" {
				req.Categories = append(req.Categories, splitComma(v)...)
			}
		}
		res, err := svc.POI(r.Context(), req)
		respond(w, res, err)
	}
}

func pointParam(w http.ResponseWriter, r *http.Request) (Point, bool) {
	q := r.URL.Query()
	if q.Get("lat") == "" || q.Get("lon") == "" {
		writeError(w, http.StatusBadRequest, "lat and lon are required")
		return Point{}, false
	}
	return Point{Lon: atof(q.Get("lon")), Lat: atof(q.Get("lat"))}, true
}

func respond(w http.ResponseWriter, v any, err error) {
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrNotFound) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func atof(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

func splitComma(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		if r != ' ' {
			cur += string(r)
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
