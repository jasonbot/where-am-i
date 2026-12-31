package overture

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"

	"github.com/jscheier/where-am-i/internal/geo"
	"github.com/parquet-go/parquet-go"
)

// Dataset is one parquet file with its footer loaded: the row-group bbox
// statistics are the only spatial index needed.
type Dataset struct {
	Item Item
	Size int64
	file *parquet.File
	Cols []string        // leaf column paths, in row group order
	col  map[string]int  // leaf path -> column index
	RGs  []RowGroupStats // one per row group
}

// RowGroupStats is a row group's extent, decoded from its bbox statistics.
type RowGroupStats struct {
	Rows int64
	Rect geo.Rect
	OK   bool // statistics were present and decodable
}

// OpenDataset reads the footer of one parquet file.
func OpenDataset(at io.ReaderAt, size int64, it Item) (*Dataset, error) {
	// The page index is not used: pruning works off row-group bbox statistics,
	// and skipping it keeps the footer small (a few MB instead of ~5 MB).
	f, err := parquet.OpenFile(at, size, parquet.SkipPageIndex(true))
	if err != nil {
		return nil, fmt.Errorf("overture: open %s: %w", it.ID, err)
	}
	d := &Dataset{Item: it, Size: size, file: f, col: map[string]int{}}
	md := f.Metadata()
	if len(md.RowGroups) == 0 {
		return nil, fmt.Errorf("overture: %s has no row groups", it.ID)
	}
	for i, c := range md.RowGroups[0].Columns {
		p := joinPath(c.MetaData.PathInSchema)
		if _, dup := d.col[p]; !dup {
			d.Cols = append(d.Cols, p)
			d.col[p] = i
		}
	}
	xi, okx := d.col["bbox.xmin"]
	yi, oky := d.col["bbox.ymin"]
	Xi, okX := d.col["bbox.xmax"]
	Yi, okY := d.col["bbox.ymax"]
	for _, rg := range md.RowGroups {
		s := RowGroupStats{Rows: rg.NumRows}
		if okx && oky && okX && okY {
			sx := rg.Columns[xi].MetaData.Statistics
			sy := rg.Columns[yi].MetaData.Statistics
			sX := rg.Columns[Xi].MetaData.Statistics
			sY := rg.Columns[Yi].MetaData.Statistics
			if len(sx.Min) >= 8 && len(sy.Min) >= 8 {
				s.Rect = geo.Rect{XMin: asFloat64(sx.Min), YMin: asFloat64(sy.Min), XMax: asFloat64(sX.Max), YMax: asFloat64(sY.Max)}
				s.OK = s.Rect.XMin <= s.Rect.XMax && s.Rect.YMin <= s.Rect.YMax
			}
		}
		d.RGs = append(d.RGs, s)
	}
	return d, nil
}

// NumRows is the file's row count.
func (d *Dataset) NumRows() int64 { return d.file.NumRows() }

// Select returns the row groups whose extent intersects r, at most max of them
// (ordered by overlap-free first match, i.e. row group order).
func (d *Dataset) Select(r geo.Rect, max int) []int {
	var out []int
	for i, s := range d.RGs {
		if !s.OK || !s.Rect.Intersects(r) {
			continue
		}
		out = append(out, i)
		if max > 0 && len(out) >= max {
			break
		}
	}
	return out
}

// Column returns the leaf column index for a path such as "names.primary".
func (d *Dataset) Column(path string) int {
	i, ok := d.col[path]
	if !ok {
		return -1
	}
	return i
}

// RowGroup exposes a row group for streaming reads.
func (d *Dataset) RowGroup(i int) parquet.RowGroup { return d.file.RowGroups()[i] }

func asFloat64(b []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b)) }

func joinPath(p []string) string {
	s := ""
	for i, x := range p {
		if i > 0 {
			s += "."
		}
		s += x
	}
	return s
}
