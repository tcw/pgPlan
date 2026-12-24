// Package schema describes the tables, indexes and links of a Postgres
// database as plain data, and knows how to read them from SQL and catalogs.
package schema

import (
	"fmt"
	"regexp"
	"strings"
)

// Schema is everything pg4sight knows about the structure of a database.
type Schema struct {
	Extensions []string `json:"extensions,omitempty"`
	Enums      []Enum   `json:"enums,omitempty"`
	Tables     []Table  `json:"tables"`
}

type Enum struct {
	Schema string   `json:"schema"`
	Name   string   `json:"name"`
	Labels []string `json:"labels"`
}

type Table struct {
	Schema      string       `json:"schema"`
	Name        string       `json:"name"`
	Columns     []Column     `json:"columns"`
	Indexes     []Index      `json:"indexes"`
	ForeignKeys []ForeignKey `json:"foreignKeys,omitempty"`
	// Rows and ChangesPerDay are zero when they are not known.
	Rows          float64 `json:"rows,omitempty"`
	ChangesPerDay float64 `json:"changesPerDay,omitempty"`
}

// Column holds a column's type and, when they were read from a real database,
// the planner's summary numbers for it. Distinct follows pg_stats: a negative
// number is a share of the rows, and zero means not known.
type Column struct {
	Name        string  `json:"name"`
	Type        string  `json:"type"`
	Length      int     `json:"length"` // bytes, or -1 when it varies
	Align       int     `json:"align"`
	NotNull     bool    `json:"notNull,omitempty"`
	Measured    bool    `json:"measured,omitempty"`
	Distinct    float64 `json:"distinct,omitempty"`
	NullShare   float64 `json:"nullShare,omitempty"`
	Width       float64 `json:"width,omitempty"`
	Correlation float64 `json:"correlation,omitempty"`
}

// Index is one index. A Simple index is a plain btree over columns, which
// Columns describes in full. Any other index is described by Definition.
type Index struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	Unique     bool     `json:"unique,omitempty"`
	Primary    bool     `json:"primary,omitempty"`
	Constraint bool     `json:"constraint,omitempty"`
	Simple     bool     `json:"simple,omitempty"`
	Partial    bool     `json:"partial,omitempty"`
	Method     string   `json:"method"`
	Definition string   `json:"definition,omitempty"`
}

type ForeignKey struct {
	Name       string   `json:"name"`
	Columns    []string `json:"columns"`
	References string   `json:"references"` // the other table's Key
	RefColumns []string `json:"refColumns"`
}

// Key names a table uniquely, leaving out the schema when it is "public".
func (t Table) Key() string { return key(t.Schema, t.Name) }

func key(schema, name string) string {
	if schema == "public" || schema == "" {
		return name
	}
	return schema + "." + name
}

// SQLName is the table's name, quoted where needed, ready to put in SQL.
func (t Table) SQLName() string {
	if t.Schema == "public" || t.Schema == "" {
		return Quote(t.Name)
	}
	return Quote(t.Schema) + "." + Quote(t.Name)
}

// Column finds a column by name.
func (t Table) Column(name string) (Column, bool) {
	for _, c := range t.Columns {
		if c.Name == name {
			return c, true
		}
	}
	return Column{}, false
}

// Table finds a table by its Key.
func (s Schema) Table(key string) (Table, bool) {
	for _, t := range s.Tables {
		if t.Key() == key {
			return t, true
		}
	}
	return Table{}, false
}

// Same reports whether two indexes would do the same job.
func (i Index) Same(o Index) bool {
	if !i.Simple || !o.Simple {
		return i.Name == o.Name && i.Definition == o.Definition
	}
	return i.Unique == o.Unique && i.Primary == o.Primary && strings.Join(i.Columns, "\x00") == strings.Join(o.Columns, "\x00")
}

// NewIndex describes a plain btree index on columns of t, named the way
// Postgres would name it and different from the names in taken.
func NewIndex(t Table, columns []string, taken []Index) Index {
	base := t.Name + "_" + strings.Join(columns, "_") + "_idx"
	if len(base) > 60 {
		base = base[:56] + "_idx"
	}
	name := base
	for n := 1; ; n++ {
		free := true
		for _, i := range taken {
			free = free && i.Name != name
		}
		if free {
			break
		}
		name = fmt.Sprintf("%s%d", base, n)
	}
	return Index{Name: name, Columns: append([]string(nil), columns...), Simple: true, Method: "btree"}
}

var plainName = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Quote quotes an identifier when Postgres would need it.
func Quote(name string) string {
	if plainName.MatchString(name) && !reserved[name] {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// QuoteAll quotes and joins identifiers with commas.
func QuoteAll(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = Quote(n)
	}
	return strings.Join(out, ", ")
}

// reserved holds Postgres's reserved words, which must be quoted as names.
var reserved = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`all analyse analyze and any array as asc asymmetric authorization binary both case cast check collate collation column concurrently constraint create cross current_catalog current_date current_role current_schema current_time current_timestamp current_user default deferrable desc distinct do else end except false fetch for foreign freeze from full grant group having ilike in initially inner intersect into is isnull join lateral leading left like limit localtime localtimestamp natural not notnull null offset on only or order outer overlaps placing primary references returning right select session_user similar some symmetric system_user table tablesample then to trailing true union unique user using variadic verbose when where window with`) {
		m[w] = true
	}
	return m
}()
