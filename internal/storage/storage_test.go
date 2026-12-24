package storage

import (
	"math"
	"testing"

	"github.com/tcw/pgPlan/internal/schema"
	"github.com/tcw/pgPlan/internal/spread"
)

func TestSizesMatchMeasuredOnes(t *testing.T) {
	// Measured on a real Postgres: 68 bytes a row, 22.5 an index entry.
	orders := schema.Table{Name: "orders", Columns: []schema.Column{
		{Name: "id", Length: 8, Align: 8}, {Name: "customer_id", Length: 8, Align: 8},
		{Name: "status", Length: -1, Align: 4}, {Name: "total", Length: -1, Align: 4}, {Name: "created_at", Length: 8, Align: 8},
	}}
	cols := map[string]spread.Column{
		"id": {Distinct: 1e6, Width: 8, Correlation: 1}, "customer_id": {Distinct: 1e5, Width: 8},
		"status": {Distinct: 5, Width: 5}, "total": {Distinct: 1e5, Width: 6}, "created_at": {Distinct: 1e6, Width: 8, Correlation: 1},
	}
	if in, aside := RowBytes(orders, cols); in != 68 || aside != 0 {
		t.Errorf("row takes %v and %v bytes", in, aside)
	}
	entry := EntryBytes(orders, schema.Index{Columns: []string{"created_at"}, Method: "btree"}, cols, 1e6)
	if math.Abs(entry-22.5) > 0.5 {
		t.Errorf("index entry takes %v bytes", entry)
	}
	if same := EntryBytes(orders, schema.Index{Columns: []string{"status"}, Method: "btree"}, cols, 1e6); same > 12 {
		t.Errorf("repeated values should share an entry, got %v bytes", same)
	}
}

func TestLongValuesMoveOutOfTheRow(t *testing.T) {
	table := schema.Table{Columns: []schema.Column{{Name: "id", Length: 8, Align: 8}, {Name: "body", Length: -1, Align: 4}}}
	in, aside := RowBytes(table, map[string]spread.Column{"body": {Width: 50_000}})
	if in > 100 || aside < 50_000 {
		t.Errorf("got %v in the row and %v aside", in, aside)
	}
}

func TestLevels(t *testing.T) {
	if got := Levels(1, 22); len(got) != 1 || got[0] != 1 {
		t.Errorf("tiny index: %v", got)
	}
	got := Levels(53e9, 22.5)
	if len(got) != 4 || got[0] != 1 {
		t.Errorf("big index: %v", got)
	}
}
