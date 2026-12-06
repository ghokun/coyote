package daemon

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/paths"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func TestServeTCPListener(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	addr := freeAddr(t)
	done := make(chan error, 1)
	go func() { done <- Serve(Options{Version: "test", APIAddr: addr}) }()

	base := "http://" + addr
	var token string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tok, err := paths.ReadToken(); err == nil && tok != "" {
			if resp, err := http.Get(base + "/v1/healthz"); err == nil {
				_ = resp.Body.Close()
				token = tok
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if token == "" {
		t.Fatal("daemon did not come up")
	}
	if fi, err := os.Stat(paths.TokenPath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", fi, err)
	}

	do := func(method, path, host, auth string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, base+path, nil)
		if host != "" {
			req.Host = host
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	bearer := "Bearer " + token
	cases := []struct {
		name         string
		method, path string
		host, auth   string
		want         int
	}{
		{"healthz without token", "GET", "/v1/healthz", "", "", 204},
		{"tasks without token", "GET", "/v1/tasks", "", "", 401},
		{"tasks wrong token", "GET", "/v1/tasks", "", "Bearer wrong", 401},
		{"tasks token in query", "GET", "/v1/tasks?token=" + token, "", "", 401},
		{"tasks with token", "GET", "/v1/tasks", "", bearer, 200},
		{"rebinding host", "GET", "/v1/tasks", "evil.example:" + strings.Split(addr, ":")[1], bearer, 403},
		{"rebinding host healthz", "GET", "/v1/healthz", "evil.example", "", 403},
		{"status shows listener", "GET", "/v1/status", "", bearer, 200},
	}
	for _, c := range cases {
		if got := do(c.method, c.path, c.host, c.auth).StatusCode; got != c.want {
			t.Errorf("%s: status = %d, want %d", c.name, got, c.want)
		}
	}

	if got := do("POST", "/v1/shutdown", "", bearer).StatusCode; got != 202 {
		t.Fatalf("shutdown status = %d", got)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("daemon did not shut down")
	}
	if _, err := os.Stat(paths.TokenPath()); !os.IsNotExist(err) {
		t.Errorf("token file should be removed on shutdown, stat err = %v", err)
	}
}

func TestServeRejectsRemoteWithoutFlag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	err := Serve(Options{APIAddr: "0.0.0.0:24124"})
	if err == nil || !strings.Contains(fmt.Sprint(err), "api-allow-remote") {
		t.Fatalf("err = %v, want rejection mentioning --api-allow-remote", err)
	}
}
