package planner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tcw/pgPlan/internal/schema"
)

// Node is one step of a plan, as Postgres's EXPLAIN reports it.
type Node struct {
	Type         string   `json:"Node Type"`
	Relationship string   `json:"Parent Relationship"`
	Schema       string   `json:"Schema"`
	Relation     string   `json:"Relation Name"`
	Alias        string   `json:"Alias"`
	Index        string   `json:"Index Name"`
	Direction    string   `json:"Scan Direction"`
	Strategy     string   `json:"Strategy"`
	PartialMode  string   `json:"Partial Mode"`
	JoinType     string   `json:"Join Type"`
	Operation    string   `json:"Operation"`
	Parallel     bool     `json:"Parallel Aware"`
	Workers      int      `json:"Workers Planned"`
	Startup      float64  `json:"Startup Cost"`
	Total        float64  `json:"Total Cost"`
	Rows         float64  `json:"Plan Rows"`
	Width        float64  `json:"Plan Width"`
	SortKey      []string `json:"Sort Key"`
	GroupKey     []string `json:"Group Key"`
	Filter       string   `json:"Filter"`
	IndexCond    string   `json:"Index Cond"`
	RecheckCond  string   `json:"Recheck Cond"`
	HashCond     string   `json:"Hash Cond"`
	MergeCond    string   `json:"Merge Cond"`
	JoinFilter   string   `json:"Join Filter"`
	Plans        []Node   `json:"Plans"`
}

// Way is one way to run a query. Key is what to pass as Query.Way to choose it.
type Way struct {
	Key   string
	Plan  Node
	Cost  float64
	MS    float64
	Steps []Step
}

// Query is a statement to plan. Way chooses a plan by hand, and is empty to
// let Postgres choose.
type Query struct {
	SQL string
	Way string
}

// Answer is the plan for one query. Problem is set when it can't be planned.
type Answer struct {
	Problem string
	Used    Way
	Forced  bool
	Ways    []Way // cheapest first; only the used one unless all were asked for
}

// ways lists the settings that make Postgres show its other plans.
var ways = []struct{ key, set string }{
	{"", ""},
	{"no-table-scan", "seqscan"},
	{"no-index", "indexscan indexonlyscan bitmapscan"},
	{"no-index-scan", "indexscan indexonlyscan"},
	{"no-bitmap", "bitmapscan"},
	{"no-index-only", "indexonlyscan"},
	{"no-sort", "sort incremental_sort"},
	{"no-hash-join", "hashjoin"},
	{"no-nested-loop", "nestloop"},
	{"no-hash-merge", "hashjoin mergejoin"},
	{"no-nested-merge", "nestloop mergejoin"},
	{"no-nested-hash", "nestloop hashjoin"},
	{"index-order", "sort incremental_sort bitmapscan seqscan"},
}

// Result is what the sandbox knows about a model and its queries.
type Result struct {
	Answers []Answer
	Notes   []string
}

// Plan plans every query on the model. It finds all ways to run the query at
// index detail, or none when detail is negative.
func (s *Sandbox) Plan(ctx context.Context, m Model, queries []Query, detail int) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.apply(ctx, m); err != nil {
		return Result{}, err
	}
	r := Result{Notes: append([]string(nil), s.applied.notes...)}
	for n, q := range queries {
		a, err := s.answer(ctx, m, q, n == detail)
		if err != nil {
			return Result{}, err
		}
		r.Answers = append(r.Answers, a)
	}
	return r, nil
}

func (s *Sandbox) answer(ctx context.Context, m Model, q Query, all bool) (Answer, error) {
	statement, problem := one(q.SQL)
	if problem != "" {
		return Answer{Problem: problem}, nil
	}
	est := newEstimator(m, statement)
	seen := map[string]bool{}
	var a Answer
	for _, w := range ways {
		if w.key != "" && !all && w.key != q.Way {
			continue
		}
		plan, err := s.explain(ctx, m.Server, statement, w.set)
		if err != nil {
			var pg *pgconn.PgError
			if !errors.As(err, &pg) {
				return Answer{}, fmt.Errorf("plan a query: %w", err)
			}
			if w.key == "" {
				return Answer{Problem: Explain(err)}, nil
			}
			continue
		}
		shape := plan.shape()
		if seen[shape] && w.key != q.Way {
			continue
		}
		way := Way{Key: w.key, Plan: plan, Cost: plan.Total}
		way.Steps, way.MS = est.steps(plan)
		if w.key == "" || w.key == q.Way && !seen[shape] {
			a.Used, a.Forced = way, w.key != ""
		}
		if !seen[shape] {
			a.Ways = append(a.Ways, way)
		}
		seen[shape] = true
	}
	first := a.Ways[0]
	rest := a.Ways[1:]
	sort.SliceStable(rest, func(i, j int) bool { return rest[i].Cost < rest[j].Cost })
	a.Ways = append([]Way{first}, rest...)
	return a, nil
}

// one checks that the text is a single statement that EXPLAIN can plan.
func one(sql string) (statement, problem string) {
	list := schema.Split(sql)
	switch {
	case len(list) == 0:
		return "", "Write a query to see how it runs."
	case len(list) > 1:
		return "", "Write one statement at a time."
	}
	word := strings.ToLower(strings.TrimLeft(strings.Join(strings.Fields(schema.Bare(list[0])), " "), "("))
	for _, w := range []string{"select", "insert", "update", "delete", "merge", "with", "values", "table"} {
		if strings.HasPrefix(word, w) {
			return list[0], ""
		}
	}
	return "", "Only select, insert, update, delete and merge can be planned."
}

func (s *Sandbox) explain(ctx context.Context, server Server, statement, off string) (Node, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "begin read only; set local work_mem = '%dkB'; set local random_page_cost = %g; set local effective_cache_size = '%dMB';",
		int64(server.SortMB*1024), server.RandomCost, int64(server.MemoryGB*1024*cacheShare))
	for _, name := range strings.Fields(off) {
		fmt.Fprintf(&b, " set local enable_%s = off;", name)
	}
	b.WriteString(" explain (generic_plan, verbose, format json) ")
	b.WriteString(statement)
	b.WriteString("\n;")
	results, err := s.planner.PgConn().Exec(ctx, b.String()).ReadAll()
	if _, e := s.planner.PgConn().Exec(ctx, "rollback").ReadAll(); err == nil {
		err = e
	}
	if err != nil {
		return Node{}, err
	}
	var text strings.Builder
	for _, r := range results {
		for _, row := range r.Rows {
			text.Write(row[0])
		}
	}
	var out []struct{ Plan Node }
	if err := json.Unmarshal([]byte(text.String()), &out); err != nil || len(out) != 1 {
		return Node{}, fmt.Errorf("read the plan: %w", err)
	}
	return out[0].Plan, nil
}

// shape tells plans apart by what they do, not by what they cost.
func (n Node) shape() string {
	var b strings.Builder
	if n.Type != "Gather" && n.Type != "Gather Merge" {
		fmt.Fprintf(&b, "%s|%s|%s|%s|%s(", n.Type, n.Alias, n.Index, n.Direction, n.Strategy)
	}
	for _, p := range n.Plans {
		b.WriteString(p.shape())
	}
	b.WriteString(")")
	return b.String()
}
