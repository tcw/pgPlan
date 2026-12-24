// Package spread works out how the values in each column are spread. It uses
// numbers measured in a real database when there are any, and guesses from the
// column's name, type and links when there are not.
package spread

import (
	"math"
	"regexp"
	"strings"

	"github.com/tcw/pgPlan/internal/schema"
)

// Column describes the values in one column.
type Column struct {
	Distinct    float64 // how many different values
	NullShare   float64 // 0 to 1
	Width       float64 // average bytes, with the length header if there is one
	Correlation float64 // 1 when the table is stored in this column's order
	Range       Range
}

// Range says what kind of values a column holds, for conditions such as "<".
type Range struct {
	Kind Kind
	Max  float64 // highest number, or days back in time
}

type Kind int

const (
	Unknown Kind = iota
	Numbers      // whole numbers from 1 to Max
	Amounts      // decimal numbers from 0 to Max
	Times        // the last Max days until now
)

// Input is what the spread depends on besides the schema.
type Input struct {
	Rows     map[string]float64            // by table key
	Distinct map[string]map[string]float64 // set by hand, by table key and column
	Days     float64                       // how far back the data goes
}

// Table works out the spread of every column in t.
func Table(s schema.Schema, t schema.Table, in Input) map[string]Column {
	rows := math.Max(1, in.Rows[t.Key()])
	out := make(map[string]Column, len(t.Columns))
	for _, c := range t.Columns {
		g := guess(s, t, c, rows, in)
		if c.Measured {
			g.NullShare, g.Width, g.Correlation = c.NullShare, c.Width, c.Correlation
			if c.Distinct > 0 {
				g.Distinct = c.Distinct
			} else if c.Distinct < 0 {
				g.Distinct = -c.Distinct * rows
			}
		}
		if d := in.Distinct[t.Key()][c.Name]; d > 0 {
			g.Distinct = d
		}
		g.Distinct = math.Max(1, math.Min(g.Distinct, rows))
		if g.Range.Kind == Numbers && g.Range.Max == 0 {
			g.Range.Max = g.Distinct
		}
		out[c.Name] = g
	}
	return out
}

var (
	few      = regexp.MustCompile(`(^|_)(status|state|type|kind|role|category|level|priority|currency|gender|locale|language|lang)$`)
	places   = regexp.MustCompile(`(^|_)(country|region|timezone)`)
	single   = regexp.MustCompile(`(email|url|slug|token|hash|phone|address|title|description|body|content|message|comment|note|name)`)
	long     = regexp.MustCompile(`(description|body|content|message|comment|note|html|markdown)`)
	amounts  = regexp.MustCompile(`(^|_)(quantity|qty|count|rating|score|position|rank|version|age)$`)
	inserted = regexp.MustCompile(`^(created|inserted|occurred|logged|recorded|received)(_|$)|^(timestamp|ts|time)$`)
)

func guess(s schema.Schema, t schema.Table, c schema.Column, rows float64, in Input) Column {
	name, typ := strings.ToLower(c.Name), strings.ToLower(c.Type)
	g := Column{Width: float64(c.Length)}
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.HasPrefix(typ, w) {
				return true
			}
		}
		return false
	}
	switch {
	case strings.HasSuffix(typ, "[]"):
		g.Distinct, g.Width = rows/10, 40
	case has("bool"):
		g.Distinct = 2
	case has("smallint", "integer", "bigint"):
		g.Distinct, g.Range.Kind = 1000, Numbers
		if amounts.MatchString(name) {
			g.Distinct = 10
		}
	case has("numeric"):
		g.Distinct, g.Width, g.Range = 1e5, 6, Range{Amounts, 1000}
	case has("real", "double"):
		g.Distinct, g.Range = rows/2, Range{Amounts, 1000}
	case has("timestamp"):
		g.Distinct, g.Range = rows, Range{Times, in.Days}
		if inserted.MatchString(name) {
			g.Correlation = 1
		}
	case has("date"):
		g.Distinct, g.Range = in.Days, Range{Times, in.Days}
		if inserted.MatchString(name) {
			g.Correlation = 1
		}
	case has("uuid"):
		g.Distinct = rows
	case has("json"):
		g.Distinct, g.Width = rows, 200
	case has("bytea"):
		g.Distinct, g.Width = rows, 500
	default:
		g.Distinct, g.Width = rows/10, 16
		switch {
		case few.MatchString(name):
			g.Distinct, g.Width = 5, 7
		case places.MatchString(name):
			g.Distinct, g.Width = 200, 4
		case long.MatchString(name):
			g.Distinct, g.Width = rows, 200
		case single.MatchString(name):
			g.Distinct, g.Width = rows, 24
		}
		for _, e := range s.Enums {
			if typ == strings.ToLower(e.Name) || typ == strings.ToLower(e.Schema+"."+e.Name) {
				g.Distinct, g.Width = float64(len(e.Labels)), 4
			}
		}
		if c.Length > 0 {
			g.Width = float64(c.Length)
		}
	}
	for _, i := range t.Indexes {
		if i.Unique && !i.Partial && len(i.Columns) == 1 && i.Columns[0] == c.Name {
			g.Distinct = rows
			if i.Primary && has("smallint", "integer", "bigint") {
				g.Correlation = 1
			}
		}
	}
	for _, k := range t.ForeignKeys {
		if len(k.Columns) == 1 && k.Columns[0] == c.Name {
			g.Distinct = math.Min(rows, math.Max(1, in.Rows[k.References]))
			if g.Range.Kind == Numbers {
				g.Range.Max = math.Max(1, in.Rows[k.References])
			}
		}
	}
	return g
}
