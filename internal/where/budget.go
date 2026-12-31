package where

import "github.com/jasonbot/where-am-i/internal/overture"

// DefaultByteBudget is how many bytes one query may pull from the network
// before it stops early and says so.
const DefaultByteBudget = 32 << 20

// queryBudget watches a fetcher's byte counter across one query. The counter is
// shared by the whole fetcher, so with concurrent queries another query's bytes
// can make this one stop early: the failure mode is conservative, never wrong.
type queryBudget struct {
	fetchers []*overture.Fetcher
	start    int64
	limit    int64
}

// newQueryBudget starts a budget over one or more fetchers (parquet and PMTiles
// are read through separate fetchers).
func newQueryBudget(limit int64, f ...*overture.Fetcher) *queryBudget {
	b := &queryBudget{limit: limit}
	for _, x := range f {
		if x != nil {
			b.fetchers = append(b.fetchers, x)
			b.start += x.Stats().Bytes
		}
	}
	return b
}

// over reports whether the query has spent its budget.
func (b *queryBudget) over() bool {
	if b == nil || b.limit <= 0 || len(b.fetchers) == 0 {
		return false
	}
	var now int64
	for _, f := range b.fetchers {
		now += f.Stats().Bytes
	}
	return now-b.start >= b.limit
}
