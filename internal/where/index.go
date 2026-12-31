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
	"unsafe"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/jscheier/where-am-i/internal/overture"
	"github.com/parquet-go/parquet-go"
)

// The division name index is one pass over the divisions theme, keeping the
// coarse levels people geocode by name, written as one sorted binary file so a
// name lookup is a binary search instead of a 586 MB scan.
//
// The file is mapped rather than read, and the in-memory records hold offsets
// into that mapping rather than strings: 3.58 M entries would otherwise cost
// ~340 MB of string headers alone.

var indexMagic = []byte("WAYIDX2\n") // v2 packs subtype/country/id and maps the file

// indexSubtypes are the levels a name search answers with.
var indexSubtypes = map[string]bool{
	"country": true, "dependency": true, "region": true, "macroregion": true,
	"macrocounty": true, "county": true, "localadmin": true, "locality": true,
}

// indexEntry is one record while building (strings, easy to write).
type indexEntry struct {
	norm, name           string
	subtype, country, id string
	lon, lat             float64
}

// rec is one record after loading: offsets into the mapped blob.
type rec struct {
	norm, name, meta uint32 // offsets of length-prefixed strings
	lon, lat         float64
}

// NameIndex is a loaded division name index.
type NameIndex struct {
	blob    []byte // mapped, never unmapped: strings point into it
	recs    []rec
	release string
}

// IndexPath is where a release's index lives.
func IndexPath(dir, release string) string {
	return filepath.Join(dir, "index", "divisions-"+release+".idx")
}

// ------------------------------- building ---------------------------------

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
		for _, r := range idx.recs {
			all = append(all, indexEntry{
				norm: idx.Norm(r), name: idx.Name(r), subtype: idx.Subtype(r),
				country: idx.Country(r), id: idx.ID(r), lon: r.lon, lat: r.lat,
			})
		}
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
		putStr(&buf, e.subtype+"\x00"+e.country+"\x00"+e.id)
		var f [8]byte
		binary.LittleEndian.PutUint64(f[:], doubleBits(e.lon))
		buf.Write(f[:])
		binary.LittleEndian.PutUint64(f[:], doubleBits(e.lat))
		buf.Write(f[:])
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ------------------------------- loading ----------------------------------

// LoadNameIndex maps an index file and records where each entry sits.
func LoadNameIndex(path string) (*NameIndex, error) {
	blob, err := mapFile(path)
	if err != nil {
		return nil, err
	}
	if len(blob) < len(indexMagic)+4 || !bytes.Equal(blob[:len(indexMagic)], indexMagic) {
		return nil, fmt.Errorf("where: %s is not a name index", path)
	}
	off := len(indexMagic)
	count := int(binary.LittleEndian.Uint32(blob[off:]))
	off += 4

	// release, then the records
	rlen := int(binary.LittleEndian.Uint32(blob[off:]))
	off += 4
	idx := &NameIndex{blob: blob, release: sliceStr(blob[off : off+rlen])}
	off += rlen

	idx.recs = make([]rec, 0, count)
	for i := 0; i < count && off+4 <= len(blob); i++ {
		var r rec
		r.norm = uint32(off)
		off = skipStr(blob, off)
		r.name = uint32(off)
		off = skipStr(blob, off)
		r.meta = uint32(off)
		off = skipStr(blob, off)
		r.lon = float64FromBits(binary.LittleEndian.Uint64(blob[off:]))
		off += 8
		r.lat = float64FromBits(binary.LittleEndian.Uint64(blob[off:]))
		off += 8
		idx.recs = append(idx.recs, r)
	}

	// Lookup binary-searches, so an index that is not sorted (hand-written, or
	// from an older build) must be fixed rather than silently returning nothing.
	sorted := true
	for i := 1; i < len(idx.recs); i++ {
		if idx.Norm(idx.recs[i-1]) > idx.Norm(idx.recs[i]) {
			sorted = false
			break
		}
	}
	if !sorted {
		sort.Slice(idx.recs, func(i, j int) bool { return idx.Norm(idx.recs[i]) < idx.Norm(idx.recs[j]) })
	}
	return idx, nil
}

// skipStr advances past a length-prefixed string.
func skipStr(blob []byte, off int) int {
	n := int(binary.LittleEndian.Uint32(blob[off:]))
	return off + 4 + n
}

// strAt reads a length-prefixed string out of the mapping without copying.
func (n *NameIndex) strAt(off uint32) string {
	i := int(off)
	l := int(binary.LittleEndian.Uint32(n.blob[i:]))
	return sliceStr(n.blob[i+4 : i+4+l])
}

// Norm is the normalized name, what Lookup compares against.
func (n *NameIndex) Norm(r rec) string { return n.strAt(r.norm) }

// Name is the display name.
func (n *NameIndex) Name(r rec) string { return n.strAt(r.name) }

// Subtype, Country and ID come out of the packed metadata string.
func (n *NameIndex) Subtype(r rec) string { return n.meta(r, 0) }
func (n *NameIndex) Country(r rec) string { return n.meta(r, 1) }
func (n *NameIndex) ID(r rec) string      { return n.meta(r, 2) }

func (n *NameIndex) meta(r rec, field int) string {
	if r.meta == 0 {
		return ""
	}
	s := n.strAt(r.meta)
	for i := 0; i < field; i++ {
		j := strings.IndexByte(s, 0)
		if j < 0 {
			return ""
		}
		s = s[j+1:]
	}
	if j := strings.IndexByte(s, 0); j >= 0 {
		return s[:j]
	}
	return s
}

// Lon, Lat are the record's coordinates.
func (n *NameIndex) Lon(r rec) float64 { return r.lon }
func (n *NameIndex) Lat(r rec) float64 { return r.lat }

// Release is the release the index was built from.
func (n *NameIndex) Release() string { return n.release }

// Len is the number of indexed divisions.
func (n *NameIndex) Len() int { return len(n.recs) }

// ------------------------------- lookup -----------------------------------

// Lookup finds divisions whose name matches the query, best matches first:
// exact, then prefix, then substring, and finally a one-or-two-character
// spelling correction (Overture spells "Kuthuparamba" as "Koothuparamba", and
// people will type it both ways).
func (n *NameIndex) Lookup(query string, limit int) []rec {
	q := normalizeName(query)
	if q == "" {
		return nil
	}
	if limit <= 0 {
		limit = 10
	}
	var exact, prefix, contains []rec

	start := sort.Search(len(n.recs), func(i int) bool { return n.Norm(n.recs[i]) >= q })
	for i := start; i < len(n.recs) && strings.HasPrefix(n.Norm(n.recs[i]), q); i++ {
		if n.Norm(n.recs[i]) == q {
			exact = append(exact, n.recs[i])
		} else {
			prefix = append(prefix, n.recs[i])
		}
		if len(exact)+len(prefix) >= limit*4 {
			break
		}
	}
	out := append(exact, prefix...)
	if len(out) >= limit {
		return n.dedupe(out, limit)
	}

	for _, r := range n.recs {
		if len(out)+len(contains) >= limit*2 {
			break
		}
		if strings.Contains(n.Norm(r), q) {
			contains = append(contains, r)
		}
	}
	out = append(out, contains...)
	if len(out) >= limit {
		return n.dedupe(out, limit)
	}

	// Nothing matched: allow a small spelling correction, but only for a single
	// word. "Kuthuparamba" should find "Koothuparamba"; "South Redlands" must
	// not quietly come back as "South Hedland".
	if len(out) == 0 && !strings.Contains(q, " ") {
		out = append(out, n.nearMisses(q, limit)...)
	}
	return n.dedupe(out, limit)
}

// dedupe drops repeated divisions (the same name at the same point appears more
// than once in the data) and enforces the limit.
func (n *NameIndex) dedupe(in []rec, limit int) []rec {
	seen := make(map[string]bool, len(in))
	var out []rec
	for _, r := range in {
		key := fmt.Sprintf("%s|%.4f|%.4f", n.Norm(r), r.lat, r.lon)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// nearMisses finds names within a small edit distance of the query.
func (n *NameIndex) nearMisses(q string, want int) []rec {
	if len(q) < 4 || want <= 0 {
		return nil
	}
	maxDist := 1
	if len(q) >= 7 {
		maxDist = 2
	}
	type scored struct {
		r rec
		d int
	}
	var hits []scored
	for _, r := range n.recs {
		norm := n.Norm(r)
		if len(norm) < len(q)-maxDist || len(norm) > len(q)+maxDist {
			continue
		}
		if d, ok := editDistance(q, norm, maxDist); ok {
			hits = append(hits, scored{r: r, d: d})
			if len(hits) >= want*8 {
				break
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].d != hits[j].d {
			return hits[i].d < hits[j].d
		}
		return rankOf(n.Subtype(hits[i].r)) < rankOf(n.Subtype(hits[j].r))
	})
	out := make([]rec, 0, want)
	for i, h := range hits {
		if i == want {
			break
		}
		out = append(out, h.r)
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

// sliceStr views bytes as a string without copying. The bytes must outlive the
// string, which is true here: they belong to a file mapping that is never
// unmapped.
func sliceStr(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(&b[0], len(b))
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
