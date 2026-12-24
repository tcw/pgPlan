// Package planner asks a real Postgres how it would run queries on tables that
// do not exist yet. It runs a private Postgres whose tables are empty, and
// tells its planner how big they are and how their values are spread.
package planner

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	embedded "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/tcw/pgPlan/internal/schema"
)

// Version is the Postgres that makes the plans.
const Version = "18.7.0"

const (
	admin    = "postgres"
	designer = "designer" // runs everything a person typed, without admin rights
	planDB   = "plan"
)

// Sandbox is the private Postgres. The model it holds is only a cache: it is
// rebuilt from whatever Model it is asked about.
type Sandbox struct {
	stop     func() error // ends a Postgres that this program started
	data     string       // the folder with its files
	server   *pgx.ConnConfig
	password string // of the designer

	mu      sync.Mutex // one model at a time
	admin   *pgx.Conn
	planner *pgx.Conn
	applied *applied
}

// Config says where a sandbox that Start starts keeps its files.
type Config struct {
	CacheDir string    // keeps the downloaded Postgres between runs
	Binaries string    // a Postgres 18 installation to use instead, if set
	Log      io.Writer // Postgres's own messages
}

// Connect uses a Postgres 18 that something else started, such as the one in
// compose.yaml. It must be there for this program alone, and its data folder
// must be found under the same path here.
func Connect(ctx context.Context, address string) (*Sandbox, error) {
	server, err := pgx.ParseConfig(address)
	if err != nil {
		return nil, fmt.Errorf("read the address of the planning Postgres: %w", err)
	}
	s := &Sandbox{server: server, password: rand.Text(), stop: func() error { return nil }}
	conn, err := s.connect(ctx, server.User, "postgres")
	if err != nil {
		return nil, fmt.Errorf("connect to the planning Postgres: %w", err)
	}
	err = s.claim(ctx, conn)
	conn.Close(ctx)
	if err == nil {
		err = s.prepare(ctx)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// claim checks that a Postgres is safe to use as the sandbox, and removes
// what an earlier run left in it.
func (s *Sandbox) claim(ctx context.Context, conn *pgx.Conn) error {
	var version int
	var others []string
	err := conn.QueryRow(ctx, `select current_setting('server_version_num')::int, current_setting('data_directory'),
		array(select datname::text from pg_database where not datistemplate and datname not in ('postgres', $1) and datname !~ '^load_[a-z2-7]{26}$')`,
		planDB).Scan(&version, &s.data, &others)
	if err != nil {
		return fmt.Errorf("look at the planning Postgres: %w", err)
	}
	if version/10000 != 18 {
		return fmt.Errorf("the planning Postgres must be version 18, not %d", version/10000)
	}
	if len(others) > 0 {
		return fmt.Errorf("the planning Postgres holds other databases (%s). Give this program a Postgres of its own", strings.Join(others, ", "))
	}
	if _, err := os.Stat(filepath.Join(s.data, "PG_VERSION")); err != nil {
		return fmt.Errorf("the files of the planning Postgres can't be reached: %w", err)
	}
	rows, err := conn.Query(ctx, "select datname::text from pg_database where datname = $1 or datname ~ '^load_[a-z2-7]{26}$'", planDB)
	if err != nil {
		return fmt.Errorf("look for leftovers: %w", err)
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("look for leftovers: %w", err)
	}
	var clean []string
	for _, name := range old {
		clean = append(clean, "drop database "+name+" with (force)")
	}
	clean = append(clean, "drop role if exists "+designer, "create database "+planDB+" template template0")
	for _, sql := range clean {
		if _, err := conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("clear the planning Postgres: %w", err)
		}
	}
	return nil
}

// Start downloads Postgres if needed and starts it on a free local port.
func Start(ctx context.Context, c Config) (*Sandbox, error) {
	if err := os.MkdirAll(c.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("create cache folder: %w", err)
	}
	dir, err := os.MkdirTemp("", "pg4sight-")
	if err != nil {
		return nil, fmt.Errorf("create working folder: %w", err)
	}
	port, err := freePort()
	if err != nil {
		return nil, fmt.Errorf("find a free port: %w", err)
	}
	binaries := c.Binaries
	if binaries == "" {
		binaries = filepath.Join(c.CacheDir, "postgres-"+Version)
	}
	server, err := pgx.ParseConfig("sslmode=disable")
	if err != nil {
		return nil, err
	}
	s := &Sandbox{data: filepath.Join(dir, "data"), server: server, password: rand.Text()}
	server.Host, server.Port, server.User, server.Password = "localhost", uint16(port), admin, s.password
	postgres := embedded.NewDatabase(embedded.DefaultConfig().
		Version(Version).Port(port).Username(admin).Password(s.password).Database(planDB).
		CachePath(c.CacheDir).BinariesPath(binaries).RuntimePath(filepath.Join(dir, "run")).DataPath(s.data).
		Locale("C").Encoding("UTF8").Logger(c.Log).StartTimeout(time.Minute).
		StartParameters(map[string]string{
			"listen_addresses":                 "localhost",
			"unix_socket_directories":          "",
			"autovacuum":                       "off", // it would try to read the pretend tables
			"fsync":                            "off",
			"jit":                              "off",
			"max_connections":                  "20",
			"max_locks_per_transaction":        "1024",
			"shared_buffers":                   "32MB",
			"default_statistics_target":        "100",
			"track_activities":                 "off",
			"max_wal_size":                     "256MB",
			"log_min_messages":                 "fatal",
			"log_min_error_statement":          "panic",
			"client_connection_check_interval": "1s",
		}))
	if err := postgres.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start the local Postgres: %w", err)
	}
	s.stop = func() error { return errors.Join(postgres.Stop(), os.RemoveAll(dir)) }
	if err := s.prepare(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func freePort() (uint32, error) {
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return uint32(l.Addr().(*net.TCPAddr).Port), nil
}

func (s *Sandbox) prepare(ctx context.Context) error {
	conn, err := s.connect(ctx, s.server.User, planDB)
	if err != nil {
		return fmt.Errorf("connect to the local Postgres: %w", err)
	}
	s.admin = conn
	for _, sql := range []string{
		fmt.Sprintf("create role %s login password '%s' connection limit 5", designer, s.password),
		"alter role " + designer + " set statement_timeout = '10s'",
		"alter role " + designer + " set lock_timeout = '5s'",
	} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("prepare the local Postgres: %w", err)
		}
	}
	return nil
}

func (s *Sandbox) connect(ctx context.Context, user, database string) (*pgx.Conn, error) {
	c := s.server.Copy()
	c.User, c.Database = user, database
	if user == designer {
		c.Password = s.password
	}
	return pgx.ConnectConfig(ctx, c)
}

// wake connects again if Postgres was restarted. The caller holds the lock.
func (s *Sandbox) wake(ctx context.Context) error {
	if s.admin.Ping(ctx) == nil || ctx.Err() != nil {
		return ctx.Err()
	}
	s.applied = nil
	s.admin.Close(ctx)
	conn, err := s.connect(ctx, s.server.User, planDB)
	if err != nil {
		return fmt.Errorf("reach the planning Postgres: %w", err)
	}
	s.admin = conn
	return nil
}

// Close leaves Postgres. One that Start started is stopped and its files removed.
func (s *Sandbox) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, c := range []*pgx.Conn{s.admin, s.planner} {
		if c != nil {
			c.Close(ctx)
		}
	}
	return s.stop()
}

// Loaded is a schema read from an SQL script.
type Loaded struct {
	Schema schema.Schema
	Script string   // the statements that shaped it
	Notes  []string // what was left out, and why
}

// Load runs a script in an empty database and reads back the schema it makes.
func (s *Sandbox) Load(ctx context.Context, script string) (Loaded, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.wake(ctx); err != nil {
		return Loaded{}, err
	}
	name := "load_" + strings.ToLower(rand.Text())
	if _, err := s.admin.Exec(ctx, "create database "+name+" owner "+designer+" template template0"); err != nil {
		return Loaded{}, fmt.Errorf("create an empty database: %w", err)
	}
	defer s.admin.Exec(context.WithoutCancel(ctx), "drop database if exists "+name+" with (force)")
	conn, err := s.connect(ctx, designer, name)
	if err != nil {
		return Loaded{}, fmt.Errorf("connect to the empty database: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))

	var out Loaded
	var kept []string
	leftOut := map[string]int{}
	for _, statement := range schema.Split(script) {
		yes, kind := schema.ShapesSchema(statement)
		if kind != "" {
			leftOut[kind]++
		}
		if !yes {
			continue
		}
		if _, err := conn.PgConn().Exec(ctx, statement).ReadAll(); err != nil {
			if ctx.Err() != nil {
				return Loaded{}, ctx.Err()
			}
			out.Notes = append(out.Notes, fmt.Sprintf("%s: %s", shorten(statement), Explain(err)))
			continue
		}
		kept = append(kept, statement)
	}
	for _, kind := range []string{"view", "materialized view", "recursive view", "trigger", "policy", "rule", "procedure", "aggregate", "foreign"} {
		if n := leftOut[kind]; n == 1 {
			out.Notes = append(out.Notes, "1 "+kind+" was left out. It is not used yet.")
		} else if n > 1 {
			out.Notes = append(out.Notes, fmt.Sprintf("%d %s statements were left out. They are not used yet.", n, kind))
		}
	}
	if len(kept) > 0 {
		out.Script = strings.Join(kept, ";\n\n") + ";\n"
	}
	if out.Schema, err = schema.Read(ctx, conn); err != nil {
		return Loaded{}, err
	}
	return out, nil
}

func shorten(statement string) string {
	s := strings.Join(strings.Fields(statement), " ")
	if len(s) > 60 {
		s = strings.ToValidUTF8(s[:57], "") + "..."
	}
	return s
}

// Explain turns a Postgres error into its message and hint.
func Explain(err error) string {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err.Error()
	}
	if pg.Hint != "" {
		return pg.Message + ". " + pg.Hint
	}
	return pg.Message
}
