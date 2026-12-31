// Package pmtiles reads PMTiles v3 archives over HTTP range requests.
//
// Overture publishes one archive per theme (divisions, places, addresses) at
// tiles.overturemaps.org. A point lookup costs a few KB of directory plus one
// tile, which is orders of magnitude less than the equivalent parquet row
// groups.
package pmtiles

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"sort"
)

// Compression and tile type codes from the spec.
const (
	CompressionUnknown = 0
	CompressionNone    = 1
	CompressionGzip    = 2
	CompressionBrotli  = 3
	CompressionZstd    = 4

	TileTypeUnknown = 0
	TileTypeMVT     = 1
	TileTypePNG     = 2
	TileTypeJPEG    = 3
	TileTypeWebP    = 4
	TileTypeAVIF    = 5
)

// Header is the 127-byte archive header.
type Header struct {
	RootDirOffset, RootDirLength                   uint64
	MetadataOffset, MetadataLength                 uint64
	LeafDirsOffset, LeafDirsLength                 uint64
	TileDataOffset, TileDataLength                 uint64
	AddressedTiles                                 uint64
	TileEntries, TileContents                      uint64
	Clustered                                      bool
	InternalCompression, TileCompression, TileType byte
	MinZoom, MaxZoom                               byte
	MinLon, MinLat, MaxLon, MaxLat                 float64
	CenterZoom                                     byte
	CenterLon, CenterLat                           float64
}

// Entry is one directory entry.
type Entry struct {
	TileID    uint64
	RunLength uint64 // 0 means "the tile data is in a leaf directory"
	Offset    uint64
	Length    uint64
}

// Archive is an opened PMTiles file.
type Archive struct {
	at   io.ReaderAt
	size int64
	H    Header
	root []Entry
	// Debug, when set, receives one line per directory descent.
	Debug func(format string, args ...any)
}

func (a *Archive) debugf(format string, args ...any) {
	if a.Debug != nil {
		a.Debug(format, args...)
	}
}

// Open reads and validates the header and root directory.
func Open(at io.ReaderAt, size int64) (*Archive, error) {
	hdr := make([]byte, 127)
	if _, err := at.ReadAt(hdr, 0); err != nil {
		return nil, fmt.Errorf("pmtiles: header: %w", err)
	}
	if !bytes.Equal(hdr[0:7], []byte("PMTiles")) || hdr[7] != 3 {
		return nil, fmt.Errorf("pmtiles: not a v3 archive")
	}
	u64 := func(off int) uint64 { return binary.LittleEndian.Uint64(hdr[off:]) }
	i32 := func(off int) int32 { return int32(binary.LittleEndian.Uint32(hdr[off:])) }
	h := Header{
		RootDirOffset: u64(8), RootDirLength: u64(16),
		MetadataOffset: u64(24), MetadataLength: u64(32),
		LeafDirsOffset: u64(40), LeafDirsLength: u64(48),
		TileDataOffset: u64(56), TileDataLength: u64(64),
		AddressedTiles: u64(72), TileEntries: u64(80), TileContents: u64(88),
		Clustered:           hdr[96] != 0,
		InternalCompression: hdr[97],
		TileCompression:     hdr[98],
		TileType:            hdr[99],
		MinZoom:             hdr[100], MaxZoom: hdr[101],
		MinLon: float64(i32(102)) / 1e7, MinLat: float64(i32(106)) / 1e7,
		MaxLon: float64(i32(110)) / 1e7, MaxLat: float64(i32(114)) / 1e7,
		CenterZoom: hdr[118],
		CenterLon:  float64(i32(119)) / 1e7, CenterLat: float64(i32(123)) / 1e7,
	}
	if h.RootDirOffset+h.RootDirLength > uint64(size) {
		return nil, fmt.Errorf("pmtiles: root directory outside the file")
	}
	a := &Archive{at: at, size: size, H: h}
	root, err := a.directory(h.RootDirOffset, h.RootDirLength)
	if err != nil {
		return nil, err
	}
	a.root = root
	return a, nil
}

// Root exposes the root directory, for diagnostics.
func (a *Archive) Root() []Entry { return a.root }

// TileID is the archive's index for a z/x/y tile: the cumulative length of the
// Hilbert curves of every shallower zoom, plus this tile's position on the
// curve at its own zoom. (The spec says "cumulative position on the series of
// Hilbert curves"; it is not the z-order index that is easy to assume.)
func TileID(z, x, y uint32) uint64 {
	var acc uint64
	for i := uint32(0); i < z; i++ {
		acc += uint64(1) << (2 * i)
	}
	return acc + hilbertDistance(uint32(1)<<z, x, y)
}

// hilbertDistance is the standard xy2d conversion for a 2^n grid.
func hilbertDistance(n, x, y uint32) uint64 {
	var d uint64
	for s := n / 2; s > 0; s /= 2 {
		var rx, ry uint32
		if x&s > 0 {
			rx = 1
		}
		if y&s > 0 {
			ry = 1
		}
		d += uint64(s) * uint64(s) * uint64((3*rx)^ry)
		// rotate
		if ry == 0 {
			if rx == 1 {
				x = n - 1 - x
				y = n - 1 - y
			}
			x, y = y, x
		}
	}
	return d
}

// HilbertXY is the inverse, used by tests.
func HilbertXY(z uint32, d uint64) (x, y uint32) {
	n := uint32(1) << z
	var t uint64 = d
	for s := uint32(1); s < n; s *= 2 {
		rx := uint32((t / 2) & 1)
		ry := uint32((t ^ uint64(rx)) & 1)
		if ry == 0 {
			if rx == 1 {
				x = s - 1 - x
				y = s - 1 - y
			}
			x, y = y, x
		}
		x += s * rx
		y += s * ry
		t /= 4
	}
	return x, y
}

// ZXYFor returns the tile containing a lon/lat at a zoom.
func ZXYFor(lon, lat float64, z uint32) (x, y uint32) {
	n := float64(uint32(1) << z)
	lat = max(-85.05112878, min(85.05112878, lat))
	xf := (lon + 180) / 360 * n
	rad := lat * 3.141592653589793 / 180
	yf := (1 - lnSecTan(rad)/3.141592653589793) / 2 * n
	return clampTile(xf, n), clampTile(yf, n)
}

func clampTile(f, n float64) uint32 {
	if f < 0 {
		f = 0
	}
	if f >= n {
		f = n - 1
	}
	return uint32(f)
}

// Tile returns a decompressed tile, or nil if the archive has none.
func (a *Archive) Tile(z, x, y uint32) ([]byte, error) {
	if z < uint32(a.H.MinZoom) || z > uint32(a.H.MaxZoom) {
		return nil, nil
	}
	id := TileID(z, x, y)
	dir := a.root
	for level := 0; ; level++ {
		e, ok := find(dir, id)
		if !ok {
			a.debugf("z%d/%d/%d id %d: no entry at level %d (%d entries)", z, x, y, id, level, len(dir))
			return nil, nil
		}
		a.debugf("z%d/%d/%d id %d level %d: entry tile=%d run=%d off=%d len=%d", z, x, y, id, level, e.TileID, e.RunLength, e.Offset, e.Length)
		if level > 4 {
			return nil, fmt.Errorf("pmtiles: directory descent too deep")
		}
		if e.RunLength > 0 {
			if e.Length == 0 {
				return nil, nil
			}
			raw, err := a.read(a.H.TileDataOffset+e.Offset, e.Length)
			if err != nil {
				return nil, err
			}
			return a.decompress(raw, a.H.TileCompression)
		}
		leaf, err := a.directory(a.H.LeafDirsOffset+e.Offset, e.Length)
		if err != nil {
			return nil, err
		}
		dir = leaf
	}
}

func find(entries []Entry, id uint64) (Entry, bool) {
	i := sort.Search(len(entries), func(i int) bool { return entries[i].TileID > id })
	if i == 0 {
		return Entry{}, false
	}
	e := entries[i-1]
	if e.RunLength == 0 {
		// A leaf-directory entry covers every id from its TileID up to the next
		// entry's, so the descent condition is simply "this is the last entry at
		// or below the wanted id".
		return e, true
	}
	if id < e.TileID+e.RunLength {
		return e, true
	}
	return Entry{}, false
}

func (a *Archive) directory(offset, length uint64) ([]Entry, error) {
	if length == 0 {
		return nil, nil
	}
	raw, err := a.read(offset, length)
	if err != nil {
		return nil, err
	}
	b, err := a.decompress(raw, a.H.InternalCompression)
	if err != nil {
		return nil, err
	}
	return decodeDirectory(b)
}

func (a *Archive) read(off, n uint64) ([]byte, error) {
	if off+n > uint64(a.size) {
		return nil, fmt.Errorf("pmtiles: read past end of file")
	}
	buf := make([]byte, n)
	if _, err := a.at.ReadAt(buf, int64(off)); err != nil {
		return nil, err
	}
	return buf, nil
}

func (a *Archive) decompress(b []byte, codec byte) ([]byte, error) {
	switch codec {
	case CompressionNone:
		return b, nil
	case CompressionGzip:
		r, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return io.ReadAll(r)
	default:
		return nil, fmt.Errorf("pmtiles: unsupported compression %d", codec)
	}
}

func decodeDirectory(b []byte) ([]Entry, error) {
	d := &varints{b: b}
	n := d.u64()
	if d.err != nil {
		return nil, d.err
	}
	if n > uint64(len(b)) {
		return nil, fmt.Errorf("pmtiles: directory claims %d entries", n)
	}
	out := make([]Entry, n)
	var last uint64
	for i := range out {
		last += d.u64()
		out[i].TileID = last
	}
	for i := range out {
		out[i].RunLength = d.u64()
	}
	for i := range out {
		out[i].Length = d.u64()
	}
	for i := range out {
		v := d.u64()
		if v == 0 {
			if i > 0 {
				out[i].Offset = out[i-1].Offset + out[i-1].Length
			}
		} else {
			out[i].Offset = v - 1
		}
	}
	return out, d.err
}

type varints struct {
	b   []byte
	i   int
	err error
}

func (v *varints) u64() uint64 {
	var out uint64
	var shift uint
	for {
		if v.i >= len(v.b) {
			v.err = io.ErrUnexpectedEOF
			return 0
		}
		c := v.b[v.i]
		v.i++
		out |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return out
		}
		shift += 7
		if shift > 63 {
			v.err = fmt.Errorf("pmtiles: varint overflow")
			return 0
		}
	}
}

func lnSecTan(rad float64) float64 {
	// ln(tan(x) + sec(x)), the Web Mercator y term, without importing more math.
	s := sin(rad)
	c := cos(rad)
	if c <= 0 {
		return 0
	}
	return log(1/c + s/c)
}
