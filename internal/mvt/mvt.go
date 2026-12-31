// Package mvt decodes Mapbox Vector Tiles: just enough protobuf, varints and
// geometry commands to turn a PMTiles tile into rings a point can be tested
// against.
package mvt

import (
	"errors"
	"fmt"
	"math"
)

// GeometryType is the MVT feature type.
type GeometryType uint32

// Feature types.
const (
	Unknown GeometryType = 0
	Point   GeometryType = 1
	Line    GeometryType = 2
	Polygon GeometryType = 3
)

// Feature is one tile feature with its geometry decoded into rings.
type Feature struct {
	ID     uint64
	Type   GeometryType
	Tags   []uint32 // key,value index pairs into the layer
	Rings  [][]Pt   // polygons: exterior, holes, then the next polygon
	Points []Pt     // points and lines, flattened
}

// Layer is one named layer of a tile.
type Layer struct {
	Name     string
	Extent   uint32
	Keys     []string
	Values   []Value
	Features []Feature
}

// Value is one decoded tag value.
type Value struct {
	S    string
	F    float64
	I    int64
	B    bool
	Kind byte // 's', 'f', 'i', 'b'
}

// Pt is a tile-space coordinate; divide by the layer extent for 0..1.
type Pt struct {
	X, Y int32
}

// Prop returns a feature property formatted as a string.
func (l *Layer) Prop(f Feature, key string) (string, bool) {
	for i := 0; i+1 < len(f.Tags); i += 2 {
		ki, vi := int(f.Tags[i]), int(f.Tags[i+1])
		if ki >= len(l.Keys) || vi >= len(l.Values) || l.Keys[ki] != key {
			continue
		}
		v := l.Values[vi]
		switch v.Kind {
		case 's':
			return v.S, true
		case 'i':
			return fmt.Sprint(v.I), true
		case 'f':
			return fmt.Sprint(v.F), true
		case 'b':
			return fmt.Sprint(v.B), true
		}
	}
	return "", false
}

var errTile = errors.New("mvt: malformed tile")

// Unmarshal decodes a raw, already decompressed MVT tile.
func Unmarshal(b []byte) ([]Layer, error) {
	var out []Layer
	err := scan(b, func(field, wire int, v uint64, sub []byte) error {
		if field == 3 && wire == 2 {
			l, err := decodeLayer(sub)
			if err != nil {
				return err
			}
			out = append(out, l)
		}
		return nil
	})
	return out, err
}

func decodeLayer(b []byte) (Layer, error) {
	var l Layer
	err := scan(b, func(field, wire int, v uint64, sub []byte) error {
		switch {
		case field == 1 && wire == 2:
			l.Name = string(sub)
		case field == 2 && wire == 2:
			f, err := decodeFeature(sub)
			if err != nil {
				return err
			}
			l.Features = append(l.Features, f)
		case field == 3 && wire == 2:
			l.Keys = append(l.Keys, string(sub))
		case field == 4 && wire == 2:
			val, err := decodeValue(sub)
			if err != nil {
				return err
			}
			l.Values = append(l.Values, val)
		case field == 5:
			l.Extent = uint32(v)
		}
		return nil
	})
	if l.Extent == 0 {
		l.Extent = 4096
	}
	return l, err
}

func decodeValue(b []byte) (Value, error) {
	var v Value
	err := scan(b, func(field, wire int, u uint64, sub []byte) error {
		switch field {
		case 1:
			v.Kind, v.S = 's', string(sub)
		case 2:
			v.Kind, v.F = 'f', float64(math.Float32frombits(uint32(u)))
		case 3:
			v.Kind, v.F = 'f', math.Float64frombits(u)
		case 4, 5:
			v.Kind, v.I = 'i', int64(u)
		case 6:
			v.Kind, v.I = 'i', int64(u>>1)^-int64(u&1)
		case 7:
			v.Kind, v.B = 'b', u != 0
		}
		return nil
	})
	return v, err
}

func decodeFeature(b []byte) (Feature, error) {
	var f Feature
	var geom []uint32
	err := scan(b, func(field, wire int, v uint64, sub []byte) error {
		switch field {
		case 1:
			f.ID = v
		case 3:
			f.Type = GeometryType(v)
		case 2:
			if wire == 2 {
				vals, err := packedU32(sub)
				if err != nil {
					return err
				}
				f.Tags = vals
			}
		case 4:
			if wire == 2 {
				vals, err := packedU32(sub)
				if err != nil {
					return err
				}
				geom = vals
			}
		}
		return nil
	})
	if err != nil {
		return f, err
	}
	decodeGeometry(&f, geom)
	return f, nil
}

// decodeGeometry turns MVT command integers into rings or points.
func decodeGeometry(f *Feature, g []uint32) {
	var x, y int32
	var ring []Pt
	flush := func() {
		if len(ring) > 0 {
			f.Rings = append(f.Rings, ring)
			ring = nil
		}
	}
	for i := 0; i < len(g); {
		cmd := int(g[i] & 7)    // command id is the low three bits
		count := int(g[i] >> 3) // the count is everything above them
		i++
		switch cmd {
		case 1, 2: // MoveTo, LineTo
			for c := 0; c < count && i+1 < len(g); c++ {
				x += unzig(g[i])
				y += unzig(g[i+1])
				i += 2
				pt := Pt{x, y}
				if cmd == 1 && f.Type == Polygon {
					flush()
				}
				if f.Type == Polygon || cmd == 2 {
					ring = append(ring, pt)
				} else {
					f.Points = append(f.Points, pt)
				}
			}
		case 7: // ClosePath
			flush()
		default:
			return
		}
	}
	flush()
}

func unzig(v uint32) int32 { return int32(v>>1) ^ -int32(v&1) }

func packedU32(b []byte) ([]uint32, error) {
	var out []uint32
	var cur uint64
	var shift uint
	for _, c := range b {
		cur |= uint64(c&0x7f) << shift
		if c < 0x80 {
			out = append(out, uint32(cur))
			cur, shift = 0, 0
			continue
		}
		shift += 7
		if shift > 35 {
			return nil, errTile
		}
	}
	return out, nil
}

// scan walks the protobuf fields of one message.
func scan(b []byte, fn func(field, wire int, v uint64, sub []byte) error) error {
	for i := 0; i < len(b); {
		key, n := varint(b[i:])
		if n == 0 {
			return errTile
		}
		i += n
		field, wire := int(key>>3), int(key&7)
		switch wire {
		case 0:
			v, n := varint(b[i:])
			if n == 0 {
				return errTile
			}
			i += n
			if err := fn(field, wire, v, nil); err != nil {
				return err
			}
		case 1:
			if i+8 > len(b) {
				return errTile
			}
			v := leU64(b[i:])
			i += 8
			if err := fn(field, wire, v, nil); err != nil {
				return err
			}
		case 2:
			l, n := varint(b[i:])
			if n == 0 {
				return errTile
			}
			i += n
			if l > uint64(len(b)-i) {
				return errTile
			}
			sub := b[i : i+int(l)]
			i += int(l)
			if err := fn(field, wire, 0, sub); err != nil {
				return err
			}
		case 5:
			if i+4 > len(b) {
				return errTile
			}
			v := uint64(leU32(b[i:]))
			i += 4
			if err := fn(field, wire, v, nil); err != nil {
				return err
			}
		default:
			return errTile
		}
	}
	return nil
}

func varint(b []byte) (uint64, int) {
	var out uint64
	var shift uint
	for i, c := range b {
		out |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return out, i + 1
		}
		shift += 7
		if shift > 63 {
			return 0, 0
		}
	}
	return 0, 0
}

func leU32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func leU64(b []byte) uint64 {
	var v uint64
	for i := 0; i < 8; i++ {
		v |= uint64(b[i]) << (8 * uint(i))
	}
	return v
}
