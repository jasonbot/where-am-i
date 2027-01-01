// Package taxonomy indexes the Overture place category taxonomy: which
// categories exist, what they are called, and what sits under what.
//
// Overture publishes the taxonomy as one small JSON file per release, so the
// categories are read from that file rather than discovered by scanning the
// planet. The file is cached on disk under the same directory as the parquet
// blocks, which means prune trims it like any other map data and the next run
// fetches it again — that is its refresh mechanism.
package taxonomy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jasonbot/where-am-i/internal/overture"
)

// DefaultVersion is the taxonomy release this build falls back to when the URL
// is not overridden. It moves on its own schedule, not with the data release.
const DefaultVersion = "2026-10-21.0"

// DefaultURL is the published taxonomy for DefaultVersion.
const DefaultURL = "https://raw.githubusercontent.com/OvertureMaps/web-tools/main/tools/taxonomy-explorer/public/taxonomy/" + DefaultVersion + "/taxonomy.json"

// MaxBytes caps the download: the file is ~300 KB, so anything near this is a
// wrong URL pointed at something else.
const MaxBytes = 8 << 20

// Stats is the self-reported size of the taxonomy.
type Stats struct {
	Categories      int   `json:"categories"`
	BasicCategories int   `json:"basicCategories"`
	RootGroups      int   `json:"rootGroups"`
	MaxDepth        int   `json:"maxDepth"`
	TotalPlaces     int64 `json:"totalPlaces"`
}

// Node is one category. Path runs root first and ends with Name, so a node's
// path is exactly what a place's taxonomy.hierarchy carries.
type Node struct {
	Name        string
	Display     string
	Basic       string // the basic_category this node rolls up to; "" when it is basic
	Path        []string
	Depth       int
	IsBasic     bool
	Places      int64 // places whose primary is exactly this node
	PlacesBelow int64 // places at or under this node
	Children    []string
}

// Index is the parsed taxonomy.
type Index struct {
	Version string
	Stats   Stats

	nodes map[string]*Node
	order []*Node // tree order, roots first
	roots []string
}

type rawDoc struct {
	Version string    `json:"version"`
	Stats   Stats     `json:"stats"`
	Tree    []rawNode `json:"tree"`
}

type rawNode struct {
	Name          string    `json:"name"`
	DisplayName   string    `json:"displayName"`
	IsBasic       bool      `json:"isBasic"`
	BasicCategory string    `json:"basicCategory"`
	Count         int64     `json:"count"`
	TotalCount    int64     `json:"totalCount"`
	Children      []rawNode `json:"children"`
}

// Parse builds an index from the published JSON.
func Parse(data []byte) (*Index, error) {
	var doc rawDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("taxonomy: parse: %w", err)
	}
	idx := &Index{Version: doc.Version, Stats: doc.Stats, nodes: map[string]*Node{}}
	var walk func(raw []rawNode, path []string)
	walk = func(raw []rawNode, path []string) {
		for _, r := range raw {
			n := &Node{
				Name: r.Name, Display: r.DisplayName, Basic: r.BasicCategory,
				Path:  append(append([]string{}, path...), r.Name),
				Depth: len(path), IsBasic: r.IsBasic,
				Places: r.Count, PlacesBelow: r.TotalCount,
			}
			for _, c := range r.Children {
				n.Children = append(n.Children, c.Name)
			}
			idx.nodes[n.Name] = n
			idx.order = append(idx.order, n)
			walk(r.Children, n.Path)
		}
	}
	for _, r := range doc.Tree {
		idx.roots = append(idx.roots, r.Name)
	}
	walk(doc.Tree, nil)
	if len(idx.order) == 0 {
		return nil, fmt.Errorf("taxonomy: %d bytes parsed to no categories", len(data))
	}
	if doc.Stats.Categories > 0 && len(idx.order) != doc.Stats.Categories {
		return nil, fmt.Errorf("taxonomy: stats claim %d categories, tree has %d", doc.Stats.Categories, len(idx.order))
	}
	return idx, nil
}

// Len is the number of categories.
func (i *Index) Len() int { return len(i.order) }

// Roots are the top-level category names.
func (i *Index) Roots() []string { return append([]string{}, i.roots...) }

// Get returns a node by exact name, ignoring case and separators, or nil.
func (i *Index) Get(name string) *Node {
	if i == nil {
		return nil
	}
	if n, ok := i.nodes[name]; ok {
		return n
	}
	f := fold(name)
	for _, n := range i.order {
		if fold(n.Name) == f {
			return n
		}
	}
	return nil
}

// Missing returns the names that are not categories, in the order given. A
// name that is a valid category but has no places nearby is not missing.
func (i *Index) Missing(names []string) []string {
	var out []string
	for _, n := range names {
		if s := strings.TrimSpace(n); s != "" && i.Get(s) == nil {
			out = append(out, s)
		}
	}
	return out
}

// SearchOpts narrows a search.
type SearchOpts struct {
	Query  string
	Parent string
	Basic  bool
	Depth  int // 0 = roots only, n = nodes at or above depth n; ignored with a query
	Limit  int
}

const (
	defaultLimit = 50
	maxLimit     = 500
)

// Search lists categories: children of Parent, or matches for Query, or the
// top of the tree when neither is given. Exact names come first, then name
// prefixes, then display-name prefixes, then substrings, biggest first within
// each tier.
func (i *Index) Search(opt SearchOpts) ([]*Node, error) {
	if i == nil {
		return nil, fmt.Errorf("taxonomy: not loaded")
	}
	limit := opt.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	var cand []*Node
	switch {
	case opt.Parent != "":
		p := i.Get(opt.Parent)
		if p == nil {
			return nil, fmt.Errorf("unknown category %q", opt.Parent)
		}
		for _, name := range p.Children {
			if n := i.nodes[name]; n != nil {
				cand = append(cand, n)
			}
		}
		if q := strings.TrimSpace(opt.Query); q != "" {
			matched := map[string]bool{}
			for _, n := range i.match(q) {
				matched[n.Name] = true
			}
			kept := cand[:0]
			for _, n := range cand {
				if matched[n.Name] {
					kept = append(kept, n)
				}
			}
			cand = kept
		}
		sortNodes(cand, func(a, b *Node) bool { return a.PlacesBelow > b.PlacesBelow })
	case strings.TrimSpace(opt.Query) != "":
		cand = i.match(opt.Query)
	default:
		// Depth counts levels from the roots: 0 and 1 are both the roots alone.
		depth := max(opt.Depth, 1)
		for _, n := range i.order {
			if n.Depth < depth {
				cand = append(cand, n)
			}
		}
		sortNodes(cand, func(a, b *Node) bool { return a.PlacesBelow > b.PlacesBelow })
	}
	if opt.Basic {
		kept := cand[:0]
		for _, n := range cand {
			if n.IsBasic {
				kept = append(kept, n)
			}
		}
		cand = kept
	}
	if len(cand) > limit {
		cand = cand[:limit]
	}
	return cand, nil
}

// Suggest returns up to n category names for a term that is not one, by
// shortening it until it matches something. No edit distance: dropping
// characters off the end turns "divebr" into "dive", which is enough.
func (i *Index) Suggest(term string, n int) []string {
	if i == nil || n <= 0 {
		return nil
	}
	f := strings.ReplaceAll(fold(term), "*", "")
	for len(f) > 2 {
		var out []string
		seen := map[string]bool{}
		for _, hit := range i.match(f) {
			if !seen[hit.Name] {
				seen[hit.Name] = true
				out = append(out, hit.Name)
			}
			if len(out) == n {
				return out
			}
		}
		if len(out) > 0 {
			return out[:min(len(out), n)]
		}
		f = f[:len(f)-1]
	}
	return nil
}

// match ranks every category against a term.
func (i *Index) match(term string) []*Node {
	f := fold(term)
	if f == "" {
		return nil
	}
	type hit struct {
		n    *Node
		tier int
	}
	if strings.Contains(f, "*") {
		var out []*Node
		for _, n := range i.order {
			if Match(f, n.Name) || Match(f, n.Display) {
				out = append(out, n)
			}
		}
		sortNodes(out, func(a, b *Node) bool { return a.PlacesBelow > b.PlacesBelow })
		return out
	}
	var hits []hit
	for _, n := range i.order {
		name := fold(n.Name)
		disp := fold(n.Display)
		switch {
		case name == f:
			hits = append(hits, hit{n, 0})
		case strings.HasPrefix(name, f):
			hits = append(hits, hit{n, 1})
		case strings.HasPrefix(disp, f):
			hits = append(hits, hit{n, 2})
		case strings.Contains(name, f) || strings.Contains(disp, f):
			hits = append(hits, hit{n, 3})
		}
	}
	sort.SliceStable(hits, func(a, b int) bool {
		if hits[a].tier != hits[b].tier {
			return hits[a].tier < hits[b].tier
		}
		if hits[a].n.PlacesBelow != hits[b].n.PlacesBelow {
			return hits[a].n.PlacesBelow > hits[b].n.PlacesBelow
		}
		return hits[a].n.Name < hits[b].n.Name
	})
	out := make([]*Node, len(hits))
	for k, h := range hits {
		out[k] = h.n
	}
	return out
}

func sortNodes(ns []*Node, less func(a, b *Node) bool) {
	sort.SliceStable(ns, func(a, b int) bool {
		if less(ns[a], ns[b]) {
			return true
		}
		if less(ns[b], ns[a]) {
			return false
		}
		return ns[a].Name < ns[b].Name
	})
}

// fold makes a term comparable to a category name: lowercase, with spaces and
// hyphens read as the underscores the names use.
func fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r == ' ' || r == '-' || r == '_':
			b.WriteRune('_')
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '*':
			b.WriteRune(r)
		}
	}
	return strings.Trim(b.String(), "_")
}

// Match reports whether one category name matches a term. A term with no '*'
// must be the whole name, folded; a term with '*' matches with each '*' standing
// for any run of characters, and is anchored at the start unless it begins with
// one. So "dive_bar", "dive*" and "*bar" all select dive_bar.
func Match(term, name string) bool {
	f := fold(term)
	if f == "" {
		return false
	}
	if !strings.Contains(f, "*") {
		return fold(name) == f
	}
	rest := fold(name)
	for i, part := range strings.Split(f, "*") {
		if part == "" {
			continue
		}
		j := strings.Index(rest, part)
		if j < 0 || (i == 0 && j != 0) {
			return false
		}
		rest = rest[j+len(part):]
	}
	return true
}

// Cache is the on-disk copy of the taxonomy. It lives inside the parquet block
// cache, under Dir/taxonomy/, so one prune pass bounds it too — and dropping it
// is what makes the next run fetch a newer release.
type Cache struct {
	Dir    string       // cache root; empty means keep it in memory only
	URL    string       // empty means DefaultURL
	Client *http.Client // nil means a 60s-timeout default
}

// File is where the taxonomy JSON is cached for this URL.
func (c Cache) File() string {
	if c.Dir == "" {
		return ""
	}
	v := overture.ReleaseOf(c.url())
	if v == "" {
		v = "current"
	}
	return filepath.Join(c.Dir, "taxonomy", "taxonomy-"+v+".json")
}

func (c Cache) url() string {
	if c.URL != "" {
		return c.URL
	}
	return DefaultURL
}

// Load returns the cached taxonomy, fetching and storing it first when there is
// no usable copy on disk. The download is written before it is parsed, so a
// failed parse still leaves nothing half-written and the next call can retry.
func (c Cache) Load(ctx context.Context) (*Index, error) {
	if p := c.File(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			if idx, err := Parse(b); err == nil {
				return idx, nil
			}
		}
	}
	return c.Refresh(ctx)
}

// Refresh fetches the taxonomy over the network, stores it on disk and returns
// it, replacing any cached copy.
func (c Cache) Refresh(ctx context.Context) (*Index, error) {
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	url := c.url()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("taxonomy: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("taxonomy: fetch %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("taxonomy: fetch %s: HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes))
	if err != nil {
		return nil, fmt.Errorf("taxonomy: fetch %s: %w", url, err)
	}
	if p := c.File(); p != "" {
		if err := writeFile(p, b); err != nil {
			return nil, err
		}
	}
	idx, err := Parse(b)
	if err != nil {
		return nil, err
	}
	return idx, nil
}

// writeFile stores the taxonomy atomically and creates the directory it needs.
func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("taxonomy: cache: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("taxonomy: cache: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("taxonomy: cache: %w", err)
	}
	return nil
}
