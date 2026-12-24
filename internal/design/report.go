package design

import (
	"fmt"
	"math"
	"strings"

	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/vacuum"
)

// ReportView is the report, as text.
type ReportView struct {
	Head     string      `json:"head"`
	Sub      string      `json:"sub"`
	Changes  []Line      `json:"changes"`
	Queries  []QueryLine `json:"queries"`
	Vacuum   []Line      `json:"vacuum"`
	SQL      string      `json:"sql"`
	Markdown string      `json:"markdown"`
}

type Line struct {
	What   string `json:"what"`
	Detail string `json:"detail"`
	Hot    bool   `json:"hot,omitempty"`
}

type QueryLine struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
	Trend  string `json:"trend"`
	How    string `json:"how"`
}

func (c comparison) report() ReportView {
	var v ReportView
	v.Changes, v.SQL = c.changes()
	faster, slower := 0, 0
	for n, q := range c.d.Now.Queries {
		l := QueryLine{Name: q.Name, Before: "could not run", After: "can’t be planned", Trend: c.trend(n)}
		if b, ok := c.was(n); ok {
			l.Before = sayMS(b)
		}
		if o, _ := original(c.d, n); o.SQL != q.SQL {
			l.Name += ", rewritten"
		}
		if c.after[n].Problem == "" {
			title, detail := describe(c.after[n].Used)
			l.After, l.How = sayMS(c.after[n].Used.MS), title
			if detail != "" {
				l.How += ", " + detail
			}
		}
		switch l.Trend {
		case "faster":
			faster++
		case "slower":
			slower++
		}
		v.Queries = append(v.Queries, l)
	}
	v.Head = headline(len(v.Changes), faster, slower)
	v.Sub = "The database takes " + sayBytes(c.now.total)
	if was := sayBytes(c.start.total); was == sayBytes(c.now.total) {
		v.Sub += ", the same as at the start."
	} else {
		v.Sub += ". It took " + was + " at the start."
	}
	v.Sub += " Plans come from Postgres 18, and times are estimates."
	for _, t := range c.now.tables {
		run := vacuum.Estimate(forVacuum(t), vacuum.Auto, vacuum.Settings{CostLimit: c.d.Now.Vacuum.AutoLimit, MemoryMB: c.d.Now.Vacuum.MemoryMB})
		l := Line{What: t.Key(), Detail: "Runs " + sayEvery(t.Every) + " for " + saySeconds(run.Seconds) + ", at " + sayRate(run.DiskMBps)}
		if t.Changes == 0 {
			l.Detail = "Nothing to clean"
		} else if behind(t, run) {
			l.Detail, l.Hot = "Can’t keep up: "+saySeconds(run.Seconds)+" of work, due "+sayEvery(t.Every), true
		}
		v.Vacuum = append(v.Vacuum, l)
	}
	v.Markdown = c.markdown(v)
	return v
}

func headline(changes, faster, slower int) string {
	count := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	switch {
	case changes == 0:
		return "You have not changed anything yet"
	case faster > 0 && slower > 0:
		return count(faster, "query is faster", "queries are faster") + ", " + count(slower, "is slower", "are slower")
	case faster > 0:
		return count(faster, "query is faster", "queries are faster")
	case slower > 0:
		return count(slower, "query is slower", "queries are slower")
	}
	return "No query changed much"
}

// changes lists what differs from the starting point, and the SQL to get there.
func (c comparison) changes() (lines []Line, sql string) {
	var ddl, system []string
	say := func(what, detail string) { lines = append(lines, Line{What: what, Detail: detail}) }
	was, now := c.d.Start, c.d.Now
	if math.Abs(now.Scale/was.Scale-1) > 0.01 {
		say("Everything is "+sayTimes(now.Scale/was.Scale), sayBytes(c.now.total)+" in all")
	}
	for n, t := range c.now.tables {
		before := c.start.tables[n]
		a, b, key, name := before.Set, t.Set, t.Key(), t.SQLName()
		if math.Abs(b.Rows/math.Max(1, a.Rows)-1) > 0.01 {
			say(key+" has "+sayRows(t.Rows), "was "+sayRows(before.Rows))
		}
		for i, x := range t.Indexes {
			if holds(before.Indexes, x) {
				continue
			}
			used := "not used by any query"
			if q := c.serves(x.Name); len(q) > 0 {
				used = "used by " + list(q)
			}
			say("Added an index on "+key+" ("+label(x)+")", sayBytes(t.Size.Indexes[i])+", "+used)
			ddl = append(ddl, strings.Replace(schema.CreateIndex(t.Table.Table, x), "index ", "index concurrently ", 1)+";")
		}
		for i, x := range before.Indexes {
			if holds(t.Indexes, x) {
				continue
			}
			detail := "frees " + sayBytes(before.Size.Indexes[i])
			if x.Primary {
				detail = "this was the primary key"
			} else if x.Unique {
				detail += ", but values may repeat now"
			}
			say("Removed the index on "+key+" ("+label(x)+")", detail)
			ddl = append(ddl, strings.Replace(schema.DropIndex(t.Table.Table, x), "drop index ", "drop index concurrently ", 1)+";")
		}
		for _, col := range t.Columns {
			if d, old := b.Distinct[col.Name], a.Distinct[col.Name]; d != old {
				say(key+"."+col.Name+" has "+sayCount(t.Spread[col.Name].Distinct)+" different values", "was "+sayCount(before.Spread[col.Name].Distinct))
			}
		}
		if math.Abs(b.Changes-a.Changes) > 0.5 {
			say(key+" changes "+sayRows(t.Changes)+" a day", "was "+sayRows(before.Changes))
		}
		if b.DeadPart != a.DeadPart {
			say("Vacuum "+key+" at "+sayShare(b.DeadPart)+" dead rows", "was "+sayShare(a.DeadPart)+", dead rows now take up to "+sayBytes(t.Size.Dead))
			ddl = append(ddl, fmt.Sprintf("alter table %s set (autovacuum_vacuum_scale_factor = %g);", name, b.DeadPart))
		}
		if b.KeepSize != a.KeepSize {
			if b.KeepSize {
				say("Vacuum keeps the file size of "+key, "so it never locks the whole table")
			} else {
				say("Vacuum gives back empty space in "+key, "this may lock the table for a moment")
			}
			ddl = append(ddl, fmt.Sprintf("alter table %s set (vacuum_truncate = %v);", name, !b.KeepSize))
		}
	}
	if now.Days != was.Days {
		say("The data goes back "+sayDays(now.Days), "was "+sayDays(was.Days))
	}
	if now.Server.MemoryGB != was.Server.MemoryGB {
		say("The server has "+sayMB(now.Server.MemoryGB*1024)+" of memory", "was "+sayMB(was.Server.MemoryGB*1024))
	}
	if now.Server.SortMB != was.Server.SortMB {
		say("Each sort may use "+sayMB(now.Server.SortMB), "was "+sayMB(was.Server.SortMB))
		system = append(system, fmt.Sprintf("alter system set work_mem = '%.0fMB';", now.Server.SortMB))
	}
	if now.Server.RandomCost != was.Server.RandomCost {
		say("A random read costs "+trim(now.Server.RandomCost, 1), "was "+trim(was.Server.RandomCost, 1))
		system = append(system, fmt.Sprintf("alter system set random_page_cost = %g;", now.Server.RandomCost))
	}
	limit := func(x float64) string {
		if x == 0 {
			return "off"
		}
		return thousands(x)
	}
	if now.Vacuum.AutoLimit != was.Vacuum.AutoLimit {
		say("The autovacuum speed limit is "+limit(now.Vacuum.AutoLimit), "was "+limit(was.Vacuum.AutoLimit))
		if now.Vacuum.AutoLimit == 0 {
			system = append(system, "alter system set autovacuum_vacuum_cost_delay = 0;")
		} else {
			system = append(system, fmt.Sprintf("alter system set autovacuum_vacuum_cost_limit = %.0f;", now.Vacuum.AutoLimit))
		}
	}
	if now.Vacuum.MemoryMB != was.Vacuum.MemoryMB {
		say("Vacuum may use "+sayMB(now.Vacuum.MemoryMB)+" of memory", "was "+sayMB(was.Vacuum.MemoryMB))
		system = append(system, fmt.Sprintf("alter system set autovacuum_work_mem = '%.0fMB';", now.Vacuum.MemoryMB))
	}
	if now.Vacuum.OpenHours != was.Vacuum.OpenHours {
		say("Longest open transaction: "+sayHours(now.Vacuum.OpenHours), "was "+sayHours(was.Vacuum.OpenHours))
	}
	for n, q := range now.Queries {
		switch o, added := original(c.d, n); {
		case added:
			say("Added the query “"+q.Name+"”", "")
		case o.SQL != q.SQL:
			say("Rewrote “"+q.Name+"”", "")
		}
		if q.Way != "" && c.after[n].Problem == "" {
			title, _ := describe(c.after[n].Used)
			say("Chose the plan for “"+q.Name+"” by hand", title)
		}
	}
	for _, q := range was.Queries {
		if !hasQuery(now.Queries, q.Name) {
			say("Removed the query “"+q.Name+"”", "")
		}
	}
	if len(system) > 0 {
		system = append(system, "select pg_reload_conf();")
	}
	return lines, strings.Join(append(ddl, system...), "\n")
}

func hasQuery(list []Query, name string) bool {
	for _, q := range list {
		if q.Name == name {
			return true
		}
	}
	return false
}

func (c comparison) markdown(v ReportView) string {
	var b strings.Builder
	cell := func(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
	fmt.Fprintf(&b, "# %s\n\n**%s.** %s\n\n## What changed\n\n", c.d.Name, v.Head, v.Sub)
	if len(v.Changes) == 0 {
		b.WriteString("Nothing yet.\n")
	}
	for _, l := range v.Changes {
		b.WriteString("- " + l.What)
		if l.Detail != "" {
			b.WriteString(" (" + l.Detail + ")")
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## What it did\n\n| Query | At the start | Now | How it runs now |\n| --- | ---: | ---: | --- |\n")
	for _, q := range v.Queries {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", cell(q.Name), q.Before, q.After, cell(q.How))
	}
	b.WriteString("\n## How vacuuming behaves\n\n")
	for _, l := range v.Vacuum {
		fmt.Fprintf(&b, "- %s: %s\n", l.What, l.Detail)
	}
	if v.SQL != "" {
		fmt.Fprintf(&b, "\n## SQL to get there\n\n```sql\n%s\n```\n", v.SQL)
	}
	b.WriteString("\n## The queries\n")
	for _, q := range c.d.Now.Queries {
		fmt.Fprintf(&b, "\n### %s\n\n```sql\n%s\n```\n", q.Name, strings.TrimSpace(q.SQL))
	}
	return b.String()
}
