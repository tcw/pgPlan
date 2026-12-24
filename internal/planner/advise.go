package planner

import (
	"context"
	"regexp"
	"strings"

	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/storage"
)

// Advice is an index that would make a query faster.
type Advice struct {
	Table string // key
	Index schema.Index
	Way   Way
	Bytes float64
}

// Advise tries the indexes that could help q, one at a time, and returns the
// best one. It returns false when none makes a real difference.
func (s *Sandbox) Advise(ctx context.Context, m Model, q Query) (Advice, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.apply(ctx, m); err != nil {
		return Advice{}, false, err
	}
	q.Way = ""
	now, err := s.answer(ctx, m, q, false)
	if err != nil || now.Problem != "" || now.Used.MS < 2 {
		return Advice{}, false, err
	}
	// Put the model back when done, whatever happens.
	defer s.apply(context.WithoutCancel(ctx), m)

	var best Advice
	found := false
	for _, c := range candidates(m, now.Used.Plan) {
		try := m
		try.Tables = append([]Table(nil), m.Tables...)
		var bytes float64
		var index schema.Index
		for n, t := range try.Tables {
			if t.Key() != c.table {
				continue
			}
			index = schema.NewIndex(t.Table, c.columns, t.Indexes)
			dead := t.Size.Dead / t.Size.RowBytes
			t.Indexes = append(append([]schema.Index(nil), t.Indexes...), index)
			t.Size = storage.Table(t.Table, t.Spread, t.Rows, dead)
			bytes = t.Size.Indexes[len(t.Size.Indexes)-1]
			try.Tables[n] = t
		}
		if err := s.apply(ctx, try); err != nil {
			return Advice{}, false, err
		}
		a, err := s.answer(ctx, try, q, false)
		if err != nil {
			return Advice{}, false, err
		}
		if a.Problem != "" || !uses(a.Used.Plan, index.Name) || a.Used.MS > now.Used.MS*0.5 {
			continue
		}
		// A clearly faster index wins, and otherwise the smaller one.
		if !found || a.Used.MS < best.Way.MS*0.75 || a.Used.MS < best.Way.MS*1.33 && bytes < best.Bytes*0.95 {
			best, found = Advice{Table: c.table, Index: index, Way: a.Used, Bytes: bytes}, true
		}
	}
	return best, found, nil
}

func uses(n Node, index string) bool {
	if n.Index == index {
		return true
	}
	for _, p := range n.Plans {
		if uses(p, index) {
			return true
		}
	}
	return false
}

type candidate struct {
	table   string
	columns []string
}

// wanted collects how a query uses the columns of one table.
type wanted struct {
	table               Table
	equal, joined, rest []string
	order               []string
}

const ident = `("(?:[^"]|"")+"|[a-z_][\w$]*)`

var (
	condition = regexp.MustCompile(`\(?\b?` + ident + `\.` + ident + `\)?(?:::[\w ]+)?\s*(=|<=|>=|<|>)\s*(ANY\b)?`)
	reversed  = regexp.MustCompile(`(=)\s*\(?` + ident + `\.` + ident)
	ordered   = regexp.MustCompile(`^` + ident + `\.` + ident + `(\s+DESC)?$`)
)

// usage finds which columns a plan compares, joins and sorts by. The tables
// come in the order that the plan names them.
func usage(m Model, plan Node) []*wanted {
	aliases := map[string]*wanted{}
	var order []string
	var find func(Node)
	find = func(n Node) {
		if n.Alias != "" && n.Relation != "" && aliases[n.Alias] == nil {
			for _, t := range m.Tables {
				namespace := t.Schema
				if namespace == "" {
					namespace = "public"
				}
				if t.Name == n.Relation && namespace == n.Schema {
					aliases[n.Alias] = &wanted{table: t}
					order = append(order, n.Alias)
				}
			}
		}
		for _, p := range n.Plans {
			find(p)
		}
	}
	find(plan)
	at := func(alias, column string) (*wanted, string) {
		w := aliases[unquote(alias)]
		column = unquote(column)
		if w == nil {
			return nil, ""
		}
		if _, ok := w.table.Column(column); !ok {
			return nil, ""
		}
		return w, column
	}
	var look func(Node)
	look = func(n Node) {
		for _, text := range []string{n.Filter, n.IndexCond, n.RecheckCond, n.HashCond, n.MergeCond, n.JoinFilter} {
			if strings.Contains(text, " OR ") {
				continue // one index can't serve both sides
			}
			for _, c := range condition.FindAllStringSubmatch(text, -1) {
				w, name := at(c[1], c[2])
				if w == nil {
					continue
				}
				if c[3] == "=" {
					w.equal = add(w.equal, name)
				} else {
					w.rest = add(w.rest, name)
				}
			}
			for _, c := range reversed.FindAllStringSubmatch(text, -1) {
				if w, name := at(c[2], c[3]); w != nil {
					w.joined = add(w.joined, name)
				}
			}
		}
		for _, k := range n.SortKey {
			if c := ordered.FindStringSubmatch(k); c != nil {
				if w, name := at(c[1], c[2]); w != nil {
					w.order = add(w.order, name)
				}
			}
		}
		for _, p := range n.Plans {
			look(p)
		}
	}
	look(plan)
	var out []*wanted
	for _, alias := range order {
		out = append(out, aliases[alias])
	}
	return out
}

// ColumnsUsed lists the columns that a plan compares, joins or sorts by, by
// table key.
func ColumnsUsed(m Model, plan Node) map[string][]string {
	out := map[string][]string{}
	for _, w := range usage(m, plan) {
		key := w.table.Key()
		out[key] = append(out[key], w.equal...)
		out[key] = append(out[key], w.joined...)
		out[key] = append(out[key], w.rest...)
		out[key] = append(out[key], w.order...)
	}
	return out
}

func candidates(m Model, plan Node) []candidate {
	var out []candidate
	seen := map[string]bool{}
	propose := func(t Table, lists ...[]string) {
		var cols []string
		for _, l := range lists {
			for _, c := range l {
				cols = add(cols, c)
			}
		}
		if len(cols) == 0 {
			return
		}
		cols = cols[:min(3, len(cols))]
		id := t.Key() + "\x00" + strings.Join(cols, "\x00")
		if seen[id] {
			return
		}
		seen[id] = true
		for _, i := range t.Indexes {
			if i.Simple && strings.HasPrefix(strings.Join(i.Columns, "\x00")+"\x00", strings.Join(cols, "\x00")+"\x00") {
				return
			}
		}
		out = append(out, candidate{t.Key(), cols})
	}
	for _, w := range usage(m, plan) {
		t := w.table
		propose(t, w.equal)
		propose(t, w.equal, w.order)
		propose(t, w.equal, w.rest)
		propose(t, w.joined)
		propose(t, w.joined, w.order)
		propose(t, w.joined, w.equal)
		propose(t, w.rest)
		propose(t, w.order)
	}
	return out
}

func add(list []string, name string) []string {
	for _, x := range list {
		if x == name {
			return list
		}
	}
	return append(list[:len(list):len(list)], name)
}

func unquote(name string) string {
	if strings.HasPrefix(name, `"`) {
		return strings.ReplaceAll(strings.Trim(name, `"`), `""`, `"`)
	}
	return name
}
