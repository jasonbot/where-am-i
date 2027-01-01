package where

import (
	"context"
	"fmt"
	"strings"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/taxonomy"
)

// notFound reads as a sentence and still answers 404, because it unwraps to
// api.ErrNotFound.
type notFound struct{ msg string }

func (e notFound) Error() string { return e.msg }
func (e notFound) Unwrap() error { return api.ErrNotFound }

// taxonomy returns the category taxonomy, fetching it on first use and keeping
// the parsed copy in memory. A failed load is not remembered, so a network blip
// does not poison the process.
func (s *Service) taxonomy(ctx context.Context) (*taxonomy.Index, error) {
	s.taxMu.Lock()
	defer s.taxMu.Unlock()
	if s.tax != nil {
		return s.tax, nil
	}
	c := taxonomy.Cache{Dir: s.TaxDir, URL: s.TaxURL}
	idx, err := c.Load(ctx)
	if err != nil {
		return nil, err
	}
	s.debugf("taxonomy: %d categories, version %s", idx.Len(), idx.Version)
	s.tax = idx
	return idx, nil
}

// Categories answers "which categories exist": a search term, the children of a
// named category, or one category by exact name.
func (s *Service) Categories(ctx context.Context, req api.CategoryRequest) (api.CategoryResult, error) {
	if req.Refresh {
		// Refetch the published file and drop the parsed copy, so the answer
		// reflects the taxonomy as it is now.
		if _, err := (taxonomy.Cache{Dir: s.TaxDir, URL: s.TaxURL}).Refresh(ctx); err != nil {
			return api.CategoryResult{}, err
		}
		s.taxMu.Lock()
		s.tax = nil
		s.taxMu.Unlock()
	}
	idx, err := s.taxonomy(ctx)
	if err != nil {
		return api.CategoryResult{}, err
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		n := idx.Get(name)
		if n == nil {
			msg := fmt.Sprintf("unknown category %q", name)
			if sug := idx.Suggest(name, 3); len(sug) > 0 {
				msg += "; did you mean " + strings.Join(sug, ", ") + "?"
			}
			return api.CategoryResult{}, notFound{msg}
		}
		node := toAPI(n)
		node.ChildNames = append([]string{}, n.Children...)
		return api.CategoryResult{TaxonomyVersion: idx.Version, Count: 1, Items: []api.Category{node}}, nil
	}

	nodes, err := idx.Search(taxonomy.SearchOpts{
		Query:  req.Query,
		Parent: req.Parent,
		Basic:  req.Basic,
		Depth:  req.Depth,
		Limit:  req.Limit,
	})
	if err != nil {
		return api.CategoryResult{}, notFound{err.Error()}
	}
	res := api.CategoryResult{TaxonomyVersion: idx.Version, Count: len(nodes)}
	for _, n := range nodes {
		res.Items = append(res.Items, toAPI(n))
	}
	if res.Count == 0 && strings.TrimSpace(req.Query) != "" {
		res.DidYouMean = idx.Suggest(req.Query, 5)
	}
	return res, nil
}

// categoryHint reports the requested categories that are not categories at all,
// and what they might have been. It is best effort: a taxonomy that cannot be
// loaded says nothing rather than failing an otherwise good search.
func (s *Service) categoryHint(ctx context.Context, want []string) (unknown []string, suggest map[string][]string) {
	idx, err := s.taxonomy(ctx)
	if err != nil || idx == nil {
		return nil, nil
	}
	for _, w := range want {
		w = strings.TrimSpace(w)
		if w == "" || strings.Contains(w, "*") {
			// A wildcard is a pattern, not a category anyone can look up.
			continue
		}
		if idx.Get(w) != nil {
			continue
		}
		unknown = append(unknown, w)
		if sug := idx.Suggest(w, 3); len(sug) > 0 {
			if suggest == nil {
				suggest = map[string][]string{}
			}
			suggest[w] = sug
		}
	}
	return unknown, suggest
}

func toAPI(n *taxonomy.Node) api.Category {
	return api.Category{
		Name:          n.Name,
		DisplayName:   n.Display,
		Path:          n.Path,
		Depth:         n.Depth,
		IsBasic:       n.IsBasic,
		BasicCategory: n.Basic,
		Places:        n.Places,
		PlacesBelow:   n.PlacesBelow,
		Children:      len(n.Children),
		Search:        api.CategorySearch{Categories: []string{n.Name}},
	}
}
