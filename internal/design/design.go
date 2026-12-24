// Package design holds a database design that is being experimented with, and
// works out what the experiment does to every query, table and vacuum.
package design

import (
	"fmt"
	"math"
	"regexp"

	"github.com/tcw/pgPlan/internal/planner"
	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/spread"
	"github.com/tcw/pgPlan/internal/storage"
	"github.com/tcw/pgPlan/internal/vacuum"
)

// Design is everything a person has entered. It is the only state there is,
// and lives in the browser.
type Design struct {
	Name   string        `json:"name"`
	Script string        `json:"script"` // the SQL that made the schema
	Schema schema.Schema `json:"schema"`
	Start  Settings      `json:"start"` // what changes are compared with
	Now    Settings      `json:"now"`
	Notes  []string      `json:"notes,omitempty"` // what could not be read
}

// Settings are the parts of a design that can be changed freely.
type Settings struct {
	Scale   float64          `json:"scale"` // multiplies every table
	Days    float64          `json:"days"`  // how far back the data goes
	Server  Server           `json:"server"`
	Vacuum  Vacuum           `json:"vacuum"`
	Tables  map[string]Table `json:"tables"` // by table key
	Queries []Query          `json:"queries"`
}

type Server struct {
	MemoryGB   float64 `json:"memoryGB"`
	SortMB     float64 `json:"sortMB"`
	RandomCost float64 `json:"randomCost"`
}

type Vacuum struct {
	AutoLimit   float64 `json:"autoLimit"`   // cost limit, 0 for none
	ManualLimit float64 `json:"manualLimit"` // the same for a vacuum by hand
	MemoryMB    float64 `json:"memoryMB"`
	OpenHours   float64 `json:"openHours"` // longest open transaction
}

type Table struct {
	Rows     float64            `json:"rows"`
	Changes  float64            `json:"changes"`          // rows changed a day
	DeadPart float64            `json:"deadShare"`        // autovacuum_vacuum_scale_factor
	Yearly   *float64           `json:"yearly,omitempty"` // rows gained a year, when set by hand
	KeepSize bool               `json:"keepSize"`         // vacuum_truncate off
	Distinct map[string]float64 `json:"distinct,omitempty"`
	Indexes  []schema.Index     `json:"indexes"`
}

type Query struct {
	Name string `json:"name"`
	SQL  string `json:"sql"`
	Way  string `json:"way,omitempty"` // a plan chosen by hand
}

// Defaults are Postgres 18's own settings on a small server.
func Defaults() Settings {
	return Settings{
		Scale:  1,
		Days:   1095,
		Server: Server{MemoryGB: 16, SortMB: 4, RandomCost: 4},
		Vacuum: Vacuum{AutoLimit: 200, MemoryMB: 64},
		Tables: map[string]Table{},
	}
}

// New starts a design from a schema, guessing the sizes that are not known.
func New(name, script string, s schema.Schema, notes []string) Design {
	set := Defaults()
	rows := guessRows(s)
	for _, t := range s.Tables {
		changes := t.ChangesPerDay
		if t.Rows == 0 {
			changes = math.Round(rows[t.Key()] * 0.005)
		}
		set.Tables[t.Key()] = Table{Rows: rows[t.Key()], Changes: changes, DeadPart: 0.2, Indexes: t.Indexes}
	}
	set.Queries = starters(s, rows)
	return Design{Name: name, Script: script, Schema: s, Start: set, Now: set, Notes: notes}
}

// guessRows gives a table ten times the rows of the biggest table it links to.
func guessRows(s schema.Schema) map[string]float64 {
	known := false
	for _, t := range s.Tables {
		known = known || t.Rows > 0
	}
	out := map[string]float64{}
	var rows func(key string, depth int) float64
	rows = func(key string, depth int) float64 {
		if n, ok := out[key]; ok {
			return n
		}
		t, _ := s.Table(key)
		n := 100_000.0
		if known {
			n = math.Max(1, t.Rows)
		} else if depth < 4 {
			for _, k := range t.ForeignKeys {
				if k.References != key {
					n = math.Max(n, rows(k.References, depth+1)*10)
				}
			}
			n = math.Min(n, 1e8)
		}
		if depth == 0 {
			out[key] = n
		}
		return n
	}
	for _, t := range s.Tables {
		rows(t.Key(), 0)
	}
	return out
}

var timeName = regexp.MustCompile(`^(timestamp|date)`)

// starters suggests a few ordinary queries, so that there is something to
// look at before a person adds their own.
func starters(s schema.Schema, rows map[string]float64) []Query {
	var out []Query
	for _, t := range s.Tables {
		for _, k := range t.ForeignKeys {
			if len(k.Columns) == 1 && len(out) < 4 {
				out = append(out, Query{Name: t.Name + " by " + k.Columns[0], SQL: fmt.Sprintf("select * from %s\nwhere %s = $1;", t.SQLName(), schema.Quote(k.Columns[0]))})
			}
		}
	}
	biggest := -1
	for n, t := range s.Tables {
		if biggest < 0 || rows[t.Key()] > rows[s.Tables[biggest].Key()] {
			biggest = n
		}
	}
	if biggest >= 0 {
		t := s.Tables[biggest]
		for _, c := range t.Columns {
			if timeName.MatchString(c.Type) {
				out = append(out, Query{Name: "Latest " + t.Name, SQL: fmt.Sprintf("select * from %s\norder by %s desc\nlimit 50;", t.SQLName(), schema.Quote(c.Name))})
				break
			}
		}
		out = append(out, Query{Name: "Count " + t.Name, SQL: fmt.Sprintf("select count(*) from %s;", t.SQLName())})
	}
	return out
}

// Edit moves a design to a changed schema. Sizes, queries and the indexes that
// were added or removed by hand stay as they were where they still make sense.
func Edit(old Design, script string, s schema.Schema, notes []string) Design {
	keepMeasured(old.Schema, s)
	d := New(old.Name, script, s, notes)
	move := func(from Settings, own bool) Settings {
		to := from
		to.Tables = map[string]Table{}
		for _, t := range s.Tables {
			key := t.Key()
			set, ok := from.Tables[key]
			if !ok {
				to.Tables[key] = d.Now.Tables[key]
				continue
			}
			before, _ := old.Schema.Table(key)
			var indexes []schema.Index
			for _, i := range t.Indexes {
				removed := own && holds(before.Indexes, i) && !holds(set.Indexes, i)
				if !removed {
					indexes = append(indexes, i)
				}
			}
			for _, i := range set.Indexes {
				if own && i.Simple && !holds(before.Indexes, i) && !holds(indexes, i) && hasColumns(t, i.Columns) {
					indexes = append(indexes, i)
				}
			}
			set.Indexes = indexes
			to.Tables[key] = set
		}
		return to
	}
	d.Start, d.Now = move(old.Start, false), move(old.Now, true)
	return d
}

// keepMeasured copies what was measured in a real database to the columns that
// are still the same.
func keepMeasured(old, s schema.Schema) {
	for _, t := range s.Tables {
		before, _ := old.Table(t.Key())
		for n, c := range t.Columns {
			if b, ok := before.Column(c.Name); ok && b.Measured && b.Type == c.Type {
				b.NotNull = c.NotNull
				t.Columns[n] = b
			}
		}
	}
}

func holds(list []schema.Index, i schema.Index) bool {
	for _, x := range list {
		if x.Same(i) {
			return true
		}
	}
	return false
}

func hasColumns(t schema.Table, names []string) bool {
	for _, n := range names {
		if _, ok := t.Column(n); !ok {
			return false
		}
	}
	return true
}

// repair fills in what a design file may lack, so that sums stay possible.
func repair(d Design) Design {
	fix := func(s Settings) Settings {
		def := Defaults()
		positive := func(x *float64, instead float64) {
			if *x <= 0 {
				*x = instead
			}
		}
		positive(&s.Scale, def.Scale)
		positive(&s.Days, def.Days)
		positive(&s.Server.MemoryGB, def.Server.MemoryGB)
		positive(&s.Server.SortMB, def.Server.SortMB)
		positive(&s.Server.RandomCost, def.Server.RandomCost)
		positive(&s.Vacuum.MemoryMB, def.Vacuum.MemoryMB)
		return s
	}
	d.Start, d.Now = fix(d.Start), fix(d.Now)
	return d
}

// table is everything worked out about one table under some settings.
type table struct {
	planner.Table
	Set     Table
	Changes float64 // rows a day
	Trigger float64 // dead rows that start autovacuum
	Kept    float64 // dead rows that an open transaction protects
	Dead    float64 // just before a vacuum
	Every   float64 // days between vacuums
}

type world struct {
	tables []table
	model  planner.Model
	total  float64 // bytes
}

// build works out sizes and value spread under some settings.
func build(s schema.Schema, set Settings) world {
	in := spread.Input{Rows: map[string]float64{}, Distinct: map[string]map[string]float64{}, Days: math.Max(1, set.Days)}
	scale := set.Scale
	for _, t := range s.Tables {
		in.Rows[t.Key()] = math.Max(1, math.Round(set.Tables[t.Key()].Rows*scale))
		in.Distinct[t.Key()] = set.Tables[t.Key()].Distinct
	}
	w := world{model: planner.Model{Extensions: s.Extensions, Enums: s.Enums, Server: planner.Server(set.Server)}}
	for _, t := range s.Tables {
		own := set.Tables[t.Key()]
		t.Indexes = own.Indexes
		x := table{Set: own, Changes: own.Changes * scale}
		rows := in.Rows[t.Key()]
		x.Trigger = vacuum.Trigger(rows, own.DeadPart)
		x.Every = math.Inf(1)
		if x.Changes > 0 {
			x.Kept = x.Changes * set.Vacuum.OpenHours / 24
			x.Dead = x.Trigger + x.Kept
			x.Every = x.Trigger / x.Changes
		}
		cols := spread.Table(s, t, in)
		x.Table = planner.Table{Table: t, Rows: rows, Spread: cols, Size: storage.Table(t, cols, rows, x.Dead)}
		w.tables = append(w.tables, x)
		w.model.Tables = append(w.model.Tables, x.Table)
		w.total += x.Size.Total()
	}
	return w
}

func (w world) table(key string) (table, bool) {
	for _, t := range w.tables {
		if t.Key() == key {
			return t, true
		}
	}
	return table{}, false
}
