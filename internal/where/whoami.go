// Package where answers questions about a location: what is it inside, what is
// near it, what is there.
package where

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/codes"
	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/taxonomy"
	"github.com/jasonbot/where-am-i/internal/transit"
	"github.com/parquet-go/parquet-go"
)

// Service is the read side of the map: it owns a fetcher and a catalog.
type Service struct {
	Cat   *overture.Catalog
	Fetch *overture.Fetcher
	// ArchiveFetch, when set, serves PMTiles. Tile reads are small and
	// scattered, so a smaller block size than parquet wants pays off.
	ArchiveFetch *overture.Fetcher

	// MaxRowGroups caps how many row groups one file may contribute to a query.
	MaxRowGroups int
	// ByteBudget caps how many bytes one query may pull. Zero uses the default.
	ByteBudget int64
	// Debug, when set, receives one line per phase.
	Debug func(format string, args ...any)

	// IndexDir holds the division name index, if one has been built.
	IndexDir string
	// BlockDir is the parquet block cache directory, which prune trims and
	// health reports. Empty means no cache on disk.
	BlockDir string
	// TaxDir is the cache root the place taxonomy is kept under — normally the
	// parquet block cache directory, so prune bounds it with everything else.
	// Empty keeps it in memory only.
	TaxDir string
	// TaxURL overrides the published taxonomy URL.
	TaxURL string
	// CodeURL overrides the airport code table URL.
	CodeURL string

	// TransitDir is the root of the transit cache: the copy of the Mobility
	// Database catalog and one fetched, indexed GTFS feed per authority.
	// Empty means transit is off.
	TransitDir string

	archerMu sync.Mutex
	archers  map[string]*pmtilesArchive
	idxMu    sync.Mutex
	idx      *NameIndex
	idxErr   error
	idxTried bool

	taxMu sync.Mutex
	tax   *taxonomy.Index

	codeMu  sync.Mutex
	codeTab *codes.Table

	trMu    sync.Mutex
	trFeeds map[string]*transit.Feed
}

// subtype order, biggest first.
var subtypeRank = map[string]int{
	"country": 0, "dependency": 1, "region": 2, "macroregion": 3, "macrocounty": 4,
	"county": 5, "localadmin": 6, "locality": 7, "macrohood": 8, "neighborhood": 9,
	"microhood": 10,
}

func rankOf(subtype string) int {
	if r, ok := subtypeRank[subtype]; ok {
		return r
	}
	return 99
}

// div is one administrative feature found near the query point.
type div struct {
	id       string
	subtype  string
	name     string
	country  string
	lon      float64
	lat      float64
	names    string // raw Overture names object, localized on demand
	distance float64
	area     float64 // bounding-box area, for telling overlapping divisions apart
	in       bool    // the point is inside this feature (containment pass only)
	land     bool    // land rather than maritime geometry
}

// nameIndex loads the division name index on first use.
func (s *Service) nameIndex() (*NameIndex, error) {
	s.idxMu.Lock()
	defer s.idxMu.Unlock()
	if s.idxTried {
		return s.idx, s.idxErr
	}
	s.idxTried = true
	if s.IndexDir == "" {
		s.idxErr = fmt.Errorf("where: no name index (run `whereami index`)")
		return nil, s.idxErr
	}
	rel, err := s.Cat.Latest()
	if err != nil {
		s.idxErr = err
		return nil, err
	}
	s.idx, s.idxErr = LoadNameIndex(IndexPath(s.IndexDir, rel))
	return s.idx, s.idxErr
}

func (s *Service) debugf(format string, args ...any) {
	if s.Debug != nil {
		s.Debug(format, args...)
	}
}

// budget starts a per-query byte budget.
func (s *Service) budget() *queryBudget {
	limit := s.ByteBudget
	if limit == 0 {
		limit = DefaultByteBudget
	}
	return newQueryBudget(limit, s.Fetch, s.ArchiveFetch)
}

func (s *Service) maxRG() int {
	if s.MaxRowGroups <= 0 {
		return 4
	}
	return s.MaxRowGroups
}

// WhoAmI reports the administrative chain around a fix.
func (s *Service) WhoAmI(ctx context.Context, req api.WhoAmIRequest) (api.WhoAmIResult, error) {
	lon, lat := req.Point.Lon, req.Point.Lat
	if lon == 0 && lat == 0 && req.Point == (api.Point{}) {
		return api.WhoAmIResult{}, fmt.Errorf("where: point required")
	}
	near := req.NearRadiusM
	if near <= 0 {
		near = 5000
	}
	rect := geo.Around(lon, lat, near)

	rel, err := s.Cat.Latest()
	if err != nil {
		return api.WhoAmIResult{}, err
	}
	langs := parseLanguages(req.Lang)
	pts, err := s.divisionsFromTiles(rect, lon, lat, near)
	if err != nil {
		return api.WhoAmIResult{}, err
	}
	contained, err := s.containmentPMTiles(lon, lat)
	if err != nil {
		return api.WhoAmIResult{}, err
	}
	res := assemble(pts, contained, near, langs)
	res.Release = rel
	res.Lang = strings.Join(langs, ",")
	return res, nil
}

// assemble merges the two passes into one ordered answer.
func assemble(pts, contained []div, near float64, langs []string) api.WhoAmIResult {
	best := map[string]div{} // per subtype
	put := func(d div) {
		cur, ok := best[d.subtype]
		if !ok {
			best[d.subtype] = d
			return
		}
		// A containing polygon beats a nearest point; otherwise keep the closer.
		if d.in && !cur.in {
			best[d.subtype] = d
			return
		}
		if d.in != cur.in {
			return
		}
		if d.in {
			// Two polygons of the same subtype both hold the fix. Coarse levels
			// (a city, a county) are the bigger shape; fine levels (a
			// neighbourhood) are the smaller, more specific one.
			if (rankOf(d.subtype) <= 7) == (d.area > cur.area) && d.area != cur.area {
				best[d.subtype] = d
			}
			return
		}
		if d.distance < cur.distance {
			best[d.subtype] = d
		}
	}
	for _, d := range pts {
		put(d)
	}
	for _, d := range contained {
		put(d)
	}

	var chain []api.Division
	for _, d := range best {
		dist := d.distance
		if d.in {
			dist = 0 // "inside" is not a distance
		}
		name, nameLang := d.name, ""
		if d.names != "" {
			if n, l := localize(d.names, langs); n != "" {
				name, nameLang = n, l
			}
		}
		chain = append(chain, api.Division{
			Subtype: d.subtype, Name: name, NameLang: nameLang, DivisionID: d.id,
			Handle:     Handle("division", d.id, d.lon, d.lat),
			AdminLevel: rankOf(d.subtype), DistanceM: round1(dist), Contains: d.in,
		})
	}
	sort.Slice(chain, func(i, j int) bool {
		if chain[i].AdminLevel != chain[j].AdminLevel {
			return chain[i].AdminLevel < chain[j].AdminLevel
		}
		return chain[i].DistanceM < chain[j].DistanceM
	})

	res := api.WhoAmIResult{Divisions: chain}
	// The label names what the fix is inside; only if nothing is proven do we
	// fall back to the nearest names, so a one-line answer never says "in
	// Chinatown" when Chinatown is 300 m away.
	var names []string
	anyIn := false
	for _, d := range chain {
		if d.Subtype == "country" {
			res.Country = d.Name
		}
		if d.Contains && d.Name != "" {
			names = append(names, d.Name)
			anyIn = true
		}
	}
	if !anyIn {
		for _, d := range chain {
			if d.Name != "" {
				names = append(names, d.Name)
			}
		}
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	// Berlin's boroughs are localities inside the state of Berlin, so the same
	// name can appear twice in a row; say it once.
	var dedup []string
	for _, n := range names {
		if len(dedup) > 0 && dedup[len(dedup)-1] == n {
			continue
		}
		dedup = append(dedup, n)
	}
	res.Label = joinComma(dedup)

	// Nearby is the other half of the answer: the chain says what the fix is
	// inside, this says which named places are close but not containing it.
	for _, d := range chain {
		if d.Contains {
			continue
		}
		switch d.Subtype {
		case "neighborhood", "microhood", "macrohood", "locality":
			res.Nearby = append(res.Nearby, d)
		}
	}
	sort.Slice(res.Nearby, func(i, j int) bool { return res.Nearby[i].DistanceM < res.Nearby[j].DistanceM })
	if len(res.Nearby) > 3 {
		res.Nearby = res.Nearby[:3]
	}
	return res
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func str(v parquet.Value) string {
	if v.IsNull() {
		return ""
	}
	return v.String()
}

func round1(f float64) float64 {
	if f == 0 {
		return 0
	}
	return float64(int(f*10+0.5)) / 10
}

func joinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}
