package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// The transit endpoints follow the rest: GET for the simple shapes, GET, POST
// and QUERY for the ones that take a request struct.
func registerTransit(mux *http.ServeMux, svc Service) {
	mux.HandleFunc("GET /v1/transit/agencies", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := TransitAgenciesRequest{
			Query:             q.Get("q"),
			Limit:             int(atof(q.Get("limit"))),
			IncludeDeprecated: q.Get("include_deprecated") == "true",
			Refresh:           q.Get("refresh") == "true",
		}
		if q.Get("lat") != "" && q.Get("lon") != "" {
			req.Point = &Point{Lon: atof(q.Get("lon")), Lat: atof(q.Get("lat"))}
		}
		if v := q.Get("bbox"); v != "" {
			req.BBox = splitFloats(v)
		}
		res, err := svc.TransitAgencies(r.Context(), req)
		respond(w, res, err)
	})
	agenciesBody := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TransitAgenciesRequest
			pointAlias
		}
		if !decodeBody(w, r, &body) {
			return
		}
		req := body.TransitAgenciesRequest
		body.pointAlias.apply(&req.Point)
		res, err := svc.TransitAgencies(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/transit/agencies", agenciesBody)
	mux.HandleFunc("QUERY /v1/transit/agencies", agenciesBody)

	feedBody := func(w http.ResponseWriter, r *http.Request) {
		var req TransitFeedRequest
		if hasBody(r) {
			if !decodeBody(w, r, &req) {
				return
			}
		} else {
			req.Agency = r.URL.Query().Get("agency")
			req.Refresh = r.URL.Query().Get("refresh") == "true"
			req.Rebuild = r.URL.Query().Get("rebuild") == "true"
		}
		res, err := svc.TransitFeed(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("GET /v1/transit/feed", feedBody)
	mux.HandleFunc("POST /v1/transit/feed", feedBody)
	mux.HandleFunc("QUERY /v1/transit/feed", feedBody)

	mux.HandleFunc("GET /v1/transit/stops", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := TransitStopsRequest{
			Agency: q.Get("agency"),
			Query:  q.Get("q"),
			Limit:  int(atof(q.Get("limit"))),
		}
		if q.Get("lat") != "" && q.Get("lon") != "" {
			req.Point = &Point{Lon: atof(q.Get("lon")), Lat: atof(q.Get("lat"))}
		}
		if v := q.Get("bbox"); v != "" {
			req.BBox = splitFloats(v)
		}
		req.RadiusM = atof(q.Get("radius_m"))
		if v := q.Get("with_lines"); v != "" {
			b := v != "false" && v != "0"
			req.WithLines = &b
		}
		res, err := svc.TransitStops(r.Context(), req)
		respond(w, res, err)
	})
	stopsBody := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TransitStopsRequest
			pointAlias
		}
		if !decodeBody(w, r, &body) {
			return
		}
		req := body.TransitStopsRequest
		body.pointAlias.apply(&req.Point)
		res, err := svc.TransitStops(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("POST /v1/transit/stops", stopsBody)
	mux.HandleFunc("QUERY /v1/transit/stops", stopsBody)

	depBody := func(w http.ResponseWriter, r *http.Request) {
		var req TransitDeparturesRequest
		if hasBody(r) {
			if !decodeBody(w, r, &req) {
				return
			}
		} else {
			q := r.URL.Query()
			req = TransitDeparturesRequest{
				Agency:  q.Get("agency"),
				StopID:  q.Get("stop_id"),
				At:      q.Get("at"),
				Minutes: atof(q.Get("minutes")),
				Limit:   int(atof(q.Get("limit"))),
				Mode:    q.Get("mode"),
				Route:   q.Get("route"),
			}
		}
		res, err := svc.TransitDepartures(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("GET /v1/transit/departures", depBody)
	mux.HandleFunc("POST /v1/transit/departures", depBody)
	mux.HandleFunc("QUERY /v1/transit/departures", depBody)

	routeBody := func(w http.ResponseWriter, r *http.Request) {
		var req TransitRouteRequest
		if hasBody(r) {
			if !decodeBody(w, r, &req) {
				return
			}
		} else {
			q := r.URL.Query()
			req = TransitRouteRequest{
				Agency:        q.Get("agency"),
				Start:         q.Get("start"),
				AccessM:       atof(q.Get("access_m")),
				AccessMinutes: atof(q.Get("access_minutes")),
				WalkKMH:       atof(q.Get("walk_kmh")),
				WindowMinutes: atof(q.Get("window_minutes")),
				Refresh:       q.Get("refresh") == "true",
			}
			from, okFrom := parseLatLonText(q.Get("from"))
			to, okTo := parseLatLonText(q.Get("to"))
			if !okFrom || !okTo {
				respond(w, nil, fmt.Errorf("from and to are required, each as lat,lon"))
				return
			}
			req.From, req.To = from, to
			if q.Has("max_transfers") {
				v := int(atof(q.Get("max_transfers")))
				req.MaxTransfers = &v
			}
			if v := q.Get("walk_graph"); v != "" {
				b := v != "false" && v != "0"
				req.WalkGraph = &b
			}
		}
		res, err := svc.TransitRoute(r.Context(), req)
		respond(w, res, err)
	}
	mux.HandleFunc("GET /v1/transit/route", routeBody)
	mux.HandleFunc("POST /v1/transit/route", routeBody)
	mux.HandleFunc("QUERY /v1/transit/route", routeBody)
}

// parseLatLonText reads "lat,lon" the way the CLI's -from and -to do.
func parseLatLonText(s string) (Point, bool) {
	parts := strings.Split(strings.TrimSpace(s), ",")
	if len(parts) != 2 {
		return Point{}, false
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil {
		return Point{}, false
	}
	return Point{Lon: lon, Lat: lat}, true
}
