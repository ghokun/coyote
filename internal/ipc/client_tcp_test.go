package ipc_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/ipc"
)

// With COYOTE_HOST set the client talks to the TCP API with the bearer token.
func TestClientOverTCP(t *testing.T) {
	srv := httptest.NewServer(ipc.RequireBearer("tok", ipc.NewHandler(newStub(), ipc.Config{})))
	defer srv.Close()
	t.Setenv("COYOTE_HOST", strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	t.Setenv("COYOTE_API_TOKEN", "tok")
	c := ipc.NewClient()
	if _, err := c.CreateTask(api.CreateTaskRequest{URL: "amqps://u@h", Exchanges: map[string]string{"e": "#"}}); err != nil {
		t.Fatalf("create over TCP: %v", err)
	}
	tasks, err := c.List()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("list = %v, %v", tasks, err)
	}
	if !ipc.Probe() {
		t.Fatal("probe over TCP failed (healthz needs no token)")
	}

	t.Setenv("COYOTE_API_TOKEN", "wrong")
	if _, err := ipc.NewClient().List(); !api.HasCode(err, api.CodeUnauthorized) {
		t.Fatalf("wrong token: err = %v, want unauthorized", err)
	}
}

func TestEnsureRunningDoesNotAutostartRemote(t *testing.T) {
	t.Setenv("COYOTE_HOST", "127.0.0.1:1")
	if err := ipc.EnsureRunning(); err == nil || !strings.Contains(err.Error(), "COYOTE_HOST") {
		t.Fatalf("err = %v", err)
	}
}
