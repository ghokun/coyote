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
