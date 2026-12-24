package schema

import (
	"fmt"
	"strings"
)

// CreateTable writes the statement that creates t without its indexes and
// links. typeOf may replace a column's type, for types that are not available.
func CreateTable(t Table, typeOf func(Column) string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "create table %s (", t.SQLName())
	for i, c := range t.Columns {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "\n  %s %s", Quote(c.Name), typeOf(c))
		if c.NotNull {
			b.WriteString(" not null")
		}
	}
	b.WriteString("\n)")
	return b.String()
}

// CreateIndex writes the statement that creates an index or the constraint
// that owns it.
func CreateIndex(t Table, i Index) string {
	switch {
	case i.Primary:
		return fmt.Sprintf("alter table %s add constraint %s primary key (%s)", t.SQLName(), Quote(i.Name), QuoteAll(i.Columns))
	case i.Constraint && i.Simple:
		return fmt.Sprintf("alter table %s add constraint %s unique (%s)", t.SQLName(), Quote(i.Name), QuoteAll(i.Columns))
	case !i.Simple:
		return i.Definition
	}
	unique := ""
	if i.Unique {
		unique = "unique "
	}
	return fmt.Sprintf("create %sindex %s on %s (%s)", unique, Quote(i.Name), t.SQLName(), QuoteAll(i.Columns))
}

// DropIndex writes the statement that removes an index. Removing a key also
// removes the links that depend on it.
func DropIndex(t Table, i Index) string {
	if i.Primary || i.Constraint {
		return fmt.Sprintf("alter table %s drop constraint %s cascade", t.SQLName(), Quote(i.Name))
	}
	name := Table{Schema: t.Schema, Name: i.Name}
	return "drop index " + name.SQLName()
}

// CreateEnum writes the statement that creates an enum type.
func CreateEnum(e Enum) string {
	labels := make([]string, len(e.Labels))
	for i, l := range e.Labels {
		labels[i] = "'" + strings.ReplaceAll(l, "'", "''") + "'"
	}
	return fmt.Sprintf("create type %s as enum (%s)", Table{Schema: e.Schema, Name: e.Name}.SQLName(), strings.Join(labels, ", "))
}

// AddForeignKey writes the statement that links t to another table.
func AddForeignKey(t Table, other Table, k ForeignKey) string {
	return fmt.Sprintf("alter table %s add constraint %s foreign key (%s) references %s (%s)",
		t.SQLName(), Quote(k.Name), QuoteAll(k.Columns), other.SQLName(), QuoteAll(k.RefColumns))
}

// Script writes the whole schema as SQL that a person can read and edit.
func Script(s Schema) string {
	var parts []string
	for _, e := range s.Extensions {
		parts = append(parts, "create extension if not exists "+Quote(e))
	}
	seen := map[string]bool{"public": true, "": true}
	need := func(name string) {
		if !seen[name] {
			seen[name] = true
			parts = append(parts, "create schema "+Quote(name))
		}
	}
	for _, e := range s.Enums {
		need(e.Schema)
		parts = append(parts, CreateEnum(e))
	}
	for _, t := range s.Tables {
		need(t.Schema)
		parts = append(parts, CreateTable(t, func(c Column) string { return c.Type }))
	}
	for _, t := range s.Tables {
		for _, i := range t.Indexes {
			parts = append(parts, CreateIndex(t, i))
		}
	}
	for _, t := range s.Tables {
		for _, k := range t.ForeignKeys {
			if other, ok := s.Table(k.References); ok {
				parts = append(parts, AddForeignKey(t, other, k))
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ";\n\n") + ";\n"
}
