package planner

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/spread"
	"github.com/tcw/pgPlan/internal/storage"
)

// Model is a database to plan for.
type Model struct {
	Extensions []string
	Enums      []schema.Enum
	Tables     []Table
	Server     Server
}

// Table is a table with its size and the spread of its values.
type Table struct {
	schema.Table
	Rows   float64
	Size   storage.Size
	Spread map[string]spread.Column
}

// Server holds the settings that change plans and times.
type Server struct {
	MemoryGB   float64
	SortMB     float64
	RandomCost float64
}

// applied remembers what the sandbox holds, so that a small change only
// touches what it affects.
type applied struct {
	shape   [32]byte // tables, columns and links
	indexes map[string][]schema.Index
	sizes   map[string][32]byte
	notes   []string
}

func hash(v any) [32]byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only plain data is hashed
	}
	return sha256.Sum256(b)
}

// apply makes the sandbox hold m. The caller holds the lock.
func (s *Sandbox) apply(ctx context.Context, m Model) error {
	if err := s.wake(ctx); err != nil {
		return err
	}
	type shape struct {
		Extensions []string
		Enums      []schema.Enum
		Tables     []schema.Table
	}
	sh := shape{Extensions: m.Extensions, Enums: m.Enums}
	for _, t := range m.Tables {
		bare := t.Table
		bare.Indexes, bare.Rows, bare.ChangesPerDay = nil, 0, 0
		sh.Tables = append(sh.Tables, bare)
	}
	want := hash(sh)
	if s.applied == nil || s.applied.shape != want || s.planner == nil || s.planner.IsClosed() {
		if err := s.rebuild(ctx, m); err != nil {
			s.applied = nil
			return err
		}
		s.applied.shape = want
	}
	for _, t := range m.Tables {
		if err := s.applyTable(ctx, t); err != nil {
			s.applied = nil
			return fmt.Errorf("prepare table %s: %w", t.Key(), err)
		}
	}
	return nil
}

func (s *Sandbox) rebuild(ctx context.Context, m Model) error {
	if s.planner != nil {
		s.planner.Close(ctx)
		s.planner = nil
	}
	s.admin.Close(ctx)
	root, err := s.connect(ctx, s.server.User, "postgres")
	if err != nil {
		return err
	}
	_, err = root.Exec(ctx, "drop database if exists "+planDB+" with (force)")
	if err == nil {
		_, err = root.Exec(ctx, "create database "+planDB+" owner "+designer+" template template0")
	}
	root.Close(ctx)
	if err != nil {
		return fmt.Errorf("make room for the design: %w", err)
	}
	if s.admin, err = s.connect(ctx, s.server.User, planDB); err != nil {
		return err
	}
	if s.planner, err = s.connect(ctx, designer, planDB); err != nil {
		return err
	}
	a := &applied{indexes: map[string][]schema.Index{}, sizes: map[string][32]byte{}}
	run := func(sql string) error { _, err := s.planner.Exec(ctx, sql); return err }
	for _, e := range m.Extensions {
		if err := run("create extension if not exists " + schema.Quote(e)); err != nil {
			a.notes = append(a.notes, fmt.Sprintf("The extension %s is not available here.", e))
		}
	}
	made := map[string]bool{"public": true, "": true}
	need := func(name string) error {
		if made[name] {
			return nil
		}
		made[name] = true
		return run("create schema " + schema.Quote(name))
	}
	for _, e := range m.Enums {
		if err := need(e.Schema); err != nil {
			return err
		}
		if err := run(schema.CreateEnum(e)); err != nil {
			return err
		}
	}
	for _, t := range m.Tables {
		if err := need(t.Schema); err != nil {
			return err
		}
		types := map[string]string{}
		for _, c := range t.Columns {
			known := false
			if err := s.planner.QueryRow(ctx, "select to_regtype($1) is not null", c.Type).Scan(&known); err != nil || !known {
				types[c.Name] = "text"
				a.notes = append(a.notes, fmt.Sprintf("%s.%s has the type %s, which is not available here. It is planned as text.", t.Key(), c.Name, c.Type))
			}
		}
		if err := run(schema.CreateTable(t.Table, func(c schema.Column) string {
			if to := types[c.Name]; to != "" {
				return to
			}
			return c.Type
		})); err != nil {
			return fmt.Errorf("create table %s: %w", t.Key(), err)
		}
	}
	s.applied = a
	return nil
}

func (s *Sandbox) applyTable(ctx context.Context, t Table) error {
	have := s.applied.indexes[t.Key()]
	var kept []schema.Index
	for _, i := range have {
		if find(t.Indexes, i) < 0 {
			if _, err := s.planner.Exec(ctx, schema.DropIndex(t.Table, i)); err != nil {
				return err
			}
			delete(s.applied.sizes, t.Key())
			continue
		}
		kept = append(kept, i)
	}
	emptied := false
	for _, i := range t.Indexes {
		if find(kept, i) >= 0 {
			continue
		}
		if !emptied { // building an index would read every pretend page
			if _, err := s.planner.Exec(ctx, "truncate "+t.SQLName()); err != nil {
				return err
			}
			emptied = true
		}
		if _, err := s.planner.Exec(ctx, schema.CreateIndex(t.Table, i)); err != nil {
			s.applied.notes = append(s.applied.notes, fmt.Sprintf("The index %s could not be made here: %s", i.Name, Explain(err)))
			// Remember it anyway, so that it is not tried again on every change.
		}
		kept = append(kept, i)
		delete(s.applied.sizes, t.Key())
	}
	s.applied.indexes[t.Key()] = kept

	want := hash([]any{t.Rows, t.Size, t.Spread})
	if s.applied.sizes[t.Key()] == want {
		return nil
	}
	if err := s.pretend(ctx, t); err != nil {
		return err
	}
	s.applied.sizes[t.Key()] = want
	return nil
}

func find(list []schema.Index, i schema.Index) int {
	for n, x := range list {
		if x.Name == i.Name && x.Same(i) {
			return n
		}
	}
	return -1
}

// pretend makes the planner believe that t has its size and spread. The
// planner measures the files itself, so they get the right length without
// taking space on disk.
func (s *Sandbox) pretend(ctx context.Context, t Table) error {
	grow := func(name schema.Table, pages float64) (bool, error) {
		var path *string
		if err := s.admin.QueryRow(ctx, "select pg_relation_filepath(to_regclass($1))", name.SQLName()).Scan(&path); err != nil {
			return false, err
		}
		if path == nil {
			return false, nil // an index that could not be made
		}
		return true, stretch(filepath.Join(s.data, *path), int64(pages))
	}
	const relation = `select pg_restore_relation_stats('schemaname', $1::text, 'relname', $2::text, 'relpages', $3::int, 'reltuples', $4::real, 'relallvisible', $5::int, 'relallfrozen', 0)`
	batch := &pgx.Batch{}
	namespace := t.Schema
	if namespace == "" {
		namespace = "public"
	}
	pages := math.Min(t.Size.Pages, storage.MaxPages)
	if _, err := grow(t.Table, pages); err != nil {
		return err
	}
	batch.Queue(relation, namespace, t.Name, asInt(pages), float32(t.Rows), asInt(pages*t.Size.VisibleShare))
	for n, i := range t.Indexes {
		p := math.Max(2, math.Min(math.Ceil(t.Size.Indexes[n]/storage.Page), storage.MaxPages))
		ok, err := grow(schema.Table{Schema: t.Schema, Name: i.Name}, p)
		if err != nil {
			return err
		}
		if ok {
			rows := t.Rows
			if i.Partial {
				rows *= 0.1
			}
			batch.Queue(relation, namespace, i.Name, asInt(p), float32(rows), 0)
		}
	}
	for _, c := range t.Columns {
		sql, args := columnStats(namespace, t, c)
		batch.Queue(sql, args...)
	}
	return s.admin.SendBatch(ctx, batch).Close()
}

// asInt wraps page numbers above 2 billion the way Postgres stores them.
func asInt(pages float64) int32 { return int32(uint32(pages)) }

func columnStats(namespace string, t Table, c schema.Column) (string, []any) {
	g := t.Spread[c.Name]
	distinct := g.Distinct
	if distinct >= t.Rows*0.999 {
		distinct = -1
	} else if distinct > t.Rows*0.1 { // the same way Postgres stores a large share
		distinct = -distinct / t.Rows
	}
	sql := `select pg_restore_attribute_stats('schemaname', $1::text, 'relname', $2::text, 'attname', $3::text, 'inherited', false,
		'null_frac', $4::real, 'avg_width', $5::int, 'n_distinct', $6::real, 'correlation', $7::real`
	args := []any{namespace, t.Name, c.Name, float32(g.NullShare), int32(math.Max(1, math.Round(g.Width))), float32(distinct), float32(g.Correlation)}
	if bounds := histogram(c, g); bounds != "" {
		sql += ", 'histogram_bounds', (" + bounds + ")"
	}
	return sql + ")", args
}

// histogram writes a query for 101 evenly spread values of a column.
func histogram(c schema.Column, g spread.Column) string {
	if g.Range.Max <= 0 || strings.HasSuffix(c.Type, "[]") {
		return ""
	}
	value := ""
	switch g.Range.Kind {
	case spread.Numbers:
		if g.Range.Max < 100 {
			return ""
		}
		limit := math.MaxInt64 / 2.0
		if strings.HasPrefix(c.Type, "integer") {
			limit = math.MaxInt32
		} else if strings.HasPrefix(c.Type, "smallint") {
			limit = math.MaxInt16
		}
		value = fmt.Sprintf("greatest(1, (%f::numeric * g / 100))::bigint", math.Min(limit, g.Range.Max))
	case spread.Amounts:
		value = fmt.Sprintf("(%f::numeric * g / 100)::%s", g.Range.Max, c.Type)
	case spread.Times:
		value = fmt.Sprintf("(now() - make_interval(secs => %f * (100 - g) / 100))::%s", g.Range.Max*86400, c.Type)
	default:
		return ""
	}
	return "select array_agg(" + value + " order by g)::text from generate_series(0, 100) g"
}

const segment = 131072 // pages in one of Postgres's 1 GB files

// stretch gives a table's files the length of this many pages. The files are
// sparse, so they take almost no space.
func stretch(path string, pages int64) error {
	n := 0
	for ; pages > 0 || n == 0; n++ {
		name := path
		if n > 0 {
			name = fmt.Sprintf("%s.%d", path, n)
		}
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		err = f.Truncate(min(pages, segment) * storage.Page)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return fmt.Errorf("make a pretend table: %w", err)
		}
		pages -= segment
	}
	for ; ; n++ { // the table was bigger before
		if err := os.Remove(fmt.Sprintf("%s.%d", path, n)); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
	}
}
