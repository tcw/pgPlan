package design

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/tcw/pgPlan/internal/planner"
	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/vacuum"
)

// fixed answers with a time that depends on the size and indexes of orders.
type fixed struct{ asked int }

func (f *fixed) Plan(_ context.Context, m planner.Model, q []planner.Query, _ int) (planner.Result, error) {
	f.asked++
	var r planner.Result
	for range q {
		ms, node, index := m.Tables[1].Rows/1e4, "Seq Scan", ""
		if len(m.Tables[1].Indexes) > 1 {
			ms, node, index = 1, "Index Scan", m.Tables[1].Indexes[1].Name
		}
		w := planner.Way{MS: ms, Steps: []planner.Step{{Label: "Read", Node: node, Index: index, Table: "orders", Rows: 1, Pages: 5, IndexPages: 1}}}
		r.Answers = append(r.Answers, planner.Answer{Used: w, Ways: []planner.Way{w}})
	}
	return r, nil
}

func (f *fixed) Advise(context.Context, planner.Model, planner.Query) (planner.Advice, bool, error) {
	return planner.Advice{}, false, nil
}

func shop() schema.Schema {
	id := schema.Column{Name: "id", Type: "bigint", Length: 8, Align: 8, NotNull: true}
	key := func(t string) schema.Index {
		return schema.Index{Name: t + "_pkey", Columns: []string{"id"}, Unique: true, Primary: true, Constraint: true, Simple: true, Method: "btree"}
	}
	return schema.Schema{Tables: []schema.Table{
		{Schema: "public", Name: "customers", Columns: []schema.Column{id}, Indexes: []schema.Index{key("customers")}},
		{Schema: "public", Name: "orders", Columns: []schema.Column{id, {Name: "customer_id", Type: "bigint", Length: 8, Align: 8}}, Indexes: []schema.Index{key("orders")},
			ForeignKeys: []schema.ForeignKey{{Name: "fk", Columns: []string{"customer_id"}, References: "customers", RefColumns: []string{"id"}}}},
	}}
}

func withIndex(d Design) Design {
	t := d.Now.Tables["orders"]
	t.Indexes = append(t.Indexes[:1:1], schema.NewIndex(d.Schema.Tables[1], []string{"customer_id"}, t.Indexes))
	now := d.Now
	now.Tables = map[string]Table{"customers": d.Now.Tables["customers"], "orders": t}
	d.Now = now
	return d
}

func TestNewGuessesSizesAndQueries(t *testing.T) {
	d := New("x", "", shop(), nil)
	if d.Now.Tables["orders"].Rows != 10*d.Now.Tables["customers"].Rows {
		t.Errorf("got %v and %v rows", d.Now.Tables["orders"].Rows, d.Now.Tables["customers"].Rows)
	}
	if len(d.Now.Queries) == 0 || !strings.Contains(d.Now.Queries[0].SQL, "customer_id = $1") {
		t.Errorf("got queries %v", d.Now.Queries)
	}
}

func TestCircularLinksEnd(t *testing.T) {
	s := shop()
	s.Tables[0].ForeignKeys = []schema.ForeignKey{{Name: "back", Columns: []string{"id"}, References: "orders", RefColumns: []string{"id"}}}
	if d := New("x", "", s, nil); d.Now.Tables["orders"].Rows <= 0 {
		t.Error("no size")
	}
}

func TestReportShowsWhatChanged(t *testing.T) {
	d := withIndex(New("x", "", shop(), nil))
	v, err := NewService(&fixed{}).Look(t.Context(), d, Looking{Kind: vacuum.Auto})
	if err != nil {
		t.Fatal(err)
	}
	r := v.Report
	if r.SQL != "create index concurrently orders_customer_id_idx on orders (customer_id);" {
		t.Errorf("SQL: %s", r.SQL)
	}
	if len(r.Changes) != 1 || !strings.Contains(r.Head, "faster") || v.Queries[0].Trend != "faster" {
		t.Errorf("got %+v, %+v", r.Head, r.Changes)
	}
	if v.Index == nil || v.Index.Name != "orders_customer_id_idx" || !v.Index.Used {
		t.Errorf("the index picture should show the used index, got %+v", v.Index)
	}
}

func TestStartIsPlannedOnce(t *testing.T) {
	f := &fixed{}
	s, d := NewService(f), New("x", "", shop(), nil)
	for range 3 {
		if _, err := s.Look(t.Context(), d, Looking{}); err != nil {
			t.Fatal(err)
		}
	}
	if f.asked != 4 {
		t.Errorf("asked %d times", f.asked)
	}
}

func TestEditKeepsTheExperiment(t *testing.T) {
	d := withIndex(New("x", "", shop(), nil))
	o := d.Now.Tables["orders"]
	o.Rows = 777
	d.Schema.Tables[1].Columns[1].Measured, d.Schema.Tables[1].Columns[1].Distinct = true, 42
	d.Now.Tables["orders"] = o
	s := shop()
	s.Tables = append(s.Tables, schema.Table{Schema: "public", Name: "extra", Columns: s.Tables[0].Columns})
	e := Edit(d, "", s, nil)
	if got := e.Now.Tables["orders"]; got.Rows != 777 || len(got.Indexes) != 2 {
		t.Errorf("orders changed: %+v", got)
	}
	if c := e.Schema.Tables[1].Columns[1]; !c.Measured || c.Distinct != 42 {
		t.Errorf("measured numbers were lost: %+v", c)
	}
	if len(e.Start.Tables["orders"].Indexes) != 1 || e.Now.Tables["extra"].Rows == 0 {
		t.Errorf("start %+v, extra %+v", e.Start.Tables["orders"], e.Now.Tables["extra"])
	}
}

func TestYears(t *testing.T) {
	d := New("x", "", shop(), nil)
	o := d.Now.Tables["orders"]
	o.Rows = 6e6 // 600 ms now, and 200 ms more each year
	d.Now.Tables["orders"] = o
	v, err := NewService(&fixed{}).Years(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	if v.Head != "It holds until year 2" {
		t.Errorf("got %q, events %+v", v.Head, v.Events)
	}
	if len(v.Years) != 6 || len(v.Queries[0].Cells) != 6 || v.Tables[1].Growth != "2 million rows" {
		t.Errorf("got %+v", v.Tables)
	}
}

func TestLookSurvivesABrokenDesign(t *testing.T) {
	d := New("x", "", shop(), nil)
	d.Now = Settings{Queries: d.Now.Queries}
	if _, err := NewService(&fixed{}).Look(t.Context(), d, Looking{Query: 99, Table: "nope", Kind: "?", Command: "?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewService(&fixed{}).Look(t.Context(), Design{}, Looking{Query: -1}); err != nil {
		t.Fatal(err)
	}
}

func TestSay(t *testing.T) {
	for got, want := range map[string]string{
		sayCount(2.3e9): "2.3 billion", sayCount(1234): "1,234", sayCount(55e6): "55 million",
		sayBytes(156e9): "156 GB", sayBytes(1.04e12): "1 TB", sayMS(0.01): "0.1 ms", sayMS(82_000): "82 s",
		saySeconds(60 * 60 * 2): "2 hours", saySeconds(1): "1 second", sayTimes(0.1): "10 times smaller",
		sayEvery(math.Inf(1)): "never", sayMB(4096): "4 GB",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
