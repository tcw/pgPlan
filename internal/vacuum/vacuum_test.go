package vacuum

import (
	"math"
	"testing"
)

func TestTriggerHasALimit(t *testing.T) {
	if got := Trigger(1000, 0.2); got != 250 {
		t.Errorf("small table: %v", got)
	}
	if got := Trigger(2.3e9, 0.2); got != 1e8 {
		t.Errorf("big table: %v", got)
	}
}

func TestLocks(t *testing.T) {
	tests := []struct {
		kind                            Kind
		cmd                             Command
		cancelled, waits, reads, writes bool
	}{
		{Auto, Nothing, false, false, false, false},
		{Auto, AddColumn, true, false, true, true},
		{Auto, CreateIndex, true, false, false, true},
		{Auto, CreateIndexOnline, true, false, false, false},
		{Forced, AddColumn, false, true, true, true},
		{Manual, AddColumn, false, true, true, true},
		{Manual, CreateIndex, false, true, false, true},
		{Manual, CreateIndexOnline, false, true, false, false},
		{Full, Nothing, false, false, true, true},
		{Full, AddColumn, false, true, true, true},
	}
	for _, tt := range tests {
		o := Locks(tt.kind, tt.cmd)
		if o.Cancelled != tt.cancelled || o.CommandWaits != tt.waits || len(o.ReadsWait) > 0 != tt.reads || len(o.WritesWait) > 0 != tt.writes {
			t.Errorf("%s with %s: %+v", tt.kind, tt.cmd, o)
		}
	}
}

func TestEstimate(t *testing.T) {
	table := Table{Rows: 1e9, Dead: 1e8, Pages: 1.1e7, VisibleShare: 0.05, HeapMB: 80_000, Indexes: []Index{{MB: 24_000, EntryBytes: 22}}}
	slow := Estimate(table, Auto, Settings{CostLimit: 200, MemoryMB: 64})
	fast := Estimate(table, Auto, Settings{CostLimit: 2000, MemoryMB: 64})
	roomy := Estimate(table, Auto, Settings{CostLimit: 200, MemoryMB: 1024})
	if slow.Seconds <= fast.Seconds || slow.DiskMBps >= fast.DiskMBps {
		t.Errorf("a higher speed limit should be faster: %v and %v", slow.Seconds, fast.Seconds)
	}
	if slow.Passes <= 1 || roomy.Passes != 1 {
		t.Errorf("more memory should mean fewer passes: %d and %d", slow.Passes, roomy.Passes)
	}
	full := Estimate(table, Full, Settings{MemoryMB: 64})
	if full.ExtraMB < 80_000 {
		t.Errorf("vacuum full needs room for a copy, got %v MB", full.ExtraMB)
	}
	clean := Estimate(Table{Rows: 1000, Pages: 10, VisibleShare: 1}, Auto, Settings{CostLimit: 200, MemoryMB: 64})
	if clean.Seconds > 0.1 || clean.Passes != 0 {
		t.Errorf("nothing to clean: %+v", clean)
	}
	for _, r := range []Run{slow, fast, roomy, full, clean} {
		sum := 0.0
		for _, p := range r.Phases {
			sum += p.Seconds
		}
		if math.Abs(sum-r.Seconds) > 0.1 || r.CPU > 1 || r.DiskMBps > DiskMB {
			t.Errorf("%+v", r)
		}
	}
}
