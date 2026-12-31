package overture

import (
	"fmt"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/parquet-go/parquet-go"
)

// Projection selects single-valued leaf columns from a row group. Names come
// from the parquet path ("names.primary"), or from a short alias registered by
// the caller so feature code does not hard-code schema paths.
type Projection struct {
	Paths  []string
	slot   map[int]int // leaf column index -> position in the value slice
	groups []int
}

// Project builds a projection over the given paths.
func (d *Dataset) Project(paths ...string) (*Projection, error) {
	p := &Projection{slot: map[int]int{}}
	for _, path := range paths {
		i, ok := d.col[path]
		if !ok {
			return nil, fmt.Errorf("overture: %s has no column %q", d.Item.ID, path)
		}
		p.slot[i] = len(p.Paths)
		p.Paths = append(p.Paths, path)
	}
	return p, nil
}

// Scan walks the rows of one row group, handing the caller a value slice in
// projection order. The slice is reused between calls.
func Scan(rg parquet.RowGroup, p *Projection, fn func(vals []parquet.Value)) error {
	r := rg.Rows()
	defer r.Close()
	buf := make([]parquet.Row, 128)
	vals := make([]parquet.Value, len(p.Paths))
	for {
		n, err := r.ReadRows(buf)
		for i := 0; i < n; i++ {
			for _, v := range buf[i] {
				if slot, ok := p.slot[v.Column()]; ok {
					vals[slot] = v
				}
			}
			fn(vals)
		}
		if err != nil {
			if err.Error() == "EOF" {
				return nil
			}
			return err
		}
	}
}

// PointWKB decodes a WKB point (little or big endian).
func PointWKB(b []byte) (lon, lat float64, ok bool) {
	if len(b) < 21 {
		return 0, 0, false
	}
	var bo bool // big endian
	switch b[0] {
	case 0x00:
		bo = true
	case 0x01:
		bo = false
	default:
		return 0, 0, false
	}
	u32 := func(x []byte) uint32 {
		if bo {
			return uint32(x[0])<<24 | uint32(x[1])<<16 | uint32(x[2])<<8 | uint32(x[3])
		}
		return uint32(x[3])<<24 | uint32(x[2])<<16 | uint32(x[1])<<8 | uint32(x[0])
	}
	if typ := u32(b[1:5]); typ != 1 {
		return 0, 0, false // not a point
	}
	f64 := func(x []byte) float64 {
		var v uint64
		for i := 0; i < 8; i++ {
			if bo {
				v = v<<8 | uint64(x[i])
			} else {
				v = v | uint64(x[i])<<(8*uint(i))
			}
		}
		return float64frombits(v)
	}
	return f64(b[5:13]), f64(b[13:21]), true
}

func float64frombits(v uint64) float64 {
	return mathFloat64(v)
}

// RectOf reads a bbox.* projection into a rect.
func RectOf(vals []parquet.Value, xmin, ymin, xmax, ymax int) (geo.Rect, bool) {
	if xmin < 0 || ymin < 0 || xmax < 0 || ymax < 0 {
		return geo.Rect{}, false
	}
	if vals[xmin].IsNull() || vals[ymin].IsNull() {
		return geo.Rect{}, false
	}
	return geo.Rect{
		XMin: vals[xmin].Double(), YMin: vals[ymin].Double(),
		XMax: vals[xmax].Double(), YMax: vals[ymax].Double(),
	}, true
}
