package ipc_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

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
			h := ipc.NewHandler(errService{newStub(), c.err}, nil)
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
	h := ipc.NewHandler(newStub(), nil)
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
		h := ipc.NewHandler(stub, nil)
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
	h := ipc.NewHandler(newStub(), nil)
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
