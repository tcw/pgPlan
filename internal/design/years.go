package design

import (
	"context"
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/tcw/pgPlan/internal/planner"
	"github.com/tcw/pgPlan/internal/vacuum"
)

const (
	horizon = 5    // years ahead
	slowMS  = 1000 // the time that makes a query count as slow
)

// YearsView shows the design today and in each of the coming years.
type YearsView struct {
	Head     string      `json:"head"`
	Years    []string    `json:"years"`
	Tables   []YearTable `json:"tables"`
	Total    []YearCell  `json:"total"`
	Queries  []YearRow   `json:"queries"`
	Events   []YearEvent `json:"events"`
	Markdown string      `json:"markdown"`
}

type YearTable struct {
	Key    string     `json:"key"`
	Growth string     `json:"growth"` // rows gained a year
	Yearly float64    `json:"yearly"` // the same as a number, before scaling
	Cells  []YearCell `json:"cells"`
}

type YearRow struct {
	Name  string     `json:"name"`
	Cells []YearCell `json:"cells"`
}

type YearCell struct {
	Text string `json:"text"`
	Hot  bool   `json:"hot,omitempty"`
}

// YearEvent is something that goes wrong or changes in a year.
type YearEvent struct {
	Year   string `json:"year"`
	What   string `json:"what"`
	Detail string `json:"detail"`
	Hot    bool   `json:"hot,omitempty"`
}

// yearly is how many rows a table gains a year. Unless it was set, the table
// is taken to have grown evenly over the history it holds.
func yearly(t Table, days float64) float64 {
	if t.Yearly != nil {
		return math.Max(0, *t.Yearly)
	}
	return math.Round(t.Rows / math.Max(1, days/365))
}

// after moves settings some years ahead.
func after(set Settings, years int) Settings {
	out := set
	out.Tables = maps.Clone(set.Tables)
	for key, t := range out.Tables {
		t.Rows += yearly(t, set.Days) * float64(years)
		out.Tables[key] = t
	}
	out.Days += 365 * float64(years)
	return out
}

func yearName(n int) string {
	if n == 0 {
		return "Today"
	}
	return fmt.Sprintf("Year %d", n)
}

// Years plans every query again at the size of each coming year.
func (s *Service) Years(ctx context.Context, d Design) (YearsView, error) {
	d = repair(d)
	var worlds []world
	var answers [][]planner.Answer
	for y := 0; y <= horizon; y++ {
		w := build(d.Schema, after(d.Now, y))
		r, err := s.planner.Plan(ctx, w.model, asQueries(d.Now.Queries), -1)
		if err != nil {
			return YearsView{}, err
		}
		worlds, answers = append(worlds, w), append(answers, r.Answers)
	}

	v := YearsView{}
	memory := d.Now.Server.MemoryGB * 1e9
	for y, w := range worlds {
		v.Years = append(v.Years, yearName(y))
		v.Total = append(v.Total, YearCell{Text: sayBytes(w.total)})
	}
	for n, t := range worlds[0].tables {
		gain := yearly(t.Set, d.Now.Days)
		row := YearTable{Key: t.Key(), Yearly: gain, Growth: sayRows(gain * d.Now.Scale)}
		for _, w := range worlds {
			row.Cells = append(row.Cells, YearCell{Text: sayBytes(w.tables[n].Size.Total()), Hot: planner.TooBig(w.tables[n].Table)})
		}
		v.Tables = append(v.Tables, row)
	}
	for n, q := range d.Now.Queries {
		row := YearRow{Name: q.Name}
		for y := range worlds {
			a := answers[y][n]
			c := YearCell{Text: "can’t be planned"}
			if a.Problem == "" {
				c = YearCell{Text: sayMS(a.Used.MS), Hot: a.Used.MS >= slowMS}
			}
			row.Cells = append(row.Cells, c)
		}
		v.Queries = append(v.Queries, row)
	}

	event := func(y int, hot bool, what, detail string) {
		v.Events = append(v.Events, YearEvent{Year: yearName(y), What: what, Detail: detail, Hot: hot})
	}
	for y, w := range worlds {
		// Say what is true today, and then only what is new in a year.
		fresh := func(is func(w world) bool) bool { return is(w) && (y == 0 || !is(worlds[y-1])) }
		if fresh(func(w world) bool { return w.total > memory }) {
			what := "The database no longer fits in memory"
			if y == 0 {
				what = "The database does not fit in memory"
			}
			event(y, false, what, sayBytes(w.total)+", and the server has "+sayMB(d.Now.Server.MemoryGB*1024))
		}
		for n, q := range d.Now.Queries {
			a := answers[y][n]
			if a.Problem != "" {
				continue
			}
			if a.Used.MS >= slowMS && (y == 0 || answers[y-1][n].Used.MS < slowMS) {
				word := " passes one second"
				if y == 0 {
					word = " takes over a second"
				}
				event(y, true, "“"+q.Name+"”"+word, sayMS(a.Used.MS))
			}
			if y > 0 && answers[y-1][n].Problem == "" {
				was, is := way(answers[y-1][n].Used), way(a.Used)
				if was != is {
					event(y, false, "Postgres changes its plan for “"+q.Name+"”", "from "+was+" to "+is)
				}
			}
		}
		for n, t := range w.tables {
			run := func(w world) vacuum.Run {
				return vacuum.Estimate(forVacuum(w.tables[n]), vacuum.Auto, vacuum.Settings{CostLimit: d.Now.Vacuum.AutoLimit, MemoryMB: d.Now.Vacuum.MemoryMB})
			}
			if fresh(func(w world) bool { return behind(w.tables[n], run(w)) }) {
				event(y, true, "Autovacuum can’t keep up with "+t.Key(), saySeconds(run(w).Seconds)+" of work, due "+sayEvery(t.Every))
			}
			if fresh(func(w world) bool { return planner.TooBig(w.tables[n].Table) }) {
				event(y, true, t.Key()+" reaches the limit for one table", "Postgres allows 32 TB, so it has to be split into partitions")
			}
		}
	}
	v.Head = yearsHead(v.Events)
	v.Markdown = v.markdown()
	return v, nil
}

func way(w planner.Way) string {
	title, detail := describe(w)
	if detail != "" {
		title += " (" + detail + ")"
	}
	return title
}

func yearsHead(events []YearEvent) string {
	today := 0
	for _, e := range events {
		if e.Hot && e.Year != "Today" {
			if today > 0 {
				return "Trouble today, and more in " + strings.ToLower(e.Year)
			}
			return "It holds until " + strings.ToLower(e.Year)
		}
		if e.Hot {
			today++
		}
	}
	if today > 0 {
		return "Trouble today, and nothing new in five years"
	}
	return "It holds for five years"
}

func (v YearsView) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n## The next five years\n\n**%s.** Times are estimates.\n\n", v.Head)
	for _, e := range v.Events {
		fmt.Fprintf(&b, "- **%s:** %s (%s)\n", e.Year, e.What, e.Detail)
	}
	row := func(name string, cells []YearCell) {
		b.WriteString("| " + strings.ReplaceAll(name, "|", `\|`) + " |")
		for _, c := range cells {
			b.WriteString(" " + c.Text + " |")
		}
		b.WriteString("\n")
	}
	head := func(first string) {
		b.WriteString("\n| " + first + " | " + strings.Join(v.Years, " | ") + " |\n| --- |" + strings.Repeat(" ---: |", len(v.Years)) + "\n")
	}
	head("Query time")
	for _, q := range v.Queries {
		row(q.Name, q.Cells)
	}
	head("Size")
	for _, t := range v.Tables {
		row(t.Key, t.Cells)
	}
	row("In all", v.Total)
	b.WriteString("\nGrowth a year: ")
	for i, t := range v.Tables {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(t.Key + " " + t.Growth)
	}
	b.WriteString(".\n")
	return b.String()
}
