package design

import (
	"fmt"
	"math"

	"github.com/tcw/pgPlan/internal/planner"
	"github.com/tcw/pgPlan/internal/storage"
)

// IndexPicture is what the drawing of one index shows.
type IndexPicture struct {
	Table  string      `json:"table"`
	Name   string      `json:"name"`
	Label  string      `json:"label"`
	Size   string      `json:"size"`
	Used   bool        `json:"used"` // by the open query
	Tree   bool        `json:"tree"` // only a btree has levels to draw
	Levels []LevelView `json:"levels"`
	Rows   *RowsView   `json:"rows"` // the table pages read after the index
	Say    string      `json:"say"`
}

// LevelView is one level of an index. Boxes stand for pages, up to a limit.
type LevelView struct {
	Name  string  `json:"name"`
	Pages string  `json:"pages"`
	Boxes int     `json:"boxes"`
	Read  float64 `json:"read"` // how many of the boxes the query reads
	Reads string  `json:"reads"`
}

// RowsView says where in the table the rows lie.
type RowsView struct {
	Table string    `json:"table"`
	Pages string    `json:"pages"`
	Marks []float64 `json:"marks"` // places in the table, 0 to 100
	Solid float64   `json:"solid"` // or one stretch this wide, 0 to 100
	Reads string    `json:"reads"`
}

const maxBoxes = 24

func pagesText(n float64) string {
	if n <= 1 {
		return "1 page"
	}
	return sayCount(n) + " pages"
}

// indexPicture draws the named index, or one that the open query uses.
func (c comparison) indexPicture(name string, open planner.Answer) *IndexPicture {
	steps := open.Used.Steps
	if open.Problem != "" {
		steps = nil
	}
	if !c.hasIndex(name) {
		name = ""
	}
	for _, s := range steps {
		if name == "" && s.Index != "" {
			name = s.Index
		}
	}
	if name == "" { // the query uses none, so show the first on a table it reads
		for _, s := range steps {
			if t, ok := c.now.table(s.Table); ok && name == "" && len(t.Indexes) > 0 {
				name = t.Indexes[0].Name
			}
		}
	}
	for _, t := range c.now.tables {
		for n, i := range t.Indexes {
			if name != "" && i.Name != name {
				continue
			}
			p := &IndexPicture{Table: t.Key(), Name: i.Name, Label: label(i), Size: sayBytes(t.Size.Indexes[n]), Tree: i.Method == "btree"}
			var read planner.Step
			for k, s := range steps {
				if s.Index != i.Name {
					continue
				}
				if !p.Used || s.IndexPages > read.IndexPages {
					read = s
				}
				p.Used = true
				if s.Node == "Bitmap Index Scan" && k+1 < len(steps) { // the next step reads the table
					read.Pages, read.InOrder, read.Table = steps[k+1].Pages, steps[k+1].InOrder, t.Key()
				}
			}
			if p.Tree {
				p.Levels = levels(t.Size.Indexes[n], t.Size.Indexes[n]/math.Max(1, t.Rows+t.Dead), p.Used, read.IndexPages)
			}
			if p.Used {
				p.Rows = rowsRead(t, read)
			}
			p.Say = sayIndex(p, t, read)
			return p
		}
	}
	return nil
}

func (c comparison) hasIndex(name string) bool {
	for _, t := range c.now.tables {
		for _, i := range t.Indexes {
			if i.Name == name {
				return true
			}
		}
	}
	return false
}

func levels(bytes, entry float64, used bool, leaves float64) []LevelView {
	counts := storage.Levels(bytes, entry)
	var out []LevelView
	for n, pages := range counts {
		v := LevelView{Name: "Level " + fmt.Sprint(n+1), Pages: pagesText(pages), Boxes: int(math.Min(maxBoxes, pages))}
		last := n == len(counts)-1
		switch {
		case last && n > 0:
			v.Name = "Leaves"
		case n == 0:
			v.Name = "Root"
		}
		if used {
			read := 1.0
			if last {
				read = math.Min(pages, math.Max(1, leaves))
			} else if n > 0 { // the pages above the leaves that are read
				read = math.Max(1, math.Ceil(leaves/math.Max(1, counts[len(counts)-1])*pages))
			}
			v.Read = math.Max(1, math.Round(read/pages*float64(v.Boxes)))
			v.Reads = "reads " + sayCount(read)
		}
		out = append(out, v)
	}
	return out
}

func rowsRead(t table, s planner.Step) *RowsView {
	v := &RowsView{Table: t.Key(), Pages: pagesText(t.Size.Pages), Reads: "reads " + sayCount(s.Pages)}
	switch {
	case s.Pages < 1:
		v.Reads = "reads none"
	case s.InOrder > 0.5:
		v.Solid = math.Max(0.6, math.Min(100, s.Pages/t.Size.Pages*100))
	default:
		// Spread the marks evenly but not in a pattern.
		n := math.Min(s.Pages, 60)
		for k := 0.0; k < n; k++ {
			_, place := math.Modf(0.31 + k*0.6180339887)
			v.Marks = append(v.Marks, math.Round(place*990)/10)
		}
	}
	return v
}

func sayIndex(p *IndexPicture, t table, s planner.Step) string {
	switch {
	case !p.Used:
		return "The open query does not use this index. Every new row in " + t.Key() + " still has to be added to it."
	case s.Pages < 1:
		return "Everything the query needs is in the index, so it does not have to open the table."
	case s.InOrder > 0.5:
		return "The rows lie next to each other in the table, so they are quick to read."
	case s.Pages < 3:
		return "It leads straight to the row."
	}
	return "The rows are spread over the table, so nearly each one means opening another page."
}

// MemoryView is what the drawing of the server's memory shows.
type MemoryView struct {
	Total    string       `json:"total"`
	Head     string       `json:"head"`
	Tight    bool         `json:"tight"`
	Database string       `json:"database"`
	Fits     float64      `json:"fits"`  // share of the database that fits, 0 to 100
	Parts    []MemoryPart `json:"parts"` // the database, biggest first
	Reads    string       `json:"reads"`
	FromDisk float64      `json:"fromDisk"` // share of the query's pages, 0 to 100
	Works    []WorkView   `json:"works"`
}

type MemoryPart struct {
	Name  string  `json:"name"`
	Size  string  `json:"size"`
	Width float64 `json:"width"`
	Index bool    `json:"index"`
}

// WorkView is a sort or lookup table next to the memory it may use.
type WorkView struct {
	Name   string  `json:"name"`
	Need   string  `json:"need"`
	Allow  string  `json:"allow"`
	Width  float64 `json:"width"` // share of the memory it may use, at most 100
	OnDisk bool    `json:"onDisk"`
}

func (c comparison) memory(open planner.Answer) MemoryView {
	hit := planner.MemoryShare(c.now.model)
	server := c.d.Now.Server
	v := MemoryView{
		Total: sayMB(server.MemoryGB * 1024), Database: sayBytes(c.now.total), Fits: hit * 100, Tight: hit < 1,
		Head: sayShare(hit) + " of the database fits in memory",
	}
	if hit >= 1 {
		v.Head = "The whole database fits in memory"
	}
	rest := 0.0
	add := func(name string, bytes float64, index bool) {
		if bytes/c.now.total < 0.01 {
			rest += bytes
			return
		}
		v.Parts = append(v.Parts, MemoryPart{Name: name, Size: sayBytes(bytes), Width: bytes / c.now.total * 100, Index: index})
	}
	for _, t := range c.now.tables {
		add(t.Key(), t.Size.Rows+t.Size.Dead, false)
		add(t.Key()+" indexes", t.Size.IndexTotal(), true)
	}
	if rest > 0 {
		v.Parts = append(v.Parts, MemoryPart{Name: "The rest", Size: sayBytes(rest), Width: rest / math.Max(1, c.now.total) * 100})
	}
	if open.Problem != "" || len(open.Used.Steps) == 0 {
		return v
	}
	pages := 0.0
	for _, s := range open.Used.Steps {
		pages += s.Pages + s.IndexPages
		if s.NeedMB <= 0 {
			continue
		}
		allow := server.SortMB
		if s.Node != "Sort" && s.Node != "Incremental Sort" {
			allow *= 2
		}
		need := "under 1 MB"
		if s.NeedMB >= 1 {
			need = sayMB(math.Round(s.NeedMB))
		}
		v.Works = append(v.Works, WorkView{Name: s.Label, Need: need, Allow: sayMB(allow), Width: math.Min(100, s.NeedMB/allow*100), OnDisk: s.OnDisk})
	}
	if pages > 0 {
		v.FromDisk = (1 - hit) * 100
		v.Reads = "The open query reads about " + pagesText(pages) + ", " + sayBytes(pages*storage.Page)
		if hit < 1 {
			v.Reads += ". About " + sayShare(1-hit) + " of them come from disk."
		} else {
			v.Reads += ", all from memory."
		}
	}
	return v
}
