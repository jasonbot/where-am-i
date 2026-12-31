package where

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"sort"
)

// A trigram table turns the slow lookups (substring, localized names, spelling
// correction) into candidate generation: find the rarest trigram of the query,
// walk its posting list, and verify the handful of candidates. Without it those
// lookups scan all 3.58 M records and pull the whole string blob through the
// page cache.
//
// Layout, after the string blob:
//
//	uint32 count
//	count × 16 bytes: key[3], pad, postingsCount, postingsOffset, postingsLength
//	postings: delta-varint record ids, ascending

const triEntry = 16

type triKey [3]byte

// trigramsOf returns the distinct trigrams of an already-normalized string.
func trigramsOf(s string) []triKey {
	if len(s) < 3 {
		return nil
	}
	seen := make(map[triKey]struct{}, len(s))
	out := make([]triKey, 0, len(s))
	for i := 0; i+3 <= len(s); i++ {
		k := triKey{s[i], s[i+1], s[i+2]}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	return out
}

// buildTrigrams accumulates posting lists for every record's names.
func buildTrigrams(entries []indexEntry) (keys []triKey, postings [][]uint32) {
	idx := map[triKey]int{}
	for id, e := range entries {
		add := func(s string) {
			for _, k := range trigramsOf(s) {
				slot, ok := idx[k]
				if !ok {
					slot = len(keys)
					idx[k] = slot
					keys = append(keys, k)
					postings = append(postings, nil)
				}
				postings[slot] = append(postings[slot], uint32(id))
			}
		}
		add(e.norm)
		for _, v := range e.loc {
			add(normalizeName(v))
		}
	}
	return keys, postings
}

// writeTrigrams serializes the table and returns it as bytes to append.
func writeTrigrams(keys []triKey, postings [][]uint32) []byte {
	order := make([]int, len(keys))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		ka, kb := keys[order[a]], keys[order[b]]
		return bytes.Compare(ka[:], kb[:]) < 0
	})

	// Postings go after the fixed table, so their offsets are known up front.
	tableLen := 4 + len(keys)*triEntry
	var body bytes.Buffer
	type placed struct{ off, length uint32 }
	at := make([]placed, len(keys))
	for _, slot := range order {
		start := body.Len()
		var prev uint32
		for _, id := range postings[slot] {
			putUvarint(&body, uint64(id-prev))
			prev = id
		}
		at[slot] = placed{off: uint32(tableLen + start), length: uint32(body.Len() - start)}
	}

	var buf bytes.Buffer
	putU32(&buf, uint32(len(keys)))
	for _, slot := range order {
		k := keys[slot]
		buf.Write(k[:])
		buf.WriteByte(0) // pad to 16
		putU32(&buf, uint32(len(postings[slot])))
		putU32(&buf, at[slot].off)
		putU32(&buf, at[slot].length)
	}
	buf.Write(body.Bytes())
	return buf.Bytes()
}

func putUvarint(b *bytes.Buffer, v uint64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	b.Write(tmp[:n])
}

// Tri table accessors on the loaded index.

// trigramEntry decodes table entry i.
func (n *NameIndex) trigramEntry(i int) (key triKey, count, off, length uint32) {
	b := n.blob[n.triBase+4+i*triEntry:]
	key = triKey{b[0], b[1], b[2]}
	count = binary.LittleEndian.Uint32(b[4:])
	off = binary.LittleEndian.Uint32(b[8:])
	length = binary.LittleEndian.Uint32(b[12:])
	return
}

// postingFor finds a trigram's posting list, if the table has it.
func (n *NameIndex) postingFor(k triKey) (count uint32, off uint32, length uint32, ok bool) {
	lo, hi := 0, n.triCount
	for lo < hi {
		mid := (lo + hi) / 2
		key, c, o, l := n.trigramEntry(mid)
		switch bytes.Compare(key[:], k[:]) {
		case 0:
			return c, o, l, true
		case -1:
			lo = mid + 1
		default:
			hi = mid
		}
	}
	return 0, 0, 0, false
}

// postings decodes one trigram's posting list.
func (n *NameIndex) postings(off, length uint32) []uint32 {
	b := n.blob[n.triBase+int(off):]
	end := int(length)
	out := make([]uint32, 0, end/2+1)
	var prev uint32
	for i := 0; i < end; {
		v, read := binary.Uvarint(b[i:])
		if read <= 0 {
			break
		}
		i += read
		prev += uint32(v)
		out = append(out, prev)
	}
	return out
}

// candidates returns record ids that may contain q: it intersects the two
// rarest trigram posting lists, which keeps a common fragment (a Malayalam
// "കൂ" appears in thousands of names) from turning into thousands of record
// lookups. The caller still verifies each candidate.
func (n *NameIndex) candidates(q string) []uint32 {
	tris := trigramsOf(normalizeName(q))
	if len(tris) == 0 || n.triCount == 0 {
		return nil
	}
	type list struct {
		count     uint32
		off, size uint32
	}
	var lists []list
	for _, k := range tris {
		c, o, l, ok := n.postingFor(k)
		if !ok {
			return nil // a trigram nobody has: no record can match
		}
		lists = append(lists, list{count: c, off: o, size: l})
	}
	sort.Slice(lists, func(i, j int) bool { return lists[i].count < lists[j].count })
	if os.Getenv("WHEREAMI_IDXDEBUG") != "" {
		names := ""
		for _, k := range tris {
			if c, _, _, ok := n.postingFor(k); ok {
				names += fmt.Sprintf("%q=%d ", string(k[:]), c)
			}
		}
		fmt.Fprintf(os.Stderr, "  cand %q: %s (rarest %d)\n", q, names, lists[0].count)
	}
	first := n.postings(lists[0].off, lists[0].size)
	if len(lists) == 1 {
		return first
	}
	// Both lists ascend by record id, so the intersection is a merge.
	second := n.postings(lists[1].off, lists[1].size)
	out := make([]uint32, 0, len(first)/2+1)
	for i, j := 0, 0; i < len(first) && j < len(second); {
		switch {
		case first[i] == second[j]:
			out = append(out, first[i])
			i++
			j++
		case first[i] < second[j]:
			i++
		default:
			j++
		}
	}
	return out
}
