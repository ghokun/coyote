package ipc_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ghokun/coyote/internal/ipc"
)

func TestRequireHost(t *testing.T) {
	h := ipc.RequireHost(ipc.LoopbackHosts("24124"), ipc.NewHandler(newStub(), ipc.Config{}))
	cases := []struct {
		host   string
		status int
	}{
		{"127.0.0.1:24124", http.StatusOK},
		{"localhost:24124", http.StatusOK},
		{"[::1]:24124", http.StatusOK},
		{"127.0.0.1:9999", http.StatusForbidden},     // wrong port
		{"127.0.0.1", http.StatusForbidden},          // no port
		{"evil.example:24124", http.StatusForbidden}, // DNS rebinding
		{"localhost.evil.example:24124", http.StatusForbidden},
		{"", http.StatusForbidden},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/v1/tasks", nil)
		req.Host = c.host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.status {
			t.Errorf("Host %q: status = %d, want %d", c.host, rec.Code, c.status)
		}
	}
}
