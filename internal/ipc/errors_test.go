package ipc_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/ipc"
)

type errService struct {
	*stubService
	err error
}

func (s errService) Create(api.CreateTaskRequest) (api.Task, error) { return api.Task{}, s.err }

func TestErrorEnvelopeCodes(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not found", api.ErrNotFound("x"), http.StatusNotFound, api.CodeTaskNotFound},
		{"conflict", api.ErrConflict("nope"), http.StatusConflict, api.CodeIllegalTransition},
		{"bad request", api.ErrBadRequest("bad"), http.StatusBadRequest, api.CodeInvalidArgument},
		{"no store", api.ErrNoStore("x"), http.StatusBadRequest, api.CodeNoStore},
		{"internal", errors.New("disk exploded: /secret/path"), http.StatusInternalServerError, api.CodeInternal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := ipc.NewHandler(errService{newStub(), c.err}, ipc.Config{})
			rec := do(t, h, http.MethodPost, "/v1/tasks", api.CreateTaskRequest{})
			if rec.Code != c.status {
				t.Fatalf("status = %d, want %d", rec.Code, c.status)
			}
			var env api.ErrorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if env.Error.Code != c.code {
				t.Fatalf("code = %q, want %q", env.Error.Code, c.code)
			}
			if c.code == api.CodeInternal && env.Error.Message != "internal error" {
				t.Fatalf("internal details leaked: %q", env.Error.Message)
			}
		})
	}
}

func TestQueryParamValidation(t *testing.T) {
	h := ipc.NewHandler(newStub(), ipc.Config{})
	do(t, h, http.MethodPost, "/v1/tasks", api.CreateTaskRequest{URL: "amqps://u@h", Exchanges: map[string]string{"e": "#"}})
	bad := []string{
		"/v1/tasks/task-1/messages?limit=abc",
		"/v1/tasks/task-1/messages?limit=0",
		"/v1/tasks/task-1/messages?limit=-5",
		"/v1/tasks/task-1/messages?offset=x",
		"/v1/tasks/task-1/messages?offset=-1",
		"/v1/tasks/task-1/logs?tail=abc",
		"/v1/tasks/task-1/logs?tail=0",
	}
	for _, path := range bad {
		rec := do(t, h, http.MethodGet, path, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", path, rec.Code)
		}
	}
	good := []string{
		"/v1/tasks/task-1/messages",
		"/v1/tasks/task-1/messages?limit=5000&offset=0", // capped, not rejected
		"/v1/tasks/task-1/logs?tail=10",
	}
	for _, path := range good {
		if rec := do(t, h, http.MethodGet, path, nil); rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", path, rec.Code)
		}
	}
}

func TestDeleteQueueParam(t *testing.T) {
	cases := []struct {
		query  string
		status int
		want   [2]bool
	}{
		{"", http.StatusOK, [2]bool{false, false}},
		{"?queue=keep", http.StatusOK, [2]bool{false, false}},
		{"?queue=delete&purge=true", http.StatusOK, [2]bool{true, true}},
		{"?queue=both", http.StatusBadRequest, [2]bool{}},
		{"?deleteQueue=true", http.StatusOK, [2]bool{false, false}}, // legacy name ignored
		{"?purge=maybe", http.StatusBadRequest, [2]bool{}},
	}
	for _, c := range cases {
		stub := newStub()
		h := ipc.NewHandler(stub, ipc.Config{})
		do(t, h, http.MethodPost, "/v1/tasks", api.CreateTaskRequest{URL: "amqps://u@h", Exchanges: map[string]string{"e": "#"}})
		rec := do(t, h, http.MethodDelete, "/v1/tasks/task-1"+c.query, nil)
		if rec.Code != c.status {
			t.Errorf("%q: status = %d, want %d", c.query, rec.Code, c.status)
		}
		if c.status == http.StatusOK && stub.lastDelete != c.want {
			t.Errorf("%q: delete args = %v, want %v", c.query, stub.lastDelete, c.want)
		}
	}
}

func TestMessageByID(t *testing.T) {
	h := ipc.NewHandler(newStub(), ipc.Config{})
	do(t, h, http.MethodPost, "/v1/tasks", api.CreateTaskRequest{URL: "amqps://u@h", Exchanges: map[string]string{"e": "#"}})
	cases := []struct {
		path   string
		status int
		code   string
	}{
		{"/v1/tasks/task-1/messages/1", http.StatusOK, ""},
		{"/v1/tasks/task-1/messages/2", http.StatusNotFound, api.CodeMessageNotFound},
		{"/v1/tasks/nope/messages/1", http.StatusNotFound, api.CodeTaskNotFound},
		{"/v1/tasks/task-1/messages/abc", http.StatusBadRequest, api.CodeInvalidArgument},
		{"/v1/tasks/task-1/messages/0", http.StatusBadRequest, api.CodeInvalidArgument},
	}
	for _, c := range cases {
		rec := do(t, h, http.MethodGet, c.path, nil)
		if rec.Code != c.status {
			t.Errorf("%s: status = %d, want %d", c.path, rec.Code, c.status)
			continue
		}
		if c.code != "" {
			var env api.ErrorEnvelope
			_ = json.Unmarshal(rec.Body.Bytes(), &env)
			if env.Error.Code != c.code {
				t.Errorf("%s: code = %q, want %q", c.path, env.Error.Code, c.code)
			}
		}
	}
}

func TestStatusAndHealthz(t *testing.T) {
	started := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	h := ipc.NewHandler(newStub(), ipc.Config{Version: "1.2.3", SocketPath: "/run/coyote.sock", StartedAt: started})
	rec := do(t, h, http.MethodGet, "/v1/healthz", nil)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("healthz = %d %q, want 204 empty", rec.Code, rec.Body.String())
	}
	rec = do(t, h, http.MethodGet, "/v1/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	want := `{"version":"1.2.3","startedAt":"2026-12-06T12:00:00Z","taskCount":0,"socketPath":"/run/coyote.sock"}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestListStatusFilter(t *testing.T) {
	stub := newStub()
	h := ipc.NewHandler(stub, ipc.Config{})
	do(t, h, http.MethodPost, "/v1/tasks", api.CreateTaskRequest{URL: "amqps://u@h", Exchanges: map[string]string{"e": "#"}})
	count := func(query string) (int, int) {
		rec := do(t, h, http.MethodGet, "/v1/tasks"+query, nil)
		var resp api.TasksResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec.Code, len(resp.Tasks)
	}
	if code, n := count("?status=running"); code != 200 || n != 1 {
		t.Errorf("running: %d, %d tasks", code, n)
	}
	if code, n := count("?status=stopped"); code != 200 || n != 0 {
		t.Errorf("stopped: %d, %d tasks", code, n)
	}
	if code, _ := count("?status=bogus"); code != 400 {
		t.Errorf("bogus: %d, want 400", code)
	}
}

func rawPost(t *testing.T, h http.Handler, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/tasks", strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCreateRequiresJSONContentType(t *testing.T) {
	h := ipc.NewHandler(newStub(), ipc.Config{})
	valid := `{"url":"amqps://u@h","exchanges":{"e":"#"}}`
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		if rec := rawPost(t, h, ct, valid); rec.Code != http.StatusBadRequest {
			t.Errorf("Content-Type %q: status = %d, want 400", ct, rec.Code)
		}
	}
	if rec := rawPost(t, h, "application/json; charset=utf-8", valid); rec.Code != http.StatusCreated {
		t.Errorf("json with charset: status = %d, want 201", rec.Code)
	}
}

func TestRequestBodyLimit(t *testing.T) {
	h := ipc.NewHandler(newStub(), ipc.Config{})
	big := `{"url":"` + strings.Repeat("a", ipc.MaxBodyBytes) + `"}`
	rec := rawPost(t, h, "application/json", big)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "exceeds") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}
