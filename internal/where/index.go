package where

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/jasonbot/where-am-i/internal/geo"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/parquet-go/parquet-go"
)

// The division name index is one pass over the divisions theme, keeping the
// coarse levels people geocode by name, in a file laid out so that loading it
// costs almost nothing:
//
//	header   magic, count, offsets, release
//	records  32 bytes each, sorted by normalized name
//	blob     the strings the records point into
//
// Records are fixed size, so the loader slices the mapping instead of walking
// 3.58 M entries and building a slice of structs. Lookups binary-search the
// table and only touch the pages they need.

var indexMagic = []byte("WAYIDX5\n")

// recSize is the on-disk size of one record: 4 uint32 offsets and 2 float64s.
const recSize = 32

// indexSubtypes are the levels a name search answers with.
var indexSubtypes = map[string]bool{
	"country": true, "dependency": true, "region": true, "macroregion": true,
	"macrocounty": true, "county": true, "localadmin": true, "locality": true,
}

// indexEntry is one record while building.
type indexEntry struct {
	norm, name           string
	subtype, country, id string
	lon, lat             float64
	// population breaks ties between same-named divisions: there are twelve
	// places called Oakland, and the one with 440k people is the one people mean.
	population int64
	// loc holds the names in the languages the index was built with, keyed by
	// the exact tag Overture used ("ml", "zh-Hans").
	loc map[string]string
}

// rec is one record as read from the file.
type rec struct {
	norm, name, meta, loc uint32
	lon, lat              float64
}

// NameIndex is a mapped division name index.
type NameIndex struct {
	blob     []byte
	recsOff  int
	count    int
	release  string
	triBase  int // start of the trigram section (count + table + postings)
	triCount int // number of distinct trigrams
}

// IndexPath is where a release's index lives.
func IndexPath(dir, release string) string {
	return filepath.Join(dir, "index", "divisions-"+release+".idx")
}

// ------------------------------- building ---------------------------------

// BuildNameIndex streams the divisions theme and writes the index. Each row
// group is scanned at most once ever: its entries are cached as a part file, so
// a build that is interrupted resumes instead of starting over. langs are the
// language tags to keep localized names for (nil keeps only the primary name).
func (s *Service) BuildNameIndex(path, release string, langs []string, progress func(done, total int)) (int, error) {
	// The catalogue this service was built with decides which release's files
	// are read, so a release the caller names but the catalogue is not reading
	// cannot be honoured: the index would hold the current release's divisions
	// under another release's name.
	if cur, err := s.Cat.Latest(); err != nil {
		return 0, err
	} else if release != "" && release != cur {
		return 0, fmt.Errorf("cannot index release %s: this service reads %s", release, cur)
	}
	items, err := s.Cat.Items("divisions", "division")
	if err != nil {
		return 0, err
	}
	partDir := path + ".parts"
	if err := os.MkdirAll(partDir, 0o755); err != nil {
		return 0, err
	}
	// A part built with different languages than asked for is not reusable.
	stamp := strings.Join(langs, ",")
	if b, err := os.ReadFile(filepath.Join(partDir, "LANGUAGES")); err == nil && strings.TrimSpace(string(b)) != stamp {
		_ = os.RemoveAll(partDir)
		_ = os.MkdirAll(partDir, 0o755)
	}
	_ = os.WriteFile(filepath.Join(partDir, "LANGUAGES"), []byte(stamp+"\n"), 0o644)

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
				entries, err := scanDivisionRowGroup(j.d, j.rg, langs)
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
		for i := 0; i < idx.Len(); i++ {
			r := idx.at(i)
			e := indexEntry{
				norm: idx.Norm(r), name: idx.Name(r), subtype: idx.Subtype(r),
				country: idx.Country(r), id: idx.ID(r), lon: r.lon, lat: r.lat,
				population: idx.Population(r),
			}
			if loc := idx.LocalizedAll(r); len(loc) > 0 {
				e.loc = loc
			}
			all = append(all, e)
		}
	}
	if err := writeIndex(path, release, all); err != nil {
		return 0, err
	}
	_ = os.RemoveAll(partDir)
	return len(all), nil
}

// scanDivisionRowGroup reads one row group's coarse divisions.
func scanDivisionRowGroup(d *overture.Dataset, rgIdx int, langs []string) ([]indexEntry, error) {
	proj, err := d.Project("id", "subtype", "names.primary", "country", "geometry", "population")
	if err != nil {
		return nil, err
	}
	keyIdx, valIdx := -1, -1
	if len(langs) > 0 {
		if err := proj.AddMulti(d, "names.common.key_value.key", "names.common.key_value.value"); err != nil {
			return nil, err
		}
		keyIdx = proj.MultiIndex("names.common.key_value.key")
		valIdx = proj.MultiIndex("names.common.key_value.value")
	}
	var out []indexEntry
	err = overture.ScanMulti(d.RowGroup(rgIdx), proj, func(v []parquet.Value, reps [][]parquet.Value) {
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
		e := indexEntry{
			norm: normalizeName(name), name: name, subtype: sub,
			country: str(v[3]), id: str(v[0]), lon: lon, lat: lat,
			population: int64(v[5].Int32()),
		}
		if keyIdx >= 0 && keyIdx < len(reps) && valIdx < len(reps) {
			keys, vals := reps[keyIdx], reps[valIdx]
			n := len(keys)
			if len(vals) < n {
				n = len(vals)
			}
			for i := 0; i < n; i++ {
				tag := strings.ToLower(keys[i].String())
				if !wantsLanguage(langs, tag) {
					continue
				}
				if e.loc == nil {
					e.loc = map[string]string{}
				}
				if _, dup := e.loc[tag]; !dup {
					e.loc[tag] = vals[i].String()
				}
			}
		}
		out = append(out, e)
	})
	return out, err
}

// wantsLanguage reports whether tag is one of the requested languages (or a
// parent of one, so asking for ml-in keeps ml).
func wantsLanguage(langs []string, tag string) bool {
	for _, w := range langs {
		w = strings.ToLower(strings.ReplaceAll(w, "_", "-"))
		if tag == w || strings.HasPrefix(w, tag+"-") || strings.HasPrefix(tag, w+"-") {
			return true
		}
	}
	return false
}

// writeIndex serializes entries: header, fixed-size records sorted by name, blob.
func writeIndex(path, release string, entries []indexEntry) error {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].norm != entries[j].norm {
			return entries[i].norm < entries[j].norm
		}
		// Crowds first: Portland, Oregon (650k) is the Portland people mean,
		// ahead of the parish in Jamaica, whatever the admin level says.
		if entries[i].population != entries[j].population {
			return entries[i].population > entries[j].population
		}
		return rankOf(entries[i].subtype) < rankOf(entries[j].subtype)
	})

	// The string blob starts after the records, so offsets depend on the count.
	headerLen := len(indexMagic) + 6*4 + len(release)
	recsOff := (headerLen + 7) &^ 7
	blobOff := recsOff + len(entries)*recSize

	var blob bytes.Buffer
	addStr := func(s string) uint32 {
		off := uint32(blobOff + blob.Len())
		putU32(&blob, uint32(len(s)))
		blob.WriteString(s)
		return off
	}

	recs := make([]byte, len(entries)*recSize)
	for i, e := range entries {
		meta := e.subtype + "\x00" + e.country + "\x00" + e.id + "\x00" + strconv.FormatInt(e.population, 10)
		var locOff uint32
		if len(e.loc) > 0 {
			var parts []string
			for k, v := range e.loc {
				parts = append(parts, k+"\x1f"+v)
			}
			sort.Strings(parts)
			locOff = addStr(strings.Join(parts, "\x1e"))
		}
		r := rec{
			norm: addStr(e.norm), name: addStr(e.name), meta: addStr(meta), loc: locOff,
			lon: e.lon, lat: e.lat,
		}
		encodeRec(recs[i*recSize:], r)
	}

	// Trigram table for the fallback lookups.
	keys, postings := buildTrigrams(entries)
	tris := writeTrigrams(keys, postings)
	triOff := blobOff + blob.Len()

	var buf bytes.Buffer
	buf.Write(indexMagic)
	putU32(&buf, uint32(len(entries)))
	putU32(&buf, uint32(recsOff))
	putU32(&buf, uint32(blobOff))
	putU32(&buf, uint32(triOff))
	putU32(&buf, uint32(len(keys)))
	putU32(&buf, uint32(len(release)))
	buf.WriteString(release)
	for buf.Len() < recsOff {
		buf.WriteByte(0)
	}
	buf.Write(recs)
	buf.Write(blob.Bytes())
	buf.Write(tris)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func encodeRec(b []byte, r rec) {
	binary.LittleEndian.PutUint32(b[0:], r.norm)
	binary.LittleEndian.PutUint32(b[4:], r.name)
	binary.LittleEndian.PutUint32(b[8:], r.meta)
	binary.LittleEndian.PutUint32(b[12:], r.loc)
	binary.LittleEndian.PutUint64(b[16:], doubleBits(r.lon))
	binary.LittleEndian.PutUint64(b[24:], doubleBits(r.lat))
}

func decodeRec(b []byte) rec {
	return rec{
		norm: binary.LittleEndian.Uint32(b[0:]),
		name: binary.LittleEndian.Uint32(b[4:]),
		meta: binary.LittleEndian.Uint32(b[8:]),
		loc:  binary.LittleEndian.Uint32(b[12:]),
		lon:  float64FromBits(binary.LittleEndian.Uint64(b[16:])),
		lat:  float64FromBits(binary.LittleEndian.Uint64(b[24:])),
	}
}

// ------------------------------- loading ----------------------------------

// LoadNameIndex maps an index file. Nothing is parsed: the record table is
// sliced and the strings are read on demand, so a lookup touches only the pages
// it needs.
func LoadNameIndex(path string) (*NameIndex, error) {
	blob, err := mapFile(path)
	if err != nil {
		return nil, err
	}
	if len(blob) < len(indexMagic)+24 || !bytes.Equal(blob[:len(indexMagic)], indexMagic) {
		return nil, fmt.Errorf("where: %s is not a name index", path)
	}
	off := len(indexMagic)
	count := int(binary.LittleEndian.Uint32(blob[off:]))
	recsOff := int(binary.LittleEndian.Uint32(blob[off+4:]))
	triOff := int(binary.LittleEndian.Uint32(blob[off+12:]))
	triCount := int(binary.LittleEndian.Uint32(blob[off+16:]))
	relLen := int(binary.LittleEndian.Uint32(blob[off+20:]))
	relOff := off + 24
	if recsOff < 0 || recsOff+count*recSize > len(blob) || relOff+relLen > len(blob) ||
		triOff < 0 || triOff+4+triCount*triEntry > len(blob) {
		return nil, fmt.Errorf("where: %s is truncated or corrupt", path)
	}
	return &NameIndex{
		blob:     blob,
		recsOff:  recsOff,
		count:    count,
		release:  sliceStr(blob[relOff : relOff+relLen]),
		triBase:  triOff,
		triCount: triCount,
	}, nil
}

// at decodes record i.
func (n *NameIndex) at(i int) rec {
	return decodeRec(n.blob[n.recsOff+i*recSize:])
}

// strAt reads a length-prefixed string out of the mapping without copying.
func (n *NameIndex) strAt(off uint32) string {
	i := int(off)
	l := int(binary.LittleEndian.Uint32(n.blob[i:]))
	return sliceStr(n.blob[i+4 : i+4+l])
}

// Norm is the normalized primary name, what Lookup sorts and matches on.
func (n *NameIndex) Norm(r rec) string { return n.strAt(r.norm) }

// Name is the display name.
func (n *NameIndex) Name(r rec) string { return n.strAt(r.name) }

// Subtype, Country and ID come out of the packed metadata string.
func (n *NameIndex) Subtype(r rec) string { return n.meta(r, 0) }
func (n *NameIndex) Country(r rec) string { return n.meta(r, 1) }
func (n *NameIndex) ID(r rec) string      { return n.meta(r, 2) }

// Population is the division's population, 0 when Overture has none.
func (n *NameIndex) Population(r rec) int64 {
	p, _ := strconv.ParseInt(n.meta(r, 3), 10, 64)
	return p
}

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

// LocalizedAll returns every stored localized name, keyed by tag.
func (n *NameIndex) LocalizedAll(r rec) map[string]string {
	if r.loc == 0 {
		return nil
	}
	s := n.strAt(r.loc)
	if s == "" {
		return nil
	}
	out := map[string]string{}
	for _, pair := range strings.Split(s, "\x1e") {
		if tag, val, ok := strings.Cut(pair, "\x1f"); ok && tag != "" {
			out[tag] = val
		}
	}
	return out
}

// Localized picks the name for one of the wanted languages, with the same
// fallback rules the tiles use: exact tag, then parents, then any subtag of the
// same language.
func (n *NameIndex) Localized(r rec, langs []string) (string, string) {
	loc := n.LocalizedAll(r)
	if len(loc) == 0 {
		return "", ""
	}
	for _, w := range langs {
		w = strings.ToLower(strings.ReplaceAll(w, "_", "-"))
		for tag := w; tag != ""; tag = parentTag(tag) {
			if v, ok := loc[tag]; ok && v != "" {
				return v, tag
			}
		}
	}
	for _, w := range langs {
		base := w
		if i := strings.IndexByte(base, '-'); i > 0 {
			base = base[:i]
		}
		best, bestTag := "", ""
		for tag, v := range loc {
			if v == "" || !(tag == base || strings.HasPrefix(tag, base+"-")) {
				continue
			}
			if best == "" || len(tag) < len(bestTag) || (len(tag) == len(bestTag) && tag < bestTag) {
				best, bestTag = v, tag
			}
		}
		if best != "" {
			return best, bestTag
		}
	}
	return "", ""
}

// Lon, Lat are the record's coordinates.
func (n *NameIndex) Lon(r rec) float64 { return r.lon }
func (n *NameIndex) Lat(r rec) float64 { return r.lat }

// Release is the release the index was built from.
func (n *NameIndex) Release() string { return n.release }

// Len is the number of indexed divisions.
func (n *NameIndex) Len() int { return n.count }

// ------------------------------- lookup -----------------------------------

// Lookup finds divisions whose name matches the query, best matches first:
// exact, then prefix, then substring, then the stored localized names, and
// finally a one-or-two-character spelling correction.
func (n *NameIndex) Lookup(query string, limit int) []rec {
	dbg := os.Getenv("WHEREAMI_IDXDEBUG") != ""
	t0 := time.Now()
	q := normalizeName(query)
	if q == "" {
		return nil
	}
	if limit <= 0 {
		limit = 10
	}
	var exact, prefix, contains []rec

	start := sort.Search(n.count, func(i int) bool { return n.Norm(n.at(i)) >= q })
	for i := start; i < n.count; i++ {
		norm := n.Norm(n.at(i))
		if !strings.HasPrefix(norm, q) {
			break
		}
		if norm == q {
			exact = append(exact, n.at(i))
		} else {
			prefix = append(prefix, n.at(i))
		}
		if len(exact)+len(prefix) >= limit*4 {
			break
		}
	}
	out := append(exact, prefix...)
	if dbg {
		fmt.Fprintf(os.Stderr, "idx: exact+prefix %d hits in %v\n", len(out), time.Since(t0))
	}
	if len(out) >= limit {
		return n.dedupe(out, limit)
	}
	tc := time.Now()
	cands := n.candidates(q)
	if dbg {
		fmt.Fprintf(os.Stderr, "idx: candidates %d in %v\n", len(cands), time.Since(tc))
	}

	// Substring and localized names come out of the trigram table, so neither
	// has to read the whole blob.
	for _, id := range cands {
		if len(contains) >= limit*2 {
			break
		}
		r := n.at(int(id))
		if n.matchesSubstring(r, q) {
			contains = append(contains, r)
		}
	}
	out = append(out, contains...)
	if len(out) >= limit {
		return n.dedupe(out, limit)
	}

	// Still nothing: allow a small spelling correction, but only for one word.
	if len(out) == 0 && !strings.Contains(q, " ") {
		tf := time.Now()
		out = append(out, n.nearMisses(q, limit)...)
		if dbg {
			fmt.Fprintf(os.Stderr, "idx: nearMisses %d hits in %v\n", len(out), time.Since(tf))
		}
	}
	return n.dedupe(out, limit)
}

// dedupe drops repeated divisions and enforces the limit.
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

// matchesSubstring reports whether any of a record's names contain q.
func (n *NameIndex) matchesSubstring(r rec, q string) bool {
	if strings.Contains(n.Norm(r), q) {
		return true
	}
	for _, v := range n.LocalizedAll(r) {
		if strings.Contains(normalizeName(v), q) {
			return true
		}
	}
	return false
}

// nearMisses finds names within a small edit distance of the query, starting
// from the trigram table instead of every record.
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
	// Pigeonhole: a name within maxDist edits of the query must contain one of
	// maxDist+1 disjoint pieces of the query verbatim, so each piece's trigram
	// candidates are a superset of the real matches. This keeps a single-word
	// misspelling from walking every trigram of a common fragment.
	// Verifying a candidate costs a page from the record table and a page from
	// the string blob, so the work is capped and the most selective pieces are
	// tried first: "kuth" before "amba".
	const maxCandidates = 4000
	type pieceCands struct {
		piece string
		ids   []uint32
	}
	var pieces []pieceCands
	for _, piece := range splitPieces(q, maxDist+1) {
		if len(piece) < 3 {
			continue
		}
		pieces = append(pieces, pieceCands{piece: piece, ids: n.candidates(piece)})
	}
	sort.Slice(pieces, func(i, j int) bool { return len(pieces[i].ids) < len(pieces[j].ids) })
	seen := map[uint32]bool{}
	budget := maxCandidates
	for _, pc := range pieces {
		if budget <= 0 {
			break
		}
		piece := pc.piece
		if os.Getenv("WHEREAMI_IDXDEBUG") != "" {
			fmt.Fprintf(os.Stderr, "  fuzzy piece %q: %d candidates\n", piece, len(pc.ids))
		}
		for _, id := range pc.ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			budget--
			if budget <= 0 {
				break
			}
			r := n.at(int(id))
			norm := n.Norm(r)
			if len(norm) < len(q)-maxDist || len(norm) > len(q)+maxDist {
				continue
			}
			if d, ok := editDistance(q, norm, maxDist); ok {
				hits = append(hits, scored{r: r, d: d})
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

// splitPieces cuts s into n roughly equal pieces.
func splitPieces(s string, n int) []string {
	if n < 1 || len(s) == 0 {
		return nil
	}
	size := len(s) / n
	if size == 0 {
		size = 1
	}
	var out []string
	for i := 0; i < len(s) && len(out) < n-1; i += size {
		out = append(out, s[i:minInt(i+size, len(s))])
	}
	if rest := len(s) - (n-1)*size; rest > 0 && len(out) < n {
		out = append(out, s[len(s)-rest:])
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
