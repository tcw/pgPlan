// Package web serves the screens and answers their questions. It keeps no
// state: the browser sends the whole design with every question.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tcw/pgPlan/internal/design"
	"github.com/tcw/pgPlan/internal/planner"
	"github.com/tcw/pgPlan/internal/schema"
)

//go:embed static
var static embed.FS

// Loader turns an SQL script into a schema.
type Loader interface {
	Load(ctx context.Context, script string) (planner.Loaded, error)
}

const maxBody = 64 << 20 // a schema dump may carry rows, which are skipped

type server struct {
	name    string
	local   string
	loader  Loader
	designs *design.Service
}

// New returns the handler for the whole program. name is what the program
// calls itself on screen. local is where this computer's own databases are
// found: "localhost", except in a container.
func New(name, local string, l Loader, d *design.Service) (http.Handler, error) {
	files, err := fs.Sub(static, "static")
	if err != nil {
		return nil, err
	}
	s := server{name: name, local: local, loader: l, designs: d}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/name", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]string{"name": s.name}) })
	mux.HandleFunc("POST /api/connect", answer(s.connect))
	mux.HandleFunc("POST /api/load", answer(s.load))
	mux.HandleFunc("POST /api/example", answer(s.example))
	mux.HandleFunc("POST /api/look", answer(s.look))
	mux.HandleFunc("POST /api/years", answer(s.years))
	mux.HandleFunc("POST /api/suggest", answer(s.suggest))
	return protect(http.NewCrossOriginProtection().Handler(mux)), nil
}

// protect refuses requests that reach this computer under another name, which
// is how a website could otherwise get around the browser's own rules.
func protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "This program only answers on localhost.", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// problem is an error whose text is meant for the person.
type problem string

func (p problem) Error() string { return string(p) }

func answer[Q, A any](f func(context.Context, Q) (A, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q Q
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&q); err != nil {
			fail(w, http.StatusBadRequest, "That could not be read. It may be too big, or not a design file.")
			return
		}
		a, err := f(r.Context(), q)
		var p problem
		switch {
		case errors.As(err, &p):
			fail(w, http.StatusUnprocessableEntity, p.Error())
		case r.Context().Err() != nil: // the browser moved on
		case err != nil:
			log.Printf("%s: %v", r.URL.Path, err)
			fail(w, http.StatusInternalServerError, "Something went wrong: "+planner.Explain(err))
		default:
			reply(w, a)
		}
	}
}

func fail(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": text})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("send an answer: %v", err)
	}
}

type connectRequest struct {
	Address string `json:"address"`
}

func (s server) connect(ctx context.Context, q connectRequest) (design.Design, error) {
	c, err := pgx.ParseConfig(strings.TrimSpace(q.Address))
	if err != nil {
		return design.Design{}, problem("That address can’t be read. It should look like postgres://user:password@host:5432/database")
	}
	c.ConnectTimeout = 10 * time.Second
	c.RuntimeParams["default_transaction_read_only"] = "on"
	c.RuntimeParams["statement_timeout"] = "30000"
	c.RuntimeParams["application_name"] = s.name
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	typed := c.Host
	c.Host = s.reach(c.Host)
	for _, f := range c.Fallbacks {
		f.Host = s.reach(f.Host)
	}
	conn, err := pgx.ConnectConfig(ctx, c)
	if err != nil {
		return design.Design{}, problem("No connection to " + typed + ". " + reason(err))
	}
	defer conn.Close(context.WithoutCancel(ctx))
	read, err := schema.Read(ctx, conn)
	if err != nil {
		return design.Design{}, problem("The database answered, but its tables could not be read: " + planner.Explain(err))
	}
	if len(read.Tables) == 0 {
		return design.Design{}, problem("There are no tables in " + c.Database + " that this user can see.")
	}
	return design.New(c.Database, schema.Script(read), read, nil), nil
}

// reach says where to find a host that a person typed.
func (s server) reach(host string) string {
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.IsLoopback() {
		if s.local != "localhost" {
			return s.local
		}
	}
	return host
}

// reason keeps the useful end of a connection error, without the address.
func reason(err error) string {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			break
		}
		err = next
	}
	return planner.Explain(err)
}

type loadRequest struct {
	Name   string         `json:"name"`
	Script string         `json:"script"`
	Edit   *design.Design `json:"edit"` // the design whose schema is being changed
}

func (s server) load(ctx context.Context, q loadRequest) (design.Design, error) {
	l, err := s.loader.Load(ctx, q.Script)
	if err != nil {
		return design.Design{}, err
	}
	if len(l.Schema.Tables) == 0 {
		text := "There are no tables in this SQL."
		if len(l.Notes) > 0 {
			text = l.Notes[0]
		}
		return design.Design{}, problem(text)
	}
	if q.Edit != nil {
		return design.Edit(*q.Edit, l.Script, l.Schema, l.Notes), nil
	}
	return design.New(q.Name, l.Script, l.Schema, l.Notes), nil
}

func (s server) example(ctx context.Context, _ struct{}) (design.Design, error) {
	l, err := s.loader.Load(ctx, design.ExampleScript)
	if err != nil {
		return design.Design{}, err
	}
	return design.Webshop(design.New("webshop", l.Script, l.Schema, l.Notes)), nil
}

type lookRequest struct {
	Design design.Design  `json:"design"`
	At     design.Looking `json:"at"`
}

func (s server) look(ctx context.Context, q lookRequest) (design.View, error) {
	return s.designs.Look(ctx, q.Design, q.At)
}

func (s server) years(ctx context.Context, q lookRequest) (design.YearsView, error) {
	return s.designs.Years(ctx, q.Design)
}

type suggestion struct {
	Suggestion *design.Suggestion `json:"suggestion"`
}

func (s server) suggest(ctx context.Context, q lookRequest) (suggestion, error) {
	a, err := s.designs.Suggest(ctx, q.Design, q.At.Query)
	return suggestion{a}, err
}
