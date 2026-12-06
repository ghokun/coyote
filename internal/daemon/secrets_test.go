package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/ipc"
)

// No /v1 response may ever contain a secret that was submitted at create time,
// whether it arrived embedded in the URL or in the write-only password field.
func TestNoSecretInAnyResponse(t *testing.T) {
	s := openWithRunner(t, blockRunner)
	h := ipc.NewHandler(s, ipc.Config{})
	const urlSecret, fieldSecret = "url-secret-123", "field-secret-456"

	call := func(method, path string, body any) string {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Body.String()
	}

	var all []string
	created := call(http.MethodPost, "/v1/tasks", api.CreateTaskRequest{
		URL:       "amqps://user:" + urlSecret + "@host/vh",
		Password:  fieldSecret,
		Exchanges: map[string]string{"ex": "#"},
	})
	all = append(all, created)
	var task api.Task
	if err := json.Unmarshal([]byte(created), &task); err != nil || task.ID == "" {
		t.Fatalf("create failed: %s", created)
	}
	// A request that is rejected must not echo the secret back either.
	all = append(all, call(http.MethodPost, "/v1/tasks", api.CreateTaskRequest{URL: "amqps://u:" + urlSecret + "@h"}))
	for _, p := range []string{
		"/v1/status", "/v1/tasks", "/v1/tasks?status=running", "/v1/tasks/" + task.ID,
		"/v1/tasks/" + task.ID + "/logs", "/v1/tasks/" + task.ID + "/messages",
	} {
		all = append(all, call(http.MethodGet, p, nil))
	}
	for _, a := range []string{"pause", "resume", "stop", "start"} {
		all = append(all, call(http.MethodPost, "/v1/tasks/"+task.ID+"/"+a, nil))
	}
	all = append(all, call(http.MethodDelete, "/v1/tasks/"+task.ID, nil))
	for i, body := range all {
		for _, secret := range []string{urlSecret, fieldSecret} {
			if strings.Contains(body, secret) {
				t.Errorf("response %d leaks %q: %s", i, secret, body)
			}
		}
	}
}
