package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
)

// Handler serves the four operations over REST. Every endpoint mirrors one MCP
// tool, so the two surfaces cannot drift.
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
	mux.HandleFunc("GET /v1/categories", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := CategoryRequest{
			Query:  q.Get("q"),
			Parent: q.Get("parent"),
			Basic:  q.Get("basic") == "true",
			Depth:  int(atof(q.Get("depth"))),
			Limit:  int(atof(q.Get("limit"))),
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
	mux.HandleFunc("POST /v1/geometry", func(w http.ResponseWriter, r *http.Request) {
		var req GeometryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("bad JSON body: %v", err))
			return
		}
		res, err := svc.GeometryOp(r.Context(), req)
		respond(w, res, err)
	})
	mux.HandleFunc("POST /v1/stats", func(w http.ResponseWriter, r *http.Request) {
		var req StatsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("bad JSON body: %v", err))
			return
		}
		res, err := svc.PolygonStats(r.Context(), req)
		respond(w, res, err)
	})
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
	return mux
}

func handlePOI(svc Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req POIRequest
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("bad JSON body: %v", err))
				return
			}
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
