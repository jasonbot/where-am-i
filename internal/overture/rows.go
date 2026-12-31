package overture

import (
	"fmt"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/parquet-go/parquet-go"
)

// Projection selects leaf columns from a row group. Single-valued columns land
// in the value slice, repeated ones (lists such as taxonomy.hierarchy or
// websites) land in the repeated slice, both in declaration order.
type Projection struct {
	Paths []string // single-valued leaves
	Multi []string // repeated leaves

	slot  map[int]int // leaf column index -> position in Paths
	mslot map[int]int // leaf column index -> position in Multi
}

func newProjection() *Projection {
	return &Projection{slot: map[int]int{}, mslot: map[int]int{}}
}

// Project builds a projection over single-valued paths.
func (d *Dataset) Project(paths ...string) (*Projection, error) {
	p := newProjection()
	if err := p.add(d, paths...); err != nil {
		return nil, err
	}
	return p, nil
}

// AddMulti adds repeated (list) columns to the projection.
func (p *Projection) AddMulti(d *Dataset, paths ...string) error {
	for _, path := range paths {
		i, ok := d.col[path]
		if !ok {
			return fmt.Errorf("overture: %s has no column %q", d.Item.ID, path)
		}
		if _, dup := p.mslot[i]; dup {
			continue
		}
		p.mslot[i] = len(p.Multi)
		p.Multi = append(p.Multi, path)
	}
	return nil
}

func (p *Projection) add(d *Dataset, paths ...string) error {
	for _, path := range paths {
		i, ok := d.col[path]
		if !ok {
			return fmt.Errorf("overture: %s has no column %q", d.Item.ID, path)
		}
		if _, dup := p.slot[i]; dup {
			continue
		}
		p.slot[i] = len(p.Paths)
		p.Paths = append(p.Paths, path)
	}
	return nil
}

// Index returns the position of a path in the value slice, or -1.
func (p *Projection) Index(path string) int {
	for i, s := range p.Paths {
		if s == path {
			return i
		}
	}
	return -1
}

// MultiIndex returns the position of a repeated path, or -1.
func (p *Projection) MultiIndex(path string) int {
	for i, s := range p.Multi {
		if s == path {
			return i
		}
	}
	return -1
}

// Scan walks the rows of one row group, handing the caller a value slice in
// projection order. Both slices are reused between calls, so copy what you keep.
func Scan(rg parquet.RowGroup, p *Projection, fn func(vals []parquet.Value)) error {
	return ScanMulti(rg, p, func(vals []parquet.Value, _ [][]parquet.Value) { fn(vals) })
}

// ScanMulti is Scan with the repeated columns included.
func ScanMulti(rg parquet.RowGroup, p *Projection, fn func(vals []parquet.Value, reps [][]parquet.Value)) error {
	r := rg.Rows()
	defer r.Close()
	buf := make([]parquet.Row, 128)
	vals := make([]parquet.Value, len(p.Paths))
	reps := make([][]parquet.Value, len(p.Multi))
	for {
		n, err := r.ReadRows(buf)
		for i := 0; i < n; i++ {
			for j := range reps {
				reps[j] = reps[j][:0]
			}
			for _, v := range buf[i] {
				if slot, ok := p.slot[v.Column()]; ok {
					vals[slot] = v
				} else if slot, ok := p.mslot[v.Column()]; ok && !v.IsNull() {
					reps[slot] = append(reps[slot], v)
				}
			}
			fn(vals, reps)
		}
		if err != nil {
			if err.Error() == "EOF" {
				return nil
			}
			return err
		}
	}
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
