package vacuum

// Mode is a Postgres table lock.
type Mode int

const (
	accessShare          Mode = iota // select
	rowExclusive                     // insert, update, delete
	shareUpdateExclusive             // vacuum, create index concurrently
	share                            // create index
	accessExclusive                  // alter table, vacuum full
)

// clashes lists the modes that each mode has to wait for, from
// https://www.postgresql.org/docs/18/explicit-locking.html
var clashes = map[Mode][]Mode{
	accessShare:          {accessExclusive},
	rowExclusive:         {share, accessExclusive},
	shareUpdateExclusive: {shareUpdateExclusive, share, accessExclusive},
	share:                {rowExclusive, shareUpdateExclusive, accessExclusive},
	accessExclusive:      {accessShare, rowExclusive, shareUpdateExclusive, share, accessExclusive},
}

func clash(a, b Mode) bool {
	for _, m := range clashes[a] {
		if m == b {
			return true
		}
	}
	return false
}

// Command is something a person runs while the table is being vacuumed.
type Command string

const (
	Nothing           Command = "none"
	AddColumn         Command = "column"
	CreateIndex       Command = "index"
	CreateIndexOnline Command = "concurrently"
)

type command struct {
	mode Mode
	runs float64 // length on the drawing, as a share of the vacuum
}

var commands = map[Command]command{
	AddColumn:         {accessExclusive, 0.02},
	CreateIndex:       {share, 0.2},
	CreateIndexOnline: {shareUpdateExclusive, 0.25},
}

// Starts is when the command arrives, as a share of the vacuum's run.
const Starts = 0.4

// Span is a stretch of time, where 1 is how long the vacuum takes undisturbed.
type Span struct{ From, To float64 }

// Outcome says who waits for whom.
type Outcome struct {
	VacuumEnds   float64
	Cancelled    bool // the vacuum gave way to the command
	CommandWaits bool
	WaitFor      Span // while the command waits
	Runs         Span // while the command runs
	ReadsWait    []Span
	WritesWait   []Span
}

// Queue reports whether the waiting command makes reads or writes wait too.
func (o Outcome) Queue() bool {
	return o.CommandWaits && len(o.ReadsWait)+len(o.WritesWait) > 0
}

// Locks works out what happens when cmd arrives partway through a vacuum.
func Locks(kind Kind, cmd Command) Outcome {
	mode := shareUpdateExclusive
	o := Outcome{VacuumEnds: 1}
	if kind == Full {
		mode = accessExclusive
		o.ReadsWait, o.WritesWait = []Span{{0, 1}}, []Span{{0, 1}}
	}
	c, ok := commands[cmd]
	if !ok {
		return o
	}
	starts := float64(Starts)
	if clash(c.mode, mode) {
		if kind == Auto {
			o.Cancelled = true
			o.VacuumEnds = Starts + 0.01 // deadlock_timeout, one second by default
			starts = o.VacuumEnds
		} else {
			o.CommandWaits = true
			starts = 1
		}
		o.WaitFor = Span{Starts, starts}
	}
	o.Runs = Span{starts, starts + c.runs}
	// Later requests queue behind the command, even while it only waits.
	from := starts
	if o.CommandWaits {
		from = Starts
	}
	if clash(accessShare, c.mode) {
		o.ReadsWait = append(o.ReadsWait, Span{from, o.Runs.To})
	}
	if clash(rowExclusive, c.mode) {
		o.WritesWait = append(o.WritesWait, Span{from, o.Runs.To})
	}
	return o
}
