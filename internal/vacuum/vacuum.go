// Package vacuum estimates what vacuuming a table costs, and works out what
// has to wait for it. Defaults and lock rules are those of Postgres 18.
package vacuum

import "math"

// Kind is a way to vacuum a table.
type Kind string

const (
	Auto   Kind = "auto"   // autovacuum, which steps aside for other commands
	Forced Kind = "forced" // autovacuum to protect transaction ids, which does not
	Manual Kind = "manual" // VACUUM
	Full   Kind = "full"   // VACUUM FULL
)

const (
	pageMB     = 8192 / 1e6
	readCost   = 2     // vacuum_cost_page_miss
	writeCost  = 20    // vacuum_cost_page_dirty
	pause      = 0.002 // seconds, autovacuum_vacuum_cost_delay
	threshold  = 50    // autovacuum_vacuum_threshold
	maxTrigger = 1e8   // autovacuum_vacuum_max_threshold, new in Postgres 18

	// DiskMB is the disk speed that all estimates assume, in MB a second.
	DiskMB = 2000
	// workMB is how much one vacuum process gets through, in MB a second.
	workMB = 800
)

// Trigger is how many dead rows make autovacuum start.
func Trigger(rows, scaleFactor float64) float64 {
	return math.Min(threshold+rows*scaleFactor, maxTrigger)
}

// Table is what a vacuum needs to know about a table.
type Table struct {
	Rows, Dead   float64
	Pages        float64
	VisibleShare float64
	HeapMB       float64 // live rows
	Indexes      []Index
}

type Index struct {
	MB         float64
	EntryBytes float64
}

// Settings are the vacuum settings that matter. CostLimit 0 means no limit.
type Settings struct {
	CostLimit float64
	MemoryMB  float64
}

type Phase struct {
	Name    string
	Seconds float64
}

// Run is one vacuum of one table.
type Run struct {
	Seconds   float64
	Phases    []Phase
	DiskMBps  float64
	CPU       float64 // share of one core
	MemoryMB  float64
	Passes    int     // how many times it reads the indexes
	ExtraMB   float64 // disk space needed while it runs
	LogMB     float64 // written to the change log (WAL) at most
	Throttled bool
}

// Estimate works out one run.
func Estimate(t Table, kind Kind, s Settings) Run {
	if kind == Full {
		return estimateFull(t, s)
	}
	touched := t.Pages * (1 - t.VisibleShare)
	var indexPages, dirtyIndex float64
	for _, i := range t.Indexes {
		pages := i.MB / pageMB
		indexPages += pages
		dirtyIndex += pages * (1 - math.Exp(-t.Dead/math.Max(1, t.Rows)*8192/math.Max(1, i.EntryBytes)))
	}
	// Postgres keeps a list of dead rows: about 10 bytes for a page with a
	// few of them, 26 for a page with many.
	perPage := 10.0
	if t.Dead/math.Max(1, touched) > 3 {
		perPage = 26
	}
	need := touched * perPage / 1e6
	passes := 0.0
	if t.Dead > 0 {
		passes = math.Max(1, math.Ceil(need/s.MemoryMB))
	}
	cleaned := 0.0
	if t.Dead > 0 {
		cleaned = touched
	}
	r := Run{MemoryMB: math.Min(need, s.MemoryMB), Passes: int(passes), LogMB: (dirtyIndex + touched) * pageMB, Throttled: s.CostLimit > 0}
	busy, moved := 0.02, 0.0
	for _, p := range []struct {
		name        string
		read, write float64
	}{
		{"Find dead rows", touched, 0},
		{"Clean the indexes", indexPages * passes, dirtyIndex},
		{"Clean the table", cleaned, cleaned},
	} {
		mb := (p.read + p.write) * pageMB
		work := mb / workMB
		seconds := work
		if s.CostLimit > 0 {
			seconds = math.Max(work, work*0.3+(p.read*readCost+p.write*writeCost)/s.CostLimit*pause)
		}
		r.Phases = append(r.Phases, Phase{p.name, seconds})
		r.Seconds += seconds
		busy += work
		moved += mb
	}
	r.Seconds += 0.02
	r.DiskMBps = moved / r.Seconds
	r.CPU = math.Min(1, busy/r.Seconds)
	return r
}

func estimateFull(t Table, s Settings) Run {
	index := 0.0
	for _, i := range t.Indexes {
		index += i.MB
	}
	read := t.Pages * pageMB
	copying := (read + t.HeapMB) / workMB
	building := t.Rows*float64(len(t.Indexes))*7e-7 + index/workMB
	r := Run{
		Seconds: copying + building + 0.05,
		Phases:  []Phase{{"Copy the live rows", copying}, {"Build every index again", building}},
		CPU:     1, MemoryMB: s.MemoryMB, Passes: 1,
		ExtraMB: t.HeapMB + index, LogMB: t.HeapMB + index,
	}
	r.DiskMBps = math.Min(DiskMB, (read+2*t.HeapMB+2*index)/r.Seconds)
	return r
}
