// Package storage works out how much disk tables and indexes take, from the
// way Postgres lays out rows on 8 kB pages.
package storage

import (
	"math"

	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/spread"
)

const (
	Page     = 8192
	usable   = Page - 24
	header   = 24 // row header, rounded up
	pointer  = 4  // each row's entry in the page
	toastAt  = 2000
	toastRef = 18
	// MaxPages is Postgres's limit for one table: 32 TB.
	MaxPages = 1<<32 - 2
)

// Size is what one table takes on disk.
type Size struct {
	RowBytes     float64
	Rows         float64 // bytes of live rows, with long values stored aside
	Dead         float64 // bytes of dead rows
	Indexes      []float64
	Pages        float64 // pages the planner sees in the table itself
	VisibleShare float64 // share of pages with nothing recently changed
}

// Total is everything the table takes, in bytes.
func (s Size) Total() float64 { return s.Rows + s.Dead + s.IndexTotal() }

// IndexTotal is what all the indexes take, in bytes.
func (s Size) IndexTotal() float64 {
	sum := 0.0
	for _, b := range s.Indexes {
		sum += b
	}
	return sum
}

// Table works out the size of t with this many live and dead rows.
func Table(t schema.Table, cols map[string]spread.Column, rows, dead float64) Size {
	inRow, aside := RowBytes(t, cols)
	perPage := math.Max(1, math.Floor(usable/inRow))
	s := Size{
		RowBytes: inRow + aside,
		Rows:     rows * (inRow + aside),
		Dead:     dead * (inRow + aside),
		Pages:    math.Max(1, math.Ceil((rows+dead)/perPage)),
	}
	s.VisibleShare = math.Exp(-dead / math.Max(1, rows) * math.Min(perPage, 30))
	for _, i := range t.Indexes {
		s.Indexes = append(s.Indexes, math.Max(Page, (rows+dead)*EntryBytes(t, i, cols, rows)))
	}
	return s
}

// RowBytes is the average size of a row in the table, and of the long values
// that Postgres moves out of it.
func RowBytes(t schema.Table, cols map[string]spread.Column) (inRow, aside float64) {
	moved := map[string]bool{}
	for {
		at, longest, name := 0.0, 0.0, ""
		for _, c := range t.Columns {
			w := cols[c.Name]
			switch {
			case moved[c.Name]:
				at += toastRef * (1 - w.NullShare)
			case c.Length > 0:
				at = align(at, c.Align) + float64(c.Length)*(1-w.NullShare)
			default:
				if w.Width > 127 {
					at = align(at, 4)
				}
				at += w.Width * (1 - w.NullShare)
				if w.Width > longest && w.Width > toastRef*2 {
					longest, name = w.Width, c.Name
				}
			}
		}
		inRow = align(header+at, 8) + pointer
		if inRow <= toastAt || name == "" {
			return inRow, aside
		}
		moved[name] = true
		aside += longest * (1 - cols[name].NullShare) * 1.05
	}
}

// EntryBytes is the average size of one index entry, with the free space that
// a btree keeps.
func EntryBytes(t schema.Table, i schema.Index, cols map[string]spread.Column, rows float64) float64 {
	switch i.Method {
	case "brin":
		return 0.002
	case "hash":
		return 20 / 0.75
	case "gin", "gist", "spgist":
		return 40
	}
	at, distinct := 0.0, 1.0
	for _, name := range i.Columns {
		c, ok := t.Column(name)
		if !ok { // an expression
			at += 16
			distinct = rows
			continue
		}
		if c.Length > 0 {
			at = align(at, c.Align) + float64(c.Length)
		} else {
			at += cols[name].Width
		}
		distinct *= cols[name].Distinct
	}
	part := 1.0
	if i.Partial {
		part = 0.1
	}
	full := 0.68 // entries that land all over the index leave pages about two thirds full
	if len(i.Columns) > 0 && cols[i.Columns[0]].Correlation > 0.9 {
		full = 0.9
	}
	entry := align(8+at, 8) + pointer
	if same := rows / math.Max(1, distinct); !i.Unique && same > 1 { // equal entries are stored once with a list of rows
		entry = math.Min(entry, entry/math.Min(same, 100)+6)
	}
	return entry / full * part
}

// Levels counts the pages on each level of a btree, from the root down to the
// leaves.
func Levels(bytes, entryBytes float64) []float64 {
	pages := math.Max(1, math.Ceil(bytes/Page))
	perPage := math.Max(2, math.Floor(usable/math.Max(16, entryBytes)))
	levels := []float64{pages}
	for pages > 1 {
		pages = math.Ceil(pages / perPage)
		levels = append([]float64{pages}, levels...)
	}
	return levels
}

func align(x float64, to int) float64 {
	return math.Ceil(x/float64(to)) * float64(to)
}
