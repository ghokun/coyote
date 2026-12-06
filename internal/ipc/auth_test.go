package ipc_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ghokun/coyote/internal/ipc"
)

func TestRequireBearer(t *testing.T) {
	h := ipc.RequireBearer("s3cret", ipc.NewHandler(newStub(), ipc.Config{}))
	cases := []struct {
		name   string
		path   string
		header string
		status int
	}{
		{"no header", "/v1/tasks", "", http.StatusUnauthorized},
		{"wrong token", "/v1/tasks", "Bearer nope", http.StatusUnauthorized},
		{"wrong scheme", "/v1/tasks", "Basic s3cret", http.StatusUnauthorized},
		{"token only", "/v1/tasks", "s3cret", http.StatusUnauthorized},
		{"token in query is ignored", "/v1/tasks?token=s3cret", "", http.StatusUnauthorized},
		{"token in query with access_token", "/v1/tasks?access_token=s3cret", "", http.StatusUnauthorized},
		{"valid", "/v1/tasks", "Bearer s3cret", http.StatusOK},
		{"healthz needs no token", "/v1/healthz", "", http.StatusNoContent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, c.path, nil)
			if c.header != "" {
				req.Header.Set("Authorization", c.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.status {
				t.Fatalf("status = %d, want %d", rec.Code, c.status)
			}
			if c.status == http.StatusUnauthorized && !strings.Contains(rec.Body.String(), `"unauthorized"`) {
				t.Fatalf("body = %s", rec.Body.String())
			}
		})
	}
}

func TestRequireBearerEmptyTokenRejectsEverything(t *testing.T) {
	h := ipc.RequireBearer("", ipc.NewHandler(newStub(), ipc.Config{}))
	req := httptest.NewRequest(http.MethodGet, "/v1/tasks", nil)
	req.Header.Set("Authorization", "Bearer ")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestNewTokenIsRandom(t *testing.T) {
	a, _ := ipc.NewToken()
	b, _ := ipc.NewToken()
	if len(a) != 64 || a == b {
		t.Fatalf("tokens look wrong: %q %q", a, b)
	}
}
