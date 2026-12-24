package design

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"math"
	"strings"
	"sync"

	"github.com/tcw/pgPlan/internal/planner"
	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/vacuum"
)

// Planner makes query plans for a model.
type Planner interface {
	Plan(ctx context.Context, m planner.Model, q []planner.Query, detail int) (planner.Result, error)
	Advise(ctx context.Context, m planner.Model, q planner.Query) (planner.Advice, bool, error)
}

// Service answers what a design does.
type Service struct {
	planner Planner
	start   startCache
}

func NewService(p Planner) *Service { return &Service{planner: p} }

// startCache keeps the plans of the last starting point, which stays the same
// while a person experiments. Without it every answer is only slower.
type startCache struct {
	mu     sync.Mutex
	key    [32]byte
	answer planner.Result
}

// Looking says what the person has open.
type Looking struct {
	Query   int            `json:"query"`
	Table   string         `json:"table"`
	Index   string         `json:"index"` // drawn when set, or else one that the query uses
	Kind    vacuum.Kind    `json:"kind"`
	Command vacuum.Command `json:"command"`
}

// View is everything the screens show, as finished text and shares.
type View struct {
	Total   string        `json:"total"`
	Scale   string        `json:"scale"`
	Server  []string      `json:"server"` // memory, sort memory, random read, history
	Tables  []TableView   `json:"tables"`
	Queries []QueryView   `json:"queries"`
	Detail  DetailView    `json:"detail"`
	Index   *IndexPicture `json:"index"`
	Memory  MemoryView    `json:"memory"`
	Vacuum  *VacuumView   `json:"vacuum"`
	Report  ReportView    `json:"report"`
	Notes   []string      `json:"notes"`
}

type TableView struct {
	Key     string       `json:"key"`
	Size    string       `json:"size"`
	Rows    string       `json:"rows"`
	Heap    float64      `json:"heap"` // shares of the biggest table, 0 to 100
	Index   float64      `json:"index"`
	Dead    float64      `json:"dead"`
	Used    bool         `json:"used"` // by the open query
	Columns []ColumnView `json:"columns"`
	Indexes []IndexView  `json:"indexes"`
}

type ColumnView struct {
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Link     string  `json:"link,omitempty"`
	LinkTo   string  `json:"linkTo,omitempty"`
	Used     bool    `json:"used"`
	Distinct float64 `json:"distinct"`
}

type IndexView struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Note  string `json:"note"`
	Used  bool   `json:"used"`
}

type QueryView struct {
	Time  string `json:"time"`
	Trend string `json:"trend"` // faster, slower, same or problem
}

type DetailView struct {
	Problem string     `json:"problem,omitempty"`
	Time    string     `json:"time"`
	Was     string     `json:"was"`
	Steps   []StepView `json:"steps"`
	Ways    []WayView  `json:"ways"`
	Note    string     `json:"note"`
}

type StepView struct {
	Label  string  `json:"label"`
	Node   string  `json:"node"`
	Index  string  `json:"index,omitempty"`
	Share  string  `json:"share"`
	Width  float64 `json:"width"`
	OnDisk bool    `json:"onDisk,omitempty"`
}

type WayView struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Time   string `json:"time"`
	Cost   string `json:"cost"`
	Used   bool   `json:"used"`
}

// Look works out everything the screens show.
func (s *Service) Look(ctx context.Context, d Design, at Looking) (View, error) {
	d = repair(d)
	now, start := build(d.Schema, d.Now), build(d.Schema, d.Start)
	before, err := s.starting(ctx, d, start)
	if err != nil {
		return View{}, err
	}
	after, err := s.planner.Plan(ctx, now.model, asQueries(d.Now.Queries), at.Query)
	if err != nil {
		return View{}, err
	}
	c := comparison{d: d, now: now, start: start, after: after.Answers, before: before.Answers}
	v := View{
		Total:  sayBytes(now.total),
		Scale:  "As it was",
		Server: []string{sayMB(d.Now.Server.MemoryGB * 1024), sayMB(d.Now.Server.SortMB), trim(d.Now.Server.RandomCost, 1), sayDays(d.Now.Days)},
		Notes:  after.Notes,
		Report: c.report(),
	}
	if math.Abs(d.Now.Scale-1) > 0.01 {
		v.Scale = capital(sayTimes(d.Now.Scale))
	}
	for _, t := range now.tables {
		if planner.TooBig(t.Table) {
			v.Notes = append(v.Notes, t.Key()+" is over 32 TB, the most that Postgres allows in one table. It has to be split into partitions.")
		}
	}
	for n := range d.Now.Queries {
		q := QueryView{Trend: c.trend(n)}
		if q.Trend != "problem" {
			q.Time = sayMS(after.Answers[n].Used.MS)
			if b, ok := c.was(n); ok && sayMS(b) != q.Time {
				q.Time = sayMS(b) + " → " + q.Time
			}
		}
		v.Queries = append(v.Queries, q)
	}
	var open planner.Answer
	if at.Query >= 0 && at.Query < len(after.Answers) {
		open = after.Answers[at.Query]
		v.Detail = c.detail(at.Query)
	}
	v.Tables = c.tables(open)
	v.Index = c.indexPicture(at.Index, open)
	v.Memory = c.memory(open)
	v.Vacuum = c.vacuum(at)
	return v, nil
}

// Suggestion is an index worth trying for a query.
type Suggestion struct {
	Table string       `json:"table"`
	Index schema.Index `json:"index"`
	Label string       `json:"label"`
	Time  string       `json:"time"`
	Size  string       `json:"size"`
}

// Suggest finds an index for one query, or nil when none helps much.
func (s *Service) Suggest(ctx context.Context, d Design, query int) (*Suggestion, error) {
	if query < 0 || query >= len(d.Now.Queries) || d.Now.Queries[query].Way != "" {
		return nil, nil
	}
	a, ok, err := s.planner.Advise(ctx, build(d.Schema, repair(d).Now).model, planner.Query{SQL: d.Now.Queries[query].SQL})
	if err != nil || !ok {
		return nil, err
	}
	return &Suggestion{Table: a.Table, Index: a.Index, Label: a.Table + " (" + strings.Join(a.Index.Columns, ", ") + ")", Time: sayMS(a.Way.MS), Size: sayBytes(a.Bytes)}, nil
}

func (s *Service) starting(ctx context.Context, d Design, w world) (planner.Result, error) {
	queries := make([]Query, len(d.Now.Queries))
	for n := range queries {
		queries[n], _ = original(d, n)
	}
	b, err := json.Marshal([]any{d.Schema, d.Start, queries})
	if err != nil {
		return planner.Result{}, err
	}
	key := sha256.Sum256(b)
	s.start.mu.Lock()
	defer s.start.mu.Unlock()
	if s.start.key == key {
		return s.start.answer, nil
	}
	r, err := s.planner.Plan(ctx, w.model, asQueries(queries), -1)
	if err != nil {
		return planner.Result{}, err
	}
	s.start.key, s.start.answer = key, r
	return r, nil
}

func asQueries(list []Query) []planner.Query {
	out := make([]planner.Query, len(list))
	for i, q := range list {
		out[i] = planner.Query{SQL: q.SQL, Way: q.Way}
	}
	return out
}

// comparison holds a design next to its starting point.
type comparison struct {
	d             Design
	now, start    world
	after, before []planner.Answer // one for each of the queries now
}

// original is query n as it was at the starting point. A query that was added
// later is compared with itself on the starting design.
func original(d Design, n int) (q Query, added bool) {
	for _, q := range d.Start.Queries {
		if q.Name == d.Now.Queries[n].Name {
			return q, false
		}
	}
	return Query{Name: d.Now.Queries[n].Name, SQL: d.Now.Queries[n].SQL}, true
}

// was is the time query n took at the starting point.
func (c comparison) was(n int) (float64, bool) {
	return c.before[n].Used.MS, c.before[n].Problem == ""
}

func (c comparison) trend(n int) string {
	b, ok := c.was(n)
	ms := c.after[n].Used.MS
	switch {
	case c.after[n].Problem != "":
		return "problem"
	case ok && ms > b*1.3:
		return "slower"
	case ok && ms < b*0.7:
		return "faster"
	}
	return "same"
}

func (c comparison) detail(n int) DetailView {
	a := c.after[n]
	if a.Problem != "" {
		return DetailView{Problem: a.Problem}
	}
	v := DetailView{Time: sayMS(a.Used.MS), Was: "could not run at the start"}
	if was, ok := c.was(n); ok {
		b := sayMS(was)
		q, _ := original(c.d, n)
		switch {
		case q.SQL != c.d.Now.Queries[n].SQL:
			v.Was = "the original query took " + b + " at the start"
		case b == v.Time:
			v.Was = "the same as at the start"
		default:
			v.Was = "was " + b + " at the start"
		}
	}
	for _, s := range a.Used.Steps {
		x := StepView{Label: s.Label, Node: s.Node + ", " + sayRows(s.Rows), Index: s.Index, Share: sayShare(math.Max(s.Share, 1e-6)), Width: s.Share * 100, OnDisk: s.OnDisk}
		v.Steps = append(v.Steps, x)
	}
	seen := map[string]bool{}
	for _, w := range a.Ways {
		title, detail := describe(w)
		used := w.Key == a.Used.Key
		if name := title + detail; !used && (seen[name] || len(v.Ways) >= 5) {
			continue // differs only in small ways, or costs more than enough others
		} else {
			seen[name] = true
		}
		v.Ways = append(v.Ways, WayView{Key: w.Key, Title: title, Detail: detail, Time: sayMS(w.MS), Cost: sayCount(w.Cost), Used: used})
	}
	switch {
	case len(a.Ways) < 2:
		v.Note = "There is only one way. Add an index to give Postgres a choice."
	case a.Forced:
		v.Note = "You chose this one. Postgres would pick the first."
	default:
		v.Note = "Postgres picks the one with the lowest cost. Choose another to see what it would do."
	}
	return v
}

// describe names a plan by its joins and how it reads the tables.
func describe(w planner.Way) (title, detail string) {
	var joins, reads, indexes []string
	for _, s := range w.Steps {
		switch {
		case s.Node == "Nested Loop" || s.Node == "Hash Join" || s.Node == "Merge Join":
			joins = append([]string{s.Node}, joins...)
		case s.Index != "":
			indexes = append(indexes, s.Index)
			if s.Node != "Bitmap Index Scan" {
				reads = append(reads, s.Node)
			}
		case s.Table != "":
			reads = append(reads, s.Node)
		case s.Node == "Insert":
			reads = append(reads, s.Node)
		}
	}
	for i := range reads {
		reads[i] = strings.TrimPrefix(reads[i], "Parallel ")
	}
	if len(joins) > 0 {
		return strings.Join(joins, ", "), strings.Join(append(unique(reads), unique(indexes)...), ", ")
	}
	if len(reads) == 0 {
		return "Result", ""
	}
	return strings.Join(unique(reads), ", "), strings.Join(unique(indexes), ", ")
}

func unique(items []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, x := range items {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func (c comparison) tables(open planner.Answer) []TableView {
	biggest := 1.0
	for _, t := range c.now.tables {
		biggest = math.Max(biggest, t.Size.Total())
	}
	columns := map[string][]string{}
	read, indexes := map[string]bool{}, map[string]bool{}
	if open.Problem == "" {
		columns = planner.ColumnsUsed(c.now.model, open.Used.Plan)
		for _, s := range open.Used.Steps {
			read[s.Table] = true
			indexes[s.Table+"\x00"+s.Index] = true
			if s.Node == "Bitmap Index Scan" { // names no table
				indexes["\x00"+s.Index] = true
			}
		}
	}
	var out []TableView
	for _, t := range c.now.tables {
		v := TableView{
			Key: t.Key(), Size: sayBytes(t.Size.Total()), Rows: sayCount(t.Rows), Used: read[t.Key()],
			Heap: t.Size.Rows / biggest * 100, Index: t.Size.IndexTotal() / biggest * 100, Dead: t.Size.Dead / biggest * 100,
		}
		links := map[string]schema.ForeignKey{}
		for _, k := range t.ForeignKeys {
			if len(k.Columns) == 1 {
				links[k.Columns[0]] = k
			}
		}
		for _, col := range t.Columns {
			x := ColumnView{Name: col.Name, Type: shortType(col.Type), Distinct: math.Round(t.Spread[col.Name].Distinct)}
			if k, ok := links[col.Name]; ok {
				x.Link, x.LinkTo = k.References, k.RefColumns[0]
			}
			for _, name := range columns[t.Key()] {
				x.Used = x.Used || name == col.Name
			}
			v.Columns = append(v.Columns, x)
		}
		for n, i := range t.Indexes {
			x := IndexView{Name: i.Name, Label: label(i), Used: indexes[t.Key()+"\x00"+i.Name] || indexes["\x00"+i.Name]}
			switch {
			case x.Used:
				x.Note = "used by this query"
			case len(c.serves(i.Name)) > 0:
				x.Note = "used by other queries"
			case i.Primary:
				x.Note = "primary key"
			case i.Unique:
				x.Note = "keeps values unique"
			default:
				x.Note = "not used by any query"
			}
			x.Note = sayBytes(t.Size.Indexes[n]) + ", " + x.Note
			v.Indexes = append(v.Indexes, x)
		}
		out = append(out, v)
	}
	return out
}

// shortType uses the names that people type.
func shortType(name string) string {
	for _, r := range [][2]string{{"timestamp with time zone", "timestamptz"}, {"timestamp without time zone", "timestamp"}, {"time without time zone", "time"}, {"time with time zone", "timetz"}, {"character varying", "varchar"}, {"character", "char"}, {"double precision", "double"}} {
		if rest, ok := strings.CutPrefix(name, r[0]); ok {
			return r[1] + rest
		}
	}
	return name
}

func label(i schema.Index) string {
	s := strings.Join(i.Columns, ", ")
	if i.Method != "btree" && i.Method != "" {
		s += " using " + i.Method
	}
	if i.Partial {
		s += ", some rows"
	}
	return s
}

// serves names the queries that use an index.
func (c comparison) serves(index string) []string {
	var out []string
	for n, a := range c.after {
		for _, s := range a.Used.Steps {
			if s.Index == index {
				out = append(out, c.d.Now.Queries[n].Name)
				break
			}
		}
	}
	return out
}
