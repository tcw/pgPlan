package schema

import (
	"reflect"
	"testing"
)

func TestSplit(t *testing.T) {
	tests := map[string]struct {
		script string
		want   []string
	}{
		"plain":            {"create table a(x int); create table b(y int);", []string{"create table a(x int)", "create table b(y int)"}},
		"no last ;":        {"select 1", []string{"select 1"}},
		"strings":          {`select 'a;b', "c;d", E'e\';f'; select 2`, []string{`select 'a;b', "c;d", E'e\';f'`, "select 2"}},
		"doubled quote":    {"select 'it''s; fine'; x", []string{"select 'it''s; fine'", "x"}},
		"backslash":        {`select 'c:\'; select 2`, []string{`select 'c:\'`, "select 2"}},
		"dollar quotes":    {"create function f() as $b$ a; $$ b; $b$; x", []string{"create function f() as $b$ a; $$ b; $b$", "x"}},
		"parameters":       {"select $1; select $2", []string{"select $1", "select $2"}},
		"comments":         {"-- one; two\nselect 1 /* a; /* b; */ c; */; -- end;", []string{"-- one; two\nselect 1 /* a; /* b; */ c; */"}},
		"psql commands":    {"\\restrict abc;\nselect 1;\n\\connect x\nselect 2;", []string{"select 1", "select 2"}},
		"copy":             {"copy t (a) from stdin;\n1;2\n'\n\\.\nselect 1;", []string{"copy t (a) from stdin", "select 1"}},
		"only a comment":   {"-- nothing", nil},
		"unfinished quote": {"select 'abc; def", []string{"select 'abc; def"}},
	}
	for name, tt := range tests {
		if got := Split(tt.script); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
}

func TestShapesSchema(t *testing.T) {
	tests := []struct {
		statement string
		yes       bool
		leftOut   string
	}{
		{"CREATE TABLE a (x int)", true, ""},
		{"-- a note\ncreate unique index on a (x)", true, ""},
		{"alter table a add primary key (x)", true, ""},
		{"ALTER TABLE ONLY a OWNER TO tom", false, ""},
		{"alter table a enable row level security", false, ""},
		{"insert into a values (1)", false, ""},
		{"copy a to program 'sh'", false, ""},
		{"create or replace view v as select 1", false, "view"},
		{"create materialized view v as select 1", false, "materialized view"},
		{"create trigger t before insert on a", false, "trigger"},
	}
	for _, tt := range tests {
		yes, leftOut := ShapesSchema(tt.statement)
		if yes != tt.yes || leftOut != tt.leftOut {
			t.Errorf("%q: got %v %q", tt.statement, yes, leftOut)
		}
	}
}

func TestNewIndexPicksAFreeName(t *testing.T) {
	table := Table{Name: "orders"}
	a := NewIndex(table, []string{"x"}, nil)
	b := NewIndex(table, []string{"x"}, []Index{a})
	if a.Name != "orders_x_idx" || b.Name != "orders_x_idx1" {
		t.Errorf("got %s and %s", a.Name, b.Name)
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{"a_1": "a_1", "Order": `"Order"`, "order": `"order"`, `a"b`: `"a""b"`} {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%s) = %s", in, got)
		}
	}
}
