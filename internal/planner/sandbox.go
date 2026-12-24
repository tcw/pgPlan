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
	server   *embedded.EmbeddedPostgres
	dir      string
	data     string
	port     uint32
	password string

	mu      sync.Mutex // one model at a time
	admin   *pgx.Conn
	planner *pgx.Conn
	applied *applied
}

// Config says where the sandbox keeps its files.
type Config struct {
	CacheDir string    // keeps the downloaded Postgres between runs
	Binaries string    // a Postgres 18 installation to use instead, if set
	Log      io.Writer // Postgres's own messages
}

// Start downloads Postgres if needed and starts it on a free local port.
func Start(ctx context.Context, c Config) (*Sandbox, error) {
	if err := os.MkdirAll(c.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("create cache folder: %w", err)
	}
	dir, err := os.MkdirTemp("", "pgplan-")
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
	s := &Sandbox{dir: dir, data: filepath.Join(dir, "data"), port: port, password: rand.Text()}
	s.server = embedded.NewDatabase(embedded.DefaultConfig().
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
	if err := s.server.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start the local Postgres: %w", err)
	}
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
	conn, err := s.connect(ctx, admin, planDB)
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
	c, err := pgx.ParseConfig("sslmode=disable")
	if err != nil {
		return nil, err
	}
	c.Host, c.Port, c.User, c.Password, c.Database = "localhost", uint16(s.port), user, s.password, database
	return pgx.ConnectConfig(ctx, c)
}

// Close stops Postgres and removes its files.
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
	return errors.Join(s.server.Stop(), os.RemoveAll(s.dir))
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
