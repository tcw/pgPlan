package schema

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Read reads the schema of a live database from its catalogs. It reads row
// counts and summary numbers, but never rows or example values.
func Read(ctx context.Context, conn *pgx.Conn) (Schema, error) {
	var s Schema
	err := each(ctx, conn, `select extname from pg_catalog.pg_extension where extname <> 'plpgsql' order by oid`, func(r pgx.Rows) error {
		var name string
		s.Extensions = append(s.Extensions, "")
		err := r.Scan(&name)
		s.Extensions[len(s.Extensions)-1] = name
		return err
	})
	if err != nil {
		return Schema{}, fmt.Errorf("read extensions: %w", err)
	}
	err = each(ctx, conn, `
		select n.nspname, t.typname, array(select enumlabel::text from pg_catalog.pg_enum where enumtypid = t.oid order by enumsortorder)
		from pg_catalog.pg_type t join pg_catalog.pg_namespace n on n.oid = t.typnamespace
		where t.typtype = 'e' and `+ours("t.oid", "pg_type")+` order by 1, 2`, func(r pgx.Rows) error {
		var e Enum
		err := r.Scan(&e.Schema, &e.Name, &e.Labels)
		s.Enums = append(s.Enums, e)
		return err
	})
	if err != nil {
		return Schema{}, fmt.Errorf("read enums: %w", err)
	}

	at := map[uint32]int{}
	err = each(ctx, conn, `
		select c.oid, n.nspname, c.relname,
		  greatest(coalesce((select sum(greatest(l.reltuples, 0)) from pg_catalog.pg_partition_tree(c.oid) p join pg_catalog.pg_class l on l.oid = p.relid where p.isleaf), c.reltuples), 0)::float8,
		  coalesce((select (sum(st.n_tup_upd + st.n_tup_del) / greatest(1, extract(epoch from now() - (select coalesce(stats_reset, pg_postmaster_start_time()) from pg_catalog.pg_stat_database where datname = current_database())) / 86400))::float8
		    from pg_catalog.pg_stat_all_tables st where st.relid = c.oid or st.relid in (select relid from pg_catalog.pg_partition_tree(c.oid))), 0)
		from pg_catalog.pg_class c join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		where c.relkind in ('r', 'p') and not c.relispartition and c.relpersistence <> 't' and `+ours("c.oid", "pg_class")+`
		order by c.oid`, func(r pgx.Rows) error {
		var oid uint32
		var t Table
		err := r.Scan(&oid, &t.Schema, &t.Name, &t.Rows, &t.ChangesPerDay)
		at[oid] = len(s.Tables)
		s.Tables = append(s.Tables, t)
		return err
	})
	if err != nil {
		return Schema{}, fmt.Errorf("read tables: %w", err)
	}
	oids := make([]uint32, 0, len(at))
	for oid := range at {
		oids = append(oids, oid)
	}

	err = each(ctx, conn, `
		select a.attrelid, a.attname,
		  case when t.typtype = 'd' then pg_catalog.format_type(t.typbasetype, t.typtypmod) else pg_catalog.format_type(a.atttypid, a.atttypmod) end,
		  a.attlen, case a.attalign when 'c' then 1 when 's' then 2 when 'i' then 4 else 8 end, a.attnotnull,
		  st.attname is not null, coalesce(st.n_distinct, 0)::float8, coalesce(st.null_frac, 0)::float8, coalesce(st.avg_width, 0)::float8, coalesce(st.correlation, 0)::float8
		from pg_catalog.pg_attribute a
		join pg_catalog.pg_type t on t.oid = a.atttypid
		join pg_catalog.pg_class c on c.oid = a.attrelid
		join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		left join pg_catalog.pg_stats st on st.schemaname = n.nspname and st.tablename = c.relname and st.attname = a.attname and st.inherited = (c.relkind = 'p')
		where a.attrelid = any($1) and a.attnum > 0 and not a.attisdropped
		order by a.attrelid, a.attnum`, func(r pgx.Rows) error {
		var oid uint32
		var c Column
		err := r.Scan(&oid, &c.Name, &c.Type, &c.Length, &c.Align, &c.NotNull, &c.Measured, &c.Distinct, &c.NullShare, &c.Width, &c.Correlation)
		t := &s.Tables[at[oid]]
		t.Columns = append(t.Columns, c)
		return err
	}, oids)
	if err != nil {
		return Schema{}, fmt.Errorf("read columns: %w", err)
	}

	err = each(ctx, conn, `
		select i.indrelid, x.relname,
		  array(select coalesce(a.attname::text, pg_catalog.pg_get_indexdef(i.indexrelid, k, true)) from generate_series(1, i.indnkeyatts) k
		    left join pg_catalog.pg_attribute a on a.attrelid = i.indrelid and a.attnum = i.indkey[k - 1] and a.attnum > 0 order by k),
		  i.indisunique, i.indisprimary, exists (select from pg_catalog.pg_constraint where conindid = i.indexrelid and contype in ('p', 'u')),
		  am.amname = 'btree' and i.indexprs is null and i.indpred is null and i.indnatts = i.indnkeyatts and not (0 <> any (i.indoption::int2[]))
		    and not exists (select from unnest(i.indclass::oid[]) k join pg_catalog.pg_opclass o on o.oid = k where not o.opcdefault),
		  i.indpred is not null, am.amname, pg_catalog.pg_get_indexdef(i.indexrelid)
		from pg_catalog.pg_index i join pg_catalog.pg_class x on x.oid = i.indexrelid join pg_catalog.pg_am am on am.oid = x.relam
		where i.indrelid = any($1) and i.indisvalid
		order by i.indrelid, i.indisprimary desc, x.oid`, func(r pgx.Rows) error {
		var oid uint32
		var i Index
		err := r.Scan(&oid, &i.Name, &i.Columns, &i.Unique, &i.Primary, &i.Constraint, &i.Simple, &i.Partial, &i.Method, &i.Definition)
		if i.Simple {
			i.Definition = ""
		}
		t := &s.Tables[at[oid]]
		t.Indexes = append(t.Indexes, i)
		return err
	}, oids)
	if err != nil {
		return Schema{}, fmt.Errorf("read indexes: %w", err)
	}

	err = each(ctx, conn, `
		select k.conrelid, k.confrelid, k.conname,
		  array(select a.attname::text from unnest(k.conkey) with ordinality u(num, pos) join pg_catalog.pg_attribute a on a.attrelid = k.conrelid and a.attnum = u.num order by u.pos),
		  array(select a.attname::text from unnest(k.confkey) with ordinality u(num, pos) join pg_catalog.pg_attribute a on a.attrelid = k.confrelid and a.attnum = u.num order by u.pos)
		from pg_catalog.pg_constraint k
		where k.contype = 'f' and k.conrelid = any($1) and k.confrelid = any($1)
		order by k.conrelid, k.oid`, func(r pgx.Rows) error {
		var from, to uint32
		var k ForeignKey
		err := r.Scan(&from, &to, &k.Name, &k.Columns, &k.RefColumns)
		k.References = s.Tables[at[to]].Key()
		t := &s.Tables[at[from]]
		t.ForeignKeys = append(t.ForeignKeys, k)
		return err
	}, oids)
	if err != nil {
		return Schema{}, fmt.Errorf("read links: %w", err)
	}
	return s, nil
}

// ours is a condition that leaves out system objects and what extensions own.
func ours(oid, class string) string {
	return fmt.Sprintf(`n.nspname not like 'pg\_%%' and n.nspname <> 'information_schema'
		and not exists (select from pg_catalog.pg_depend d where d.classid = 'pg_catalog.%s'::regclass and d.objid = %s and d.deptype = 'e')`, class, oid)
}

func each(ctx context.Context, conn *pgx.Conn, sql string, scan func(pgx.Rows) error, args ...any) error {
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
