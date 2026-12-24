package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tcw/pgPlan/internal/design"
	"github.com/tcw/pgPlan/internal/planner"
)

type noTables struct{}

func (noTables) Load(context.Context, string) (planner.Loaded, error) { return planner.Loaded{}, nil }

func TestWhoMayAsk(t *testing.T) {
	h, err := New("test", "localhost", noTables{}, design.NewService(nil))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, host, origin, path, method, body string
		status                                 int
	}{
		{"own page", "localhost:7432", "", "/", "GET", "", 200},
		{"by number", "127.0.0.1:7432", "", "/api/name", "GET", "", 200},
		{"renamed host", "evil.example:7432", "", "/", "GET", "", 403},
		{"other website", "localhost:7432", "https://evil.example", "/api/load", "POST", `{"script":"x"}`, 403},
		{"own request", "localhost:7432", "http://localhost:7432", "/api/load", "POST", `{"script":"x"}`, 422},
		{"not JSON", "localhost:7432", "", "/api/load", "POST", "x", 400},
		{"bad address", "localhost:7432", "", "/api/connect", "POST", `{"address":"postgres://u:secret@h:x/d"}`, 422},
	}
	for _, tt := range tests {
		r := httptest.NewRequest(tt.method, "http://"+tt.host+tt.path, strings.NewReader(tt.body))
		if tt.origin != "" {
			r.Header.Set("Origin", tt.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tt.status {
			t.Errorf("%s: got %d %s, want %d", tt.name, w.Code, w.Body, tt.status)
		}
		if strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s: the answer shows the password", tt.name)
		}
	}
}

func TestReach(t *testing.T) {
	for _, c := range []struct{ local, host, want string }{
		{"localhost", "localhost", "localhost"},
		{"localhost", "127.0.0.1", "127.0.0.1"},
		{"host.docker.internal", "localhost", "host.docker.internal"},
		{"host.docker.internal", "::1", "host.docker.internal"},
		{"host.docker.internal", "db.example", "db.example"},
	} {
		if got := (server{local: c.local}).reach(c.host); got != c.want {
			t.Errorf("with %s, %s is reached at %s, want %s", c.local, c.host, got, c.want)
		}
	}
}
