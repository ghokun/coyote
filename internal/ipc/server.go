package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ghokun/coyote/internal/api"
)

// TaskService is the daemon surface exposed over HTTP. It is satisfied by
// daemon.Supervisor; defined here so ipc never imports daemon (daemon imports
// ipc for the serve loop — the reverse would be an import cycle).
type TaskService interface {
	Create(api.CreateTaskRequest) (api.Task, error)
	Get(string) (api.Task, bool)
	List() []api.Task
	Transition(id, action string) (api.Task, error)
	Delete(id string, deleteQueue, purge bool) (api.Task, error)
	Messages(id string, q api.MessagesQuery) (int, []api.Message, error)
	Message(id string, msgID int64) (api.Message, error)
	Logs(id string, tail int) ([]string, error)
}

// ScenarioService is the mock server surface. It is satisfied by mock.Manager.
type ScenarioService interface {
	Run(api.StartScenarioRequest) (api.ScenarioRun, error)
	Get(id string) (api.ScenarioRun, error)
	List() []api.ScenarioRun
	Stop(id string) (api.ScenarioRun, error)
	Delete(id string) (api.ScenarioRun, error)
}

// Config carries daemon facts the handler reports and the shutdown hook.
type Config struct {
	Version      string
	SocketPath   string
	APIAddr      string // TCP listener address, empty when off
	StartedAt    time.Time
	Scenarios    ScenarioService
	AllowPublish bool // reported by /v1/status
	// OnShutdown is invoked (in a goroutine, after the response is written)
	// when POST /v1/shutdown arrives; the serve loop performs graceful teardown.
	OnShutdown func()
}

// NewHandler wires a TaskService to HTTP-over-Unix-socket routes.
func NewHandler(s TaskService, cfg Config) http.Handler {
	h, _ := build(s, cfg)
	return limitBodies(h)
}

// MaxBodyBytes caps request bodies on every listener.
const MaxBodyBytes = 1 << 20 // 1 MiB

func limitBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// isJSON reports whether the request declares an application/json body.
func isJSON(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

// Routes lists every registered route pattern ("METHOD /path"). The contract
// test compares it with api/openapi.yaml so the two cannot drift.
func Routes() []string {
	_, routes := build(nil, Config{})
	return routes
}

func build(s TaskService, cfg Config) (http.Handler, []string) {
	mux := http.NewServeMux()
	var routes []string
	handle := func(pattern string, fn http.HandlerFunc) {
		routes = append(routes, pattern)
		mux.HandleFunc(pattern, fn)
	}
	writeErr := func(w http.ResponseWriter, err error) {
		code, status := api.Classify(err)
		msg := err.Error()
		if code == api.CodeInternal {
			log.Printf("internal error: %v", err)
			msg = "internal error"
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(api.ErrorEnvelope{Error: api.ErrorBody{Code: code, Message: msg}})
	}
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}

	handle("POST /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		if !isJSON(r) {
			writeErr(w, api.ErrBadRequest("Content-Type must be application/json"))
			return
		}
		var req api.CreateTaskRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				writeErr(w, api.ErrBadRequest(fmt.Sprintf("request body exceeds %d bytes", MaxBodyBytes)))
				return
			}
			writeErr(w, api.ErrBadRequest("invalid request body"))
			return
		}
		task, err := s.Create(req)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, task)
	})
	handle("GET /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		tasks := s.List()
		if v := r.URL.Query().Get("status"); v != "" {
			if !api.ValidStatus(api.TaskStatus(v)) {
				writeErr(w, api.ErrBadRequest("status must be one of running, paused, stopped, failed"))
				return
			}
			kept := tasks[:0:0]
			for _, t := range tasks {
				if t.Status == api.TaskStatus(v) {
					kept = append(kept, t)
				}
			}
			tasks = kept
		}
		writeJSON(w, http.StatusOK, api.TasksResponse{Tasks: withEmpty(tasks)})
	})
	handle("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, api.Status{
			Version:    cfg.Version,
			StartedAt:  cfg.StartedAt,
			TaskCount:  len(s.List()),
			SocketPath: cfg.SocketPath,
			APIAddr:    cfg.APIAddr,

			AllowPublish: cfg.AllowPublish,
		})
	})
	handle("GET /v1/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handle("GET /v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		task, ok := s.Get(r.PathValue("id"))
		if !ok {
			writeErr(w, api.ErrNotFound(r.PathValue("id")))
			return
		}
		writeJSON(w, http.StatusOK, task)
	})
	for _, action := range []string{"start", "stop", "pause", "resume"} {
		handle("POST /v1/tasks/{id}/"+action, func(w http.ResponseWriter, r *http.Request) {
			task, err := s.Transition(r.PathValue("id"), action)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, task)
		})
	}
	handle("DELETE /v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var deleteQueue bool
		switch v := q.Get("queue"); v {
		case "", api.QueueKeep:
		case api.QueueDelete:
			deleteQueue = true
		default:
			writeErr(w, api.ErrBadRequest("queue must be keep or delete"))
			return
		}
		var purge bool
		if v := q.Get("purge"); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				writeErr(w, api.ErrBadRequest("purge must be true or false"))
				return
			}
			purge = b
		}
		task, err := s.Delete(r.PathValue("id"), deleteQueue, purge)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, task)
	})
	handle("GET /v1/tasks/{id}/messages", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, err := intParam(q, "limit", 1, api.DefaultLimit)
		if err != nil {
			writeErr(w, err)
			return
		}
		offset, err := intParam(q, "offset", 0, 0)
		if err != nil {
			writeErr(w, err)
			return
		}
		if limit > api.MaxLimit {
			limit = api.MaxLimit
		}
		mq := api.MessagesQuery{
			Limit:  limit,
			Offset: offset,
			Filter: api.MessageFilter{
				Exchange:      q.Get("exchange"),
				RoutingKey:    q.Get("routingKey"),
				CorrelationID: q.Get("correlationId"),
				ReplyTo:       q.Get("replyTo"),
				Headers:       q.Get("headers"),
				Body:          q.Get("body"),
			},
		}
		total, msgs, err := s.Messages(r.PathValue("id"), mq)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, api.MessagesResponse{Total: total, Messages: msgs})
	})
	handle("GET /v1/tasks/{id}/messages/{msgId}", func(w http.ResponseWriter, r *http.Request) {
		msgID, err := strconv.ParseInt(r.PathValue("msgId"), 10, 64)
		if err != nil || msgID < 1 {
			writeErr(w, api.ErrBadRequest("msgId must be a positive integer"))
			return
		}
		m, err := s.Message(r.PathValue("id"), msgID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, m)
	})
	handle("GET /v1/tasks/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		tail, err := intParam(r.URL.Query(), "tail", 1, api.DefaultTail)
		if err != nil {
			writeErr(w, err)
			return
		}
		lines, err := s.Logs(r.PathValue("id"), tail)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
	})
	handle("POST /v1/scenarios", func(w http.ResponseWriter, r *http.Request) {
		if !isJSON(r) {
			writeErr(w, api.ErrBadRequest("Content-Type must be application/json"))
			return
		}
		var req api.StartScenarioRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, api.ErrBadRequest("invalid request body"))
			return
		}
		run, err := cfg.Scenarios.Run(req)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, run)
	})
	handle("GET /v1/scenarios", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, api.ScenarioRunsResponse{Runs: cfg.Scenarios.List()})
	})
	for _, op := range []struct {
		pattern string
		call    func(ScenarioService, string) (api.ScenarioRun, error)
	}{
		{"GET /v1/scenarios/{id}", ScenarioService.Get},
		{"POST /v1/scenarios/{id}/stop", ScenarioService.Stop},
		{"DELETE /v1/scenarios/{id}", ScenarioService.Delete},
	} {
		handle(op.pattern, func(w http.ResponseWriter, r *http.Request) {
			run, err := op.call(cfg.Scenarios, r.PathValue("id"))
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, run)
		})
	}
	handle("POST /v1/shutdown", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		if cfg.OnShutdown != nil {
			go cfg.OnShutdown()
		}
	})
	return mux, routes
}

// intParam reads an optional integer query parameter. A missing parameter
// yields def; a malformed value or one below min is an invalid_argument error
// rather than silently becoming zero.
func intParam(q url.Values, name string, min, def int) (int, error) {
	raw := q.Get(name)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, api.ErrBadRequest(name + " must be an integer")
	}
	if n < min {
		return 0, api.ErrBadRequest(fmt.Sprintf("%s must be at least %d", name, min))
	}
	return n, nil
}

func withEmpty(tasks []api.Task) []api.Task {
	if tasks == nil {
		return []api.Task{}
	}
	return tasks
}
