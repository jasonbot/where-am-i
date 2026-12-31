package where

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/jscheier/where-am-i/internal/overture"
	"github.com/parquet-go/parquet-go"
)

// The division name index is one pass over the divisions theme, keeping the
// coarse levels people geocode by name, written as one sorted binary file so a
// name lookup is a binary search instead of a 586 MB scan.

var indexMagic = []byte("WAYIDX1\n")

// indexSubtypes are the levels a name search answers with.
var indexSubtypes = map[string]bool{
	"country": true, "dependency": true, "region": true, "macroregion": true,
	"macrocounty": true, "county": true, "localadmin": true, "locality": true,
}

// NameIndex is a loaded division name index.
type NameIndex struct {
	blob    []byte
	entries []indexEntry
	release string
}

type indexEntry struct {
	norm, name           string
	subtype, country, id string
	lon, lat             float64
}

// IndexPath is where a release's index lives.
func IndexPath(dir, release string) string {
	return filepath.Join(dir, "index", "divisions-"+release+".idx")
}

// BuildNameIndex streams the divisions theme and writes the index. Each row
// group is scanned at most once ever: its entries are cached as a part file, so
// a build that is interrupted resumes instead of starting over.
func (s *Service) BuildNameIndex(path, release string, progress func(done, total int)) (int, error) {
	items, err := s.Cat.Items("divisions", "division")
	if err != nil {
		return 0, err
	}
	partDir := path + ".parts"
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		return 0, err
	}

	type job struct {
		it overture.Item
		d  *overture.Dataset
		rg int
	}
	var jobs []job
	for _, it := range items {
		at, size, err := s.Fetch.Reader(it.URL)
		if err != nil {
			return 0, err
		}
		d, err := overture.OpenDataset(at, size, it)
		if err != nil {
			return 0, err
		}
		for rgIdx := range d.RGs {
			jobs = append(jobs, job{it: it, d: d, rg: rgIdx})
		}
	}

	var mu sync.Mutex
	done := 0
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	var scanErr error
	for i := range jobs {
		j := jobs[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			part := filepath.Join(partDir, fmt.Sprintf("%s-%04d.part", clip(j.it.ID, 12), j.rg))
			if _, err := os.Stat(part); err != nil {
				entries, err := scanDivisionRowGroup(j.d, j.rg)
				if err == nil {
					err = writeIndex(part, release, entries)
				}
				if err != nil {
					mu.Lock()
					if scanErr == nil {
						scanErr = err
					}
					mu.Unlock()
					return
				}
			}
			mu.Lock()
			done++
			if progress != nil {
				progress(done, len(jobs))
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if scanErr != nil {
		return 0, scanErr
	}

	// Merge the parts into one sorted index.
	var all []indexEntry
	parts, err := filepath.Glob(filepath.Join(partDir, "*.part"))
	if err != nil {
		return 0, err
	}
	for _, p := range parts {
		idx, err := LoadNameIndex(p)
		if err != nil {
			return 0, err
		}
		all = append(all, idx.entries...)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].norm != all[j].norm {
			return all[i].norm < all[j].norm
		}
		return rankOf(all[i].subtype) < rankOf(all[j].subtype)
	})
	if err := writeIndex(path, release, all); err != nil {
		return 0, err
	}
	_ = os.RemoveAll(partDir)
	return len(all), nil
}

// scanDivisionRowGroup reads one row group's coarse divisions.
func scanDivisionRowGroup(d *overture.Dataset, rgIdx int) ([]indexEntry, error) {
	proj, err := d.Project("id", "subtype", "names.primary", "country", "geometry")
	if err != nil {
		return nil, err
	}
	var out []indexEntry
	err = overture.Scan(d.RowGroup(rgIdx), proj, func(v []parquet.Value) {
		sub := str(v[1])
		if !indexSubtypes[sub] {
			return
		}
		name := str(v[2])
		if name == "" {
			return
		}
		lon, lat, ok := geo.ParseWKBPoint(v[4].ByteArray())
		if !ok {
			return
		}
		out = append(out, indexEntry{
			norm: normalizeName(name), name: name, subtype: sub,
			country: str(v[3]), id: str(v[0]), lon: lon, lat: lat,
		})
	})
	return out, err
}

func writeIndex(path, release string, entries []indexEntry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.Write(indexMagic)
	putU32(&buf, uint32(len(entries)))
	putStr(&buf, release)
	for _, e := range entries {
		putStr(&buf, e.norm)
		putStr(&buf, e.name)
		putStr(&buf, e.subtype)
		putStr(&buf, e.country)
		putStr(&buf, e.id)
		var f [8]byte
		binary.LittleEndian.PutUint64(f[:], uint64(doubleBits(e.lon)))
		buf.Write(f[:])
		binary.LittleEndian.PutUint64(f[:], uint64(doubleBits(e.lat)))
		buf.Write(f[:])
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadNameIndex reads an index file.
func LoadNameIndex(path string) (*NameIndex, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(blob) < len(indexMagic)+4 || !bytes.Equal(blob[:len(indexMagic)], indexMagic) {
		return nil, fmt.Errorf("where: %s is not a name index", path)
	}
	off := len(indexMagic)
	count := int(binary.LittleEndian.Uint32(blob[off:]))
	off += 4
	readStr := func() string {
		n := int(binary.LittleEndian.Uint32(blob[off:]))
		off += 4
		s := string(blob[off : off+n])
		off += n
		return s
	}
	readF64 := func() float64 {
		v := float64FromBits(binary.LittleEndian.Uint64(blob[off:]))
		off += 8
		return v
	}
	idx := &NameIndex{blob: blob, release: readStr()}
	idx.entries = make([]indexEntry, 0, count)
	for i := 0; i < count && off < len(blob); i++ {
		e := indexEntry{norm: readStr(), name: readStr(), subtype: readStr(), country: readStr(), id: readStr()}
		e.lon, e.lat = readF64(), readF64()
		idx.entries = append(idx.entries, e)
	}
	// Lookup binary-searches, so an index that is not sorted (hand-written, or
	// from an older build) must be fixed rather than silently returning nothing.
	sorted := true
	for i := 1; i < len(idx.entries); i++ {
		if idx.entries[i-1].norm > idx.entries[i].norm {
			sorted = false
			break
		}
	}
	if !sorted {
		sort.Slice(idx.entries, func(i, j int) bool { return idx.entries[i].norm < idx.entries[j].norm })
	}
	return idx, nil
}

// Release is the release the index was built from.
func (n *NameIndex) Release() string { return n.release }

// Len is the number of indexed divisions.
func (n *NameIndex) Len() int { return len(n.entries) }

// Lookup finds divisions whose name matches the query, best matches first:
// exact, then prefix, then substring, and finally a one-or-two-character
// spelling correction (Overture spells "Kuthuparamba" as "Koothuparamba", and
// people will type it both ways).
func (n *NameIndex) Lookup(query string, limit int) []indexEntry {
	q := normalizeName(query)
	if q == "" {
		return nil
	}
	if limit <= 0 {
		limit = 10
	}
	var exact, prefix, contains []indexEntry

	// Exact and prefix matches live together in the sorted slice.
	start := sort.Search(len(n.entries), func(i int) bool { return n.entries[i].norm >= q })
	for i := start; i < len(n.entries) && strings.HasPrefix(n.entries[i].norm, q); i++ {
		if n.entries[i].norm == q {
			exact = append(exact, n.entries[i])
		} else {
			prefix = append(prefix, n.entries[i])
		}
		if len(exact)+len(prefix) >= limit*4 {
			break
		}
	}
	out := append(exact, prefix...)
	if len(out) >= limit {
		return dedupe(out, limit)
	}

	// Substring matches can be anywhere in the slice.
	for _, e := range n.entries {
		if len(contains) >= limit && len(out)+len(contains) >= limit*2 {
			break
		}
		if strings.Contains(e.norm, q) {
			contains = append(contains, e)
		}
	}
	out = append(out, contains...)
	if len(out) >= limit {
		return dedupe(out, limit)
	}

	// Nothing matched: allow a small spelling correction, but only for a single
	// word. "Kuthuparamba" should find "Koothuparamba"; "South Redlands" must
	// not quietly come back as "South Hedland".
	if len(out) == 0 && !strings.Contains(q, " ") {
		out = append(out, n.nearMisses(q, limit)...)
	}
	return dedupe(out, limit)
}

// dedupe drops repeated divisions (the same name at the same point appears more
// than once in the data) and enforces the limit.
func dedupe(in []indexEntry, limit int) []indexEntry {
	seen := map[string]bool{}
	var out []indexEntry // a fresh slice: in must not be written while it is read
	for _, e := range in {
		key := fmt.Sprintf("%s|%.4f|%.4f", e.norm, e.lat, e.lon)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, e)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// nearMisses finds names within a small edit distance of the query, which is
// what catches "Kuthuparamba" for "Koothuparamba" or "Redland" for "Redlands".
func (n *NameIndex) nearMisses(q string, want int) []indexEntry {
	if len(q) < 4 || want <= 0 {
		return nil
	}
	maxDist := 1
	if len(q) >= 7 {
		maxDist = 2
	}
	type scored struct {
		e indexEntry
		d int
	}
	var hits []scored
	for _, e := range n.entries {
		if len(e.norm) < len(q)-maxDist || len(e.norm) > len(q)+maxDist {
			continue
		}
		if d, ok := editDistance(q, e.norm, maxDist); ok {
			hits = append(hits, scored{e: e, d: d})
			if len(hits) >= want*8 {
				break
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].d != hits[j].d {
			return hits[i].d < hits[j].d
		}
		return rankOf(hits[i].e.subtype) < rankOf(hits[j].e.subtype)
	})
	out := make([]indexEntry, 0, want)
	for i, h := range hits {
		if i == want {
			break
		}
		out = append(out, h.e)
	}
	return out
}

// editDistance reports the Levenshtein distance between a and b when it is at
// most max, giving up early once that becomes impossible.
func editDistance(a, b string, max int) (int, bool) {
	if a == b {
		return 0, true
	}
	if abs(len(a)-len(b)) > max {
		return 0, false
	}
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	cur := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		best := cur[0]
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = minInt(minInt(prev[j]+1, cur[j-1]+1), prev[j-1]+cost)
			if cur[j] < best {
				best = cur[j]
			}
		}
		if best > max {
			return 0, false
		}
		prev, cur = cur, prev
	}
	if prev[len(br)] > max {
		return 0, false
	}
	return prev[len(br)], true
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func normalizeName(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch r {
		case ' ', '\t', '\n', '-', '_', '.', ',':
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func putU32(b *bytes.Buffer, v uint32) {
	var x [4]byte
	binary.LittleEndian.PutUint32(x[:], v)
	b.Write(x[:])
}

func putStr(b *bytes.Buffer, s string) {
	putU32(b, uint32(len(s)))
	b.WriteString(s)
}
