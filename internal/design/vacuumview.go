package design

import (
	"fmt"
	"math"
	"strings"

	"github.com/tcw/pgPlan/internal/vacuum"
)

// VacuumView is the vacuum screen for one table.
type VacuumView struct {
	Table    string      `json:"table"`
	Head     string      `json:"head"`
	Trouble  bool        `json:"trouble"`
	Sub      string      `json:"sub"`
	Lanes    []Lane      `json:"lanes"`
	Why      string      `json:"why"`
	Truncate string      `json:"truncate"`
	Meters   []Meter     `json:"meters"`
	Phases   []PhaseView `json:"phases"`
	Effect   string      `json:"effect"`
	Changes  string      `json:"changes"`
	DeadPart string      `json:"deadShare"`
	Limit    string      `json:"limit"`
	Memory   string      `json:"memory"`
	Open     string      `json:"open"`
}

// Lane is one line of the locking picture. Bars are in percent of its width.
type Lane struct {
	Name string `json:"name"`
	SQL  string `json:"sql"`
	App  bool   `json:"app"` // runs all the time, except where it waits
	Bars []Bar  `json:"bars"`
	Say  string `json:"say"`
	Hot  bool   `json:"hot"`
}

type Bar struct {
	Left  float64 `json:"left"`
	Width float64 `json:"width"`
	Waits bool    `json:"waits"`
}

type Meter struct {
	Name  string  `json:"name"`
	Value string  `json:"value"`
	Width float64 `json:"width"`
	Of    string  `json:"of"`
	Hot   bool    `json:"hot"`
}

type PhaseView struct {
	Name  string  `json:"name"`
	Time  string  `json:"time"`
	Width float64 `json:"width"`
}

var commandNames = map[vacuum.Command][2]string{
	vacuum.AddColumn:         {"Add a column", "alter table"},
	vacuum.CreateIndex:       {"Create an index", "create index"},
	vacuum.CreateIndexOnline: {"Create an index concurrently", "create index concurrently"},
}

func forVacuum(t table) vacuum.Table {
	v := vacuum.Table{
		Rows: t.Rows, Dead: t.Dead, Pages: t.Size.Pages, VisibleShare: t.Size.VisibleShare, HeapMB: t.Size.Rows / 1e6,
	}
	for _, b := range t.Size.Indexes {
		v.Indexes = append(v.Indexes, vacuum.Index{MB: b / 1e6, EntryBytes: b / math.Max(1, t.Rows+t.Dead)})
	}
	return v
}

func (c comparison) vacuum(at Looking) *VacuumView {
	t, ok := c.now.table(at.Table)
	if !ok {
		if len(c.now.tables) == 0 {
			return nil
		}
		t = c.now.tables[0]
	}
	set := c.d.Now.Vacuum
	limit := set.AutoLimit
	if at.Kind == vacuum.Manual {
		limit = set.ManualLimit
	}
	full := at.Kind == vacuum.Full
	run := vacuum.Estimate(forVacuum(t), at.Kind, vacuum.Settings{CostLimit: limit, MemoryMB: set.MemoryMB})
	locks := vacuum.Locks(at.Kind, at.Command)
	late := at.Kind == vacuum.Auto && behind(t, run)
	rest := saySeconds(run.Seconds * (1 - vacuum.Starts))
	name := t.Key()

	v := &VacuumView{
		Table: name, Changes: "No rows", DeadPart: sayShare(t.Set.DeadPart), Limit: "off",
		Memory: sayMB(set.MemoryMB), Open: sayHours(set.OpenHours),
		Trouble: full || locks.CommandWaits || locks.Cancelled || late,
	}
	if t.Changes > 0 {
		v.Changes = sayRows(t.Changes)
	}
	if limit == 200 {
		v.Limit = "200, the default"
	} else if limit > 0 {
		v.Limit = thousands(limit)
	}

	switch {
	case full:
		v.Head = "Nobody can use " + name + " for " + saySeconds(run.Seconds)
		v.Sub = "It makes the table as small as it can be, but locks it from start to end."
	case locks.Queue():
		who := "every write"
		if len(locks.ReadsWait) > 0 {
			who = "the whole app"
		}
		v.Head = "One command makes " + who + " wait " + rest
		v.Sub = "It has to wait for the vacuum, and everything that arrives later has to wait behind it."
	case locks.CommandWaits:
		v.Head, v.Sub = "Your command waits "+rest, "Reads and writes carry on meanwhile."
	case locks.Cancelled:
		v.Head, v.Sub = "Your command stops the vacuum", "Do this often enough and the table is never cleaned."
	case late:
		v.Head = "Vacuum can’t keep up with " + name
		v.Sub = "One run takes " + saySeconds(run.Seconds) + ", but the next is due " + sayEvery(t.Every) + ". Raise the speed limit."
	default:
		v.Head = "Your app keeps running"
		v.Sub = "Vacuuming " + name + " takes " + saySeconds(run.Seconds)
		if t.Dead == 0 {
			v.Sub = "Nothing has changed in " + name + ", so there is nothing to clean"
		} else if at.Kind == vacuum.Auto {
			v.Sub += ", " + sayEvery(t.Every)
		}
		v.Sub += "."
	}
	v.Why = explainLocks(at, locks, full)
	v.Lanes = lanes(at, t, run, locks, full, rest)
	if !full {
		v.Truncate = "This may lock the whole table for a moment. It gives up if others are waiting."
		if t.Set.KeepSize {
			v.Truncate = "Off. The table is never locked, and the file keeps its size."
		}
	}
	c.resources(v, t, run, full, limit)
	return v
}

func explainLocks(at Looking, o vacuum.Outcome, full bool) string {
	switch {
	case full:
		return "VACUUM FULL takes the strongest lock there is (ACCESS EXCLUSIVE). Even a simple read has to wait."
	case at.Command == vacuum.Nothing || at.Command == "":
		return "A normal vacuum only stops other maintenance on the table, such as adding a column, creating an index or a second vacuum (SHARE UPDATE EXCLUSIVE). Pick a command above to see what happens."
	case o.Cancelled:
		s := "Autovacuum steps aside when another command needs the table. It has to finish cleaning the next time it runs."
		if at.Command == vacuum.CreateIndex {
			s += " The index build itself still stops writes. Creating it concurrently avoids that."
		}
		return s
	}
	s := "A vacuum started by hand does not step aside. "
	if at.Kind == vacuum.Forced {
		s = "A forced autovacuum protects against running out of transaction ids, so it does not step aside. "
	}
	if o.Queue() {
		return s + "Set a short lock_timeout before the command, so it gives up instead of holding everyone else back."
	}
	return s + "This command’s lock lets reads and writes pass while it waits."
}

func lanes(at Looking, t table, run vacuum.Run, o vacuum.Outcome, full bool, rest string) []Lane {
	names, hasCommand := commandNames[at.Command]
	wide := 1.0
	if hasCommand {
		wide = 1.26
	}
	bar := func(s vacuum.Span, waits bool) Bar {
		return Bar{Left: s.From / wide * 100, Width: (math.Min(wide, s.To) - s.From) / wide * 100, Waits: waits}
	}
	first := Lane{Name: "The vacuum", SQL: "vacuum " + t.Key(), Bars: []Bar{bar(vacuum.Span{To: o.VacuumEnds}, false)}, Say: "Takes " + saySeconds(run.Seconds)}
	switch at.Kind {
	case vacuum.Auto, vacuum.Forced:
		first.Name, first.SQL = "Autovacuum", t.Key()
	case vacuum.Full:
		first.SQL = "vacuum full " + t.Key()
	}
	if o.Cancelled {
		first.Say, first.Hot = "Stops, starts over later", true
	}
	out := []Lane{first}
	if hasCommand {
		l := Lane{Name: names[0], SQL: names[1], Say: "Runs at once"}
		if o.WaitFor.To > o.WaitFor.From {
			l.Bars = append(l.Bars, bar(o.WaitFor, true))
		}
		l.Bars = append(l.Bars, bar(o.Runs, false))
		if o.CommandWaits {
			l.Say, l.Hot = "Waits "+rest, true
		} else if o.Cancelled {
			l.Say = "Starts after about a second"
		}
		out = append(out, l)
	}
	app := func(name, sql string, waits []vacuum.Span) Lane {
		l := Lane{Name: name, SQL: sql, App: true, Say: "Keep running", Hot: len(waits) > 0}
		for _, w := range waits {
			l.Bars = append(l.Bars, bar(w, true))
		}
		switch {
		case len(waits) == 0:
			if !full && !t.Set.KeepSize && !o.Cancelled { // giving space back at the end
				l.Bars = append(l.Bars, bar(vacuum.Span{From: 0.994, To: 1}, true))
			}
		case full:
			l.Say = "Wait " + saySeconds(run.Seconds)
		case o.CommandWaits:
			l.Say = "Wait " + rest
			if at.Command == vacuum.CreateIndex {
				l.Say += " or more"
			}
		case at.Command == vacuum.AddColumn:
			l.Say = "Pause for about a second"
		default:
			l.Say = "Wait while the index is built"
		}
		return l
	}
	return append(out, app("Reads", "select", o.ReadsWait), app("Writes", "insert, update, delete", o.WritesWait))
}

func (c comparison) resources(v *VacuumView, t table, run vacuum.Run, full bool, limit float64) {
	share := math.Min(0.95, run.DiskMBps/vacuum.DiskMB)
	disk := "of 2 GB a second"
	if !full && limit > 0 {
		disk += ", held back by the speed limit"
	} else if !full {
		disk += ", at full speed"
	}
	memory := c.d.Now.Vacuum.MemoryMB
	m := Meter{Name: "Memory", Value: sayMB(math.Round(run.MemoryMB)), Width: run.MemoryMB / memory * 100, Of: "of " + sayMB(memory) + " allowed"}
	if run.Passes > 1 {
		m.Of, m.Hot = fmt.Sprintf("full, so it reads every index %d times", run.Passes), true
	}
	v.Meters = []Meter{
		{Name: "Disk traffic", Value: sayRate(run.DiskMBps), Width: share * 100, Of: disk, Hot: share > 0.3},
		{Name: "Processor", Value: sayShare(run.CPU), Width: run.CPU * 100, Of: "of one core"},
		m,
	}
	if full {
		v.Meters = append(v.Meters, Meter{Name: "Extra disk space", Value: sayBytes(run.ExtraMB * 1e6), Width: math.Min(100, run.ExtraMB*1e6/t.Size.Total()*100), Of: "until the old copy is removed", Hot: true})
	} else {
		v.Meters = append(v.Meters, Meter{Name: "Change log", Value: sayBytes(run.LogMB * 1e6), Width: math.Min(100, run.LogMB*1e6/t.Size.Total()*100), Of: "written at most, also sent to replicas"})
	}
	for _, p := range run.Phases {
		name := p.Name
		if run.Passes > 1 && strings.HasPrefix(name, "Clean the indexes") {
			name += fmt.Sprintf(" %d times", run.Passes)
		}
		v.Phases = append(v.Phases, PhaseView{Name: name, Time: saySeconds(p.Seconds), Width: p.Seconds / math.Max(0.001, run.Seconds) * 100})
	}
	who := "Queries that read from disk"
	if full {
		who = "Queries on the other tables"
	}
	if slow := math.Round((1/(1-share) - 1) * 100); slow >= 1 {
		v.Effect = fmt.Sprintf("%s get about %.0f%% slower while it runs.", who, slow)
	} else {
		v.Effect = who + " hardly notice it."
	}
	if t.Kept > 0 && !full {
		v.Effect += " The open transaction keeps " + sayCount(t.Kept) + " dead rows out of reach."
	}
	v.Effect += " Dead rows take up to " + sayBytes(t.Size.Dead) + "."
}

func behind(t table, run vacuum.Run) bool {
	return t.Changes > 0 && run.Seconds/86_400 > t.Every
}
