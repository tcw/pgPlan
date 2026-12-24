package planner

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/spread"
	"github.com/tcw/pgPlan/internal/storage"
)

var sandbox *Sandbox

func TestMain(m *testing.M) {
	cache, err := os.UserCacheDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	sandbox, err = Start(context.Background(), Config{CacheDir: filepath.Join(cache, "pg4sight"), Log: io.Discard})
	if err != nil {
		fmt.Fprintln(os.Stderr, "These tests need a local Postgres, which can't run as root:", err)
		os.Exit(1)
	}
	code := m.Run()
	sandbox.Close()
	os.Exit(code)
}

const shop = `
create table customers(id bigint primary key, email text not null unique, country text not null, created_at timestamptz not null);
create table orders(id bigint primary key, customer_id bigint not null references customers, status text not null, total numeric(12,2) not null, created_at timestamptz not null);
create table order_items(id bigint primary key, order_id bigint not null references orders, sku text not null, quantity int not null);
create index on orders (created_at);`

func model(s schema.Schema, rows map[string]float64) Model {
	m := Model{Extensions: s.Extensions, Enums: s.Enums, Server: Server{MemoryGB: 16, SortMB: 4, RandomCost: 4}}
	for _, t := range s.Tables {
		if rows[t.Key()] == 0 {
			rows[t.Key()] = t.Rows
		}
	}
	for _, t := range s.Tables {
		cols := spread.Table(s, t, spread.Input{Rows: rows, Days: 1095})
		n := rows[t.Key()]
		m.Tables = append(m.Tables, Table{Table: t, Rows: n, Spread: cols, Size: storage.Table(t, cols, n, 0)})
	}
	return m
}

func load(t *testing.T, script string) schema.Schema {
	t.Helper()
	l, err := sandbox.Load(t.Context(), script)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Notes) > 0 {
		t.Fatalf("notes: %q", l.Notes)
	}
	return l.Schema
}

func plan(t *testing.T, m Model, sql, way string) Answer {
	t.Helper()
	r, err := sandbox.Plan(t.Context(), m, []Query{{sql, way}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r.Answers[0]
}

var big = map[string]float64{"customers": 55e6, "orders": 2.3e9, "order_items": 6.9e9}

func TestLoadReadsTheSchema(t *testing.T) {
	s := load(t, shop)
	if len(s.Tables) != 3 {
		t.Fatalf("got %d tables", len(s.Tables))
	}
	orders, _ := s.Table("orders")
	if len(orders.Columns) != 5 || len(orders.Indexes) != 2 || len(orders.ForeignKeys) != 1 || orders.ForeignKeys[0].References != "customers" {
		t.Errorf("got %+v", orders)
	}
	// Writing the schema out and loading it again must give the same schema.
	if again := load(t, schema.Script(s)); fmt.Sprint(again) != fmt.Sprint(s) {
		t.Errorf("a round trip changed the schema:\n%v\n%v", s, again)
	}
}

func TestLoadUnusualSchema(t *testing.T) {
	l, err := sandbox.Load(t.Context(), `
		create extension citext;
		create schema app;
		create type app.mood as enum ('ok', 'it''s bad');
		create domain positive as int check (value > 0);
		create table app."User Table" (id uuid primary key, "Order" app.mood, mail citext, n positive, tags text[], gone int);
		alter table app."User Table" drop column gone;
		create unique index on app."User Table" (lower(mail)) where n > 5;
		create index on app."User Table" using gin (tags);
		create table logs (at timestamptz not null, id int) partition by range (at);
		create table logs_1 partition of logs for values from ('2026-01-01') to ('2026-02-01');
		create view v as select 1;
		insert into logs values (now(), 1);
		create table broken (x no_such_type);
		copy logs to program 'touch /tmp/pg4sight-must-not-exist';`)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Schema.Tables) != 2 || len(l.Notes) != 2 {
		t.Fatalf("got %d tables and notes %q", len(l.Schema.Tables), l.Notes)
	}
	m := model(l.Schema, map[string]float64{"app.User Table": 1e6, "logs": 1e8})
	a := plan(t, m, `select * from app."User Table" where lower(mail) = $1 and n > 5`, "")
	if a.Problem != "" || a.Used.Plan.Index == "" && a.Used.Plan.Plans[0].Index == "" {
		t.Errorf("got %+v", a)
	}
	if again := load(t, schema.Script(l.Schema)); len(again.Tables) != 2 || len(again.Tables[0].Indexes) != 3 {
		t.Errorf("a round trip changed the schema: %+v", again)
	}
}

func TestScriptsRunWithoutAdminRights(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x")
	l, err := sandbox.Load(t.Context(), `do $$ begin execute 'copy (select 1) to program ''touch `+path+`'''; end $$;`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil || len(l.Notes) != 1 {
		t.Errorf("a script ran a program, notes %q", l.Notes)
	}
}

func TestPlansFollowSizeAndIndexes(t *testing.T) {
	s := load(t, shop)
	const history = "select * from orders where customer_id = $1 order by created_at desc"
	m := model(s, big)
	before := plan(t, m, history, "")
	if before.Used.Plan.shape() == "" || !strings.Contains(before.Used.Plan.shape(), "Seq Scan") {
		t.Errorf("without an index: %s", before.Used.Plan.shape())
	}
	if len(before.Ways) < 2 {
		t.Errorf("got %d ways to run it", len(before.Ways))
	}
	advice, ok, err := sandbox.Advise(t.Context(), m, Query{SQL: history})
	if err != nil || !ok {
		t.Fatalf("no advice: %v", err)
	}
	if advice.Table != "orders" || advice.Index.Columns[0] != "customer_id" || advice.Way.MS > before.Used.MS/100 {
		t.Errorf("advised %s %v", advice.Table, advice.Index.Columns)
	}
	if after := plan(t, m, history, ""); after.Used.MS != before.Used.MS {
		t.Errorf("asking for advice changed the plan from %v to %v ms", before.Used.MS, after.Used.MS)
	}
	small := plan(t, model(s, map[string]float64{"customers": 10, "orders": 50, "order_items": 100}), "select * from orders where id = $1", "")
	if small.Used.Plan.Type != "Seq Scan" {
		t.Errorf("a tiny table should be read whole, got %s", small.Used.Plan.shape())
	}
}

func TestChooseAWay(t *testing.T) {
	m := model(load(t, shop), big)
	const sql = "select * from orders where id = $1"
	a := plan(t, m, sql, "")
	for _, w := range a.Ways[1:] {
		b := plan(t, m, sql, w.Key)
		if !b.Forced || b.Used.Key != w.Key || b.Used.MS != w.MS {
			t.Errorf("chose %s, got %s", w.Key, b.Used.Key)
		}
	}
}

func TestProblems(t *testing.T) {
	m := model(load(t, shop), big)
	for sql, want := range map[string]string{
		"":                            "Write a query",
		"select 1; drop table orders": "one statement",
		"drop table orders":           "Only select",
		"select nope from orders":     `column "nope" does not exist`,
		"select * from orders where":  "syntax error",
	} {
		if a := plan(t, m, sql, ""); !strings.Contains(a.Problem, want) {
			t.Errorf("%q: got %q", sql, a.Problem)
		}
	}
	if a := plan(t, m, "select * from orders limit 1", ""); a.Problem != "" {
		t.Errorf("a good query fails after bad ones: %s", a.Problem)
	}
}

func TestChangesAreQuick(t *testing.T) {
	s := load(t, shop)
	queries := []Query{{SQL: "select * from orders where customer_id=$1"}, {SQL: "select count(*) from orders"}, {SQL: "select * from orders where id=$1"}}
	for _, scale := range []float64{1, 1.1, 10, 1000, 1} {
		rows := map[string]float64{}
		for k, v := range big {
			rows[k] = v * scale
		}
		start := time.Now()
		if _, err := sandbox.Plan(t.Context(), model(s, rows), queries, 0); err != nil {
			t.Fatal(err)
		}
		took := time.Since(start)
		t.Logf("%v times the size: %v", scale, took)
		if scale <= 10 && took > 2*time.Second {
			t.Errorf("%v times the size took %v", scale, took)
		}
	}
}

// Plans for pretend tables must match plans for the same tables with rows.
func TestPretendMatchesReal(t *testing.T) {
	if testing.Short() {
		t.Skip("loads a million rows")
	}
	ctx := t.Context()
	l, err := sandbox.Load(ctx, shop)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sandbox.admin.Exec(ctx, "create database real_rows owner "+designer+" template template0"); err != nil {
		t.Fatal(err)
	}
	defer sandbox.admin.Exec(context.Background(), "drop database real_rows with (force)")
	real, err := sandbox.connect(ctx, designer, "real_rows")
	if err != nil {
		t.Fatal(err)
	}
	defer real.Close(context.Background())
	if _, err := real.Exec(ctx, "set statement_timeout = 0"); err != nil {
		t.Fatal(err)
	}
	for _, sql := range append(schema.Split(shop),
		"insert into customers select g, 'user'||g||'@example.com', chr(65+(g%200)/26)||chr(65+(g%200)%26), now()-interval '1095 days'*(1-g/25000.0) from generate_series(1,25000) g",
		"insert into orders select g, 1+floor(random()*25000), (array['new','paid','sent','done','back'])[1+floor(random()*5)], round((random()*1000)::numeric,2), now()-interval '1095 days'*(1-g/1000000.0) from generate_series(1,1000000) g",
		"alter table order_items drop constraint order_items_order_id_fkey",
		"insert into order_items select g, 1+(g::bigint*7919)%1000000, 'sku'||floor(random()*50000), 1+floor(random()*10) from generate_series(1,2000000) g",
		"create index on orders (customer_id, created_at)",
		"vacuum analyze") {
		if _, err := real.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	orders := &l.Schema.Tables[1]
	orders.Indexes = append(orders.Indexes, schema.NewIndex(*orders, []string{"customer_id", "created_at"}, orders.Indexes))
	sku := &l.Schema.Tables[2].Columns[2]
	sku.Measured, sku.Distinct, sku.Width = true, 50000, 9
	m := model(l.Schema, map[string]float64{"customers": 25000, "orders": 1e6, "order_items": 2e6})

	for _, t2 := range m.Tables {
		for n, i := range t2.Indexes {
			var bytes float64
			if err := real.QueryRow(ctx, "select pg_relation_size($1::text::regclass)::float8", i.Name).Scan(&bytes); err != nil {
				t.Fatal(err)
			}
			t.Logf("index %-32s real %6.1f MB, calculated %6.1f MB", i.Name, bytes/1e6, t2.Size.Indexes[n]/1e6)
		}
		var bytes float64
		if err := real.QueryRow(ctx, "select pg_relation_size($1::text::regclass)::float8", t2.Name).Scan(&bytes); err != nil {
			t.Fatal(err)
		}
		if off := math.Abs(t2.Size.Rows/bytes - 1); off > 0.15 {
			t.Errorf("%s: real %.1f MB, calculated %.1f MB", t2.Name, bytes/1e6, t2.Size.Rows/1e6)
		}
	}
	for _, sql := range strings.Split(`select * from orders where created_at > now() - interval '7 days' order by created_at desc limit 50
select * from orders where customer_id = $1 order by created_at desc
select * from orders where customer_id = 77 order by created_at desc limit 5
select * from order_items where order_id = $1
select c.country, sum(o.total) from orders o join customers c on c.id = o.customer_id where o.created_at >= now() - interval '25 days' group by c.country order by 2 desc
update orders set status = $2 where id = $1
delete from orders where created_at < now() - interval '1000 days'
select count(*) from orders
select count(*) from orders where status = 'paid'
select * from orders where created_at > now() - interval '300 days'
select * from customers where email = $1
select * from customers where country = 'AB'
select o.* from orders o join customers c on c.id = o.customer_id where c.email = $1
select i.* from order_items i join orders o on o.id = i.order_id where o.customer_id = $1
select status, count(*) from orders group by status
select customer_id, count(*) from orders group by customer_id order by 2 desc limit 10
select * from orders order by total desc limit 10
select * from orders order by id desc limit 20
select max(created_at) from orders where customer_id = $1
select sku, sum(quantity) from order_items group by sku order by 2 desc limit 20`, "\n") {
		a := plan(t, m, sql, "")
		if a.Problem != "" {
			t.Errorf("%s: %s", sql, a.Problem)
			continue
		}
		planner := sandbox.planner
		sandbox.planner = real
		actual, err := sandbox.explain(ctx, m.Server, sql, "")
		sandbox.planner = planner
		if err != nil {
			t.Fatal(err)
		}
		if got, want := a.Used.Plan.shape(), actual.shape(); got != want {
			t.Errorf("%s\n  pretend %s cost %.0f\n  real    %s cost %.0f", sql, got, a.Used.Cost, want, actual.Total)
		}
		if !strings.Contains(sql, "$") && !strings.HasPrefix(sql, "delete") {
			start := time.Now()
			if _, err := real.Exec(ctx, sql); err == nil {
				t.Logf("estimated %7.1f ms, took %7.1f ms: %s", a.Used.MS, float64(time.Since(start).Microseconds())/1000, sql)
			}
		}
	}
}

func TestConnectToAnotherPostgres(t *testing.T) {
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	own, err := Start(ctx, Config{CacheDir: filepath.Join(cache, "pg4sight"), Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	address := fmt.Sprintf("postgres://%s:%s@localhost:%d/postgres?sslmode=disable", admin, own.server.Password, own.server.Port)
	m := model(load(t, shop), big)
	for range 2 { // the second time finds what the first one left
		s, err := Connect(ctx, address)
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.Plan(ctx, m, []Query{{"select * from orders where id = 7", ""}}, 0)
		s.Close()
		if err != nil || r.Answers[0].Problem != "" {
			t.Fatalf("got %v, %+v", err, r)
		}
	}

	s, err := Connect(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	conn, err := own.connect(ctx, admin, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "select pg_terminate_backend(pid) from pg_stat_activity where pid <> pg_backend_pid() and backend_type = 'client backend'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(ctx, shop); err != nil {
		t.Errorf("it did not connect again: %v", err)
	}
	if _, err := conn.Exec(ctx, "create database customers"); err != nil {
		t.Fatal(err)
	}
	if s, err := Connect(ctx, address); err == nil || !strings.Contains(err.Error(), "customers") {
		if err == nil {
			s.Close()
		}
		t.Errorf("a Postgres with someone's database in it was accepted: %v", err)
	}
}
