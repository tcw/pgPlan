package planner

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/tcw/pgPlan/internal/storage"
)

// These numbers turn a plan's cost into time. They describe an ordinary cloud
// server with an SSD, and are estimates, not measurements of any one machine.
const (
	cacheShare = 0.75   // share of the memory that holds tables and indexes
	hashMemory = 2      // hash_mem_multiplier: lookup tables may use twice the sort memory
	costMS     = 0.005  // work that Postgres gives a cost of 1
	diskMS     = 0.0041 // one page read in order, at 2 GB a second
	memoryMS   = 0.0008 // one page read in order from memory
	seekMS     = 0.1    // one page read out of order
	hitMS      = 0.002  // one page found in memory
	baseMS     = 0.05   // sending the query and its answer
	writeMS    = 0.03   // one row or index entry written
	sendMS     = 0.0006 // one row sent to the application
)

// Step is one step of a plan in the order it runs, in plain words.
type Step struct {
	Label  string
	Node   string // Postgres's name for it
	Table  string // the table's key, if the step reads one
	Index  string
	Rows   float64
	Share  float64 // of the plan's cost
	OnDisk bool    // did not fit in the sort memory
	NeedMB float64 // memory that a sort or lookup table needs

	Pages      float64 // pages of the table that it reads
	IndexPages float64 // pages of the index that it reads
	InOrder    float64 // 1 when those table pages lie together, 0 when they are spread out
}

type estimator struct {
	server  Server
	hit     float64 // share of pages found in memory
	tables  map[string]Table
	changed map[string]bool // columns that an update sets
}

func newEstimator(m Model, statement string) estimator {
	e := estimator{server: m.Server, tables: map[string]Table{}, changed: updated(statement)}
	total := 0.0
	for _, t := range m.Tables {
		namespace := t.Schema
		if namespace == "" {
			namespace = "public"
		}
		e.tables[namespace+"."+t.Name] = t
		total += t.Size.Total()
	}
	e.hit = math.Min(1, m.Server.MemoryGB*1e9*cacheShare/math.Max(1, total))
	return e
}

var setList = regexp.MustCompile(`(?is)\bset\s+(.*?)(\bwhere\b|\bfrom\b|\breturning\b|$)`)
var setColumn = regexp.MustCompile(`(?:^|,)\s*\(?\s*"?(\w+)"?\s*=`)

func updated(statement string) map[string]bool {
	out := map[string]bool{}
	if m := setList.FindStringSubmatch(statement); m != nil {
		for _, c := range setColumn.FindAllStringSubmatch(m[1], -1) {
			out[c[1]] = true
		}
	}
	return out
}

// steps lists a plan's steps in running order and estimates its time.
func (e estimator) steps(plan Node) ([]Step, float64) {
	w := walk{e: e, ms: baseMS}
	if plan.Type != "ModifyTable" {
		w.ms += plan.Rows * sendMS
	}
	w.node(plan, 1, 1, 1)
	total := 0.0
	for _, s := range w.steps {
		total += s.Share
	}
	for i := range w.steps {
		w.steps[i].Share /= math.Max(total, 1e-9)
	}
	return w.steps, w.ms
}

type walk struct {
	e     estimator
	steps []Step
	ms    float64
}

// node adds one node and what is below it, and returns the cost of running it
// once. part is how much of its output is needed, loops how often it runs, and
// workers how many processes share it.
func (w *walk) node(n Node, part, loops, workers float64) float64 {
	run := math.Max(0, n.Total-n.Startup)
	cost := n.Startup + run*part
	if n.Workers > 0 {
		workers = float64(n.Workers)
		if left := 1 - 0.3*workers; left > 0 { // the main process helps too
			workers += left
		}
	}
	below := 0.0
	for i, p := range n.Plans {
		childPart, childLoops := part, loops
		switch {
		case p.Relationship == "InitPlan":
			childPart = 1
		case p.Relationship == "SubPlan":
			childPart, childLoops = 1, loops*math.Max(1, n.Rows*part)
		case n.Type == "Limit":
			if r := p.Total - p.Startup; r > 0 {
				childPart = math.Min(1, math.Max(0, (n.Total-p.Startup)/r)) * part
			}
		case n.Type == "Nested Loop" && i == 1:
			childLoops = loops * math.Max(1, n.Plans[0].Rows*part)
			childPart = 1
		case blocking(n) || p.Type == "Hash" || p.Type == "Bitmap Index Scan":
			childPart = 1
		}
		below += w.node(p, childPart, childLoops, workers) * childLoops / loops
	}
	own := math.Max(0, cost-below) * loops
	rows := n.Rows * part * loops
	if n.Type != "Gather" && n.Type != "Gather Merge" {
		rows *= workers
	}
	w.add(n, own, part, loops, rows)
	return cost
}

func blocking(n Node) bool {
	return n.Type == "Sort" || n.Type == "Hash" || n.Type == "ModifyTable" ||
		n.Type == "Aggregate" && n.Strategy != "Sorted"
}

func (w *walk) add(n Node, own, part, loops, rows float64) {
	e := w.e
	t := e.tables[n.Schema+"."+n.Relation]
	key := ""
	if n.Relation != "" {
		key = t.Key()
	}
	s := Step{Node: n.Type, Table: key, Index: n.Index, Rows: math.Max(1, rows), Share: own}
	switch n.Type {
	case "Seq Scan":
		pages := t.Size.Pages * part * loops
		w.ms += math.Max(pages*(diskMS*(1-e.hit)+memoryMS*e.hit), math.Max(0, own-pages)*costMS)
		s.Pages, s.InOrder = pages, 1
		s.Label = "Read all of " + n.Relation
		if part < 0.99 {
			s.Label = "Read " + n.Relation + " until there are enough rows"
		}
		if n.Parallel {
			s.Node = "Parallel Seq Scan"
		}
	case "Index Scan", "Index Only Scan", "Bitmap Heap Scan", "Bitmap Index Scan":
		if n.Relation == "" { // a bitmap index scan does not name its table
			t = e.owner(n.Index)
		}
		r := e.lookups(t, n, own, rows, part)
		w.ms += r.ms
		s.Pages, s.IndexPages, s.InOrder = r.pages, r.indexPages, r.inOrder
		switch {
		case n.Type == "Bitmap Index Scan":
			s.Label = "Collect the matching pages of the index"
		case n.Type == "Bitmap Heap Scan":
			s.Label = "Read the matching pages of " + n.Relation
		case n.IndexCond == "" && n.Type == "Index Only Scan":
			s.Label = "Read the index instead of " + n.Relation
		case n.IndexCond == "":
			s.Label = "Walk through " + n.Relation + " in order"
		case loops > 1:
			s.Label = "Look up each match in " + n.Relation
		case rows < 1.5:
			s.Label = "Go straight to the row in " + n.Relation
		default:
			s.Label = "Find the rows in " + n.Relation
		}
		if n.Direction == "Backward" {
			s.Node += " Backward"
		}
		if n.Parallel {
			s.Node = "Parallel " + s.Node
		}
	case "ModifyTable":
		w.write(n, t, &s)
		return
	case "Result", "Limit", "Gather", "Gather Merge", "Hash", "Materialize", "Memoize", "Append", "Subquery Scan", "CTE Scan", "ProjectSet", "Unique", "Values Scan":
		w.ms += own * costMS
		switch n.Type {
		case "Hash": // counted with its join
			s.Label = "Build a lookup table in memory"
			s.NeedMB = n.Rows * (n.Width + 24) / 1e6
			if s.NeedMB > e.server.SortMB*hashMemory {
				s.OnDisk = true
				s.Label = "Build a lookup table on disk, not enough memory"
			}
		case "Unique":
			s.Label = "Remove duplicates"
		case "CTE Scan", "Subquery Scan", "Append", "Values Scan":
			s.Label = map[string]string{"CTE Scan": "Read the named query", "Subquery Scan": "Read the inner query", "Append": "Put the parts together", "Values Scan": "Read the given values"}[n.Type]
		default:
			if own < 1 {
				return
			}
			s.Label = map[string]string{"Gather": "Collect rows from the workers", "Gather Merge": "Merge rows from the workers", "Limit": "Stop when there are enough rows", "Materialize": "Keep the rows for reuse", "Memoize": "Remember earlier lookups"}[n.Type]
			if s.Label == "" {
				return
			}
		}
	default:
		w.ms += own * costMS
		s.Label = n.Type
		switch n.Type {
		case "Sort", "Incremental Sort":
			s.Label = "Sort"
			in := 0.0
			if len(n.Plans) > 0 {
				in = n.Plans[0].Rows
			}
			kept := in
			if part < 0.99 { // a limit above keeps only the first rows
				kept = in * part
			}
			s.NeedMB = kept * (n.Width + 24) / 1e6
			if n.Type == "Sort" && s.NeedMB > e.server.SortMB {
				s.Label, s.OnDisk = "Sort on disk, not enough memory", true
			}
		case "Aggregate":
			s.Label = "Add it all up"
			if len(n.GroupKey) > 0 {
				s.Label = "Add up by " + strings.Join(short(n.GroupKey), ", ")
			}
			switch {
			case n.PartialMode == "Partial":
				s.Label += ", in each worker"
			case n.PartialMode == "Finalize":
				s.Label += ", from all workers"
			}
			if n.Strategy == "Hashed" {
				s.Node = "HashAggregate"
				s.NeedMB = n.Rows * (n.Width + 40) / 1e6
				if s.NeedMB > e.server.SortMB*hashMemory {
					s.OnDisk = true
					s.Label += ", on disk"
				}
			} else if n.Strategy == "Sorted" {
				s.Node = "GroupAggregate"
			}
		case "Hash Join":
			s.Label = "Match the rows with the lookup table"
		case "Merge Join":
			s.Label = "Match two sorted lists"
		case "Nested Loop":
			s.Label = "Put the matches together"
		case "WindowAgg":
			s.Label = "Calculate over a window of rows"
		case "LockRows":
			s.Label = "Lock the rows"
		}
	}
	w.steps = append(w.steps, s)
}

// lookups estimates the time of reading through an index. The cost says how
// many pages Postgres expects to read, and the order of the table says how
// many of them are out of order.
func (e estimator) lookups(t Table, n Node, cost, rows, part float64) reading {
	inOrder, entry, all := 0.0, 0.0, 0.0
	for k, i := range t.Indexes {
		if i.Name == n.Index && len(i.Columns) > 0 {
			all = t.Size.Indexes[k] / storage.Page
			entry = t.Size.Indexes[k] / math.Max(1, t.Rows)
			c := t.Spread[i.Columns[0]].Correlation
			inOrder = c * c
			if len(i.Columns) > 1 {
				inOrder *= 0.5625 // the discount the planner uses for longer indexes
			}
		}
	}
	price := inOrder + (1-inOrder)*e.server.RandomCost
	pages := cost / math.Max(0.1, price)
	if n.Type == "Bitmap Heap Scan" {
		// Pages are read in table order, so the more there are the cheaper each is.
		share := math.Min(1, pages/math.Max(1, t.Size.Pages))
		inOrder = math.Sqrt(share)
		pages = math.Min(pages*(1+share), t.Size.Pages)
	}
	random := pages * (1 - inOrder)
	r := reading{inOrder: inOrder}
	r.ms = random*(seekMS*(1-e.hit)+hitMS*e.hit) + pages*inOrder*(diskMS*(1-e.hit)+memoryMS*e.hit) + cost*costMS*0.1
	switch n.Type {
	case "Bitmap Heap Scan":
		r.pages = math.Min(math.Ceil(pages), t.Size.Pages)
	case "Bitmap Index Scan":
		r.indexPages = math.Min(all, math.Ceil(rows*entry/storage.Page))
	default:
		r.indexPages = math.Min(all, math.Ceil(rows*entry/storage.Page))
		if n.IndexCond == "" {
			r.indexPages = math.Max(1, math.Ceil(all*part))
		}
		if n.Type == "Index Only Scan" {
			pages *= 1 - t.Size.VisibleShare
		}
		r.pages = math.Min(math.Max(0, math.Min(rows, math.Ceil(pages))), t.Size.Pages)
	}
	return r
}

type reading struct{ ms, pages, indexPages, inOrder float64 }

// owner finds the table that an index belongs to.
func (e estimator) owner(index string) Table {
	for _, t := range e.tables {
		for _, i := range t.Indexes {
			if i.Name == index {
				return t
			}
		}
	}
	return Table{}
}

// MemoryShare is the share of pages that are found in memory rather than read
// from disk.
func MemoryShare(m Model) float64 { return newEstimator(m, "").hit }

func (w *walk) write(n Node, t Table, s *Step) {
	rows := 1.0
	if len(n.Plans) > 0 {
		rows = math.Max(1, n.Plans[0].Rows)
	}
	indexes := float64(len(t.Indexes))
	s.Node, s.Rows = n.Operation, rows
	switch n.Operation {
	case "Insert":
		s.Label = "Write the row and " + count(len(t.Indexes), "index entry", "index entries")
	case "Delete":
		s.Label, indexes = "Mark the row as dead", 0
	default:
		touches := false
		for _, i := range t.Indexes {
			for _, c := range i.Columns {
				touches = touches || w.e.changed[c]
			}
			touches = touches || !i.Simple && len(i.Columns) == 0
		}
		if n.Operation == "Update" && !touches {
			s.Label, indexes = "Write the row, no index changes", 0
		} else {
			s.Label = "Write the row and all " + count(len(t.Indexes), "index", "indexes")
		}
	}
	s.Share = rows * (1 + indexes)
	w.ms += rows * (1 + indexes) * writeMS
	w.steps = append(w.steps, *s)
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

var qualifier = regexp.MustCompile(`\b[\w"]+\.`)

// short removes table names from column names.
func short(keys []string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = strings.Trim(qualifier.ReplaceAllString(k, ""), "()")
	}
	return out
}

// TooBig reports whether t is over the limit for one Postgres table.
func TooBig(t Table) bool { return t.Size.Pages > storage.MaxPages }
