package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	failed "github.com/ghokun/coyote/error"
	"github.com/ghokun/coyote/internal/api"
	"github.com/ghokun/coyote/internal/paths"
)

// Client talks to the daemon over its unix socket, or over the TCP API when
// COYOTE_HOST is set (see TCPHost).
type Client struct {
	http  *http.Client
	base  string // URL prefix, e.g. "http://coyote" or "http://127.0.0.1:24124"
	token string // bearer token; only set for TCP
}

// TCPHost returns the TCP API address the CLI should talk to (the
// COYOTE_HOST environment variable), or "" to use the unix socket.
func TCPHost() string { return os.Getenv("COYOTE_HOST") }

// NewClient dials the daemon with a short timeout: over TCP with a bearer
// token when COYOTE_HOST is set (token from COYOTE_API_TOKEN, else the token
// file in the config dir), otherwise over paths.SocketPath().
func NewClient() *Client {
	if host := TCPHost(); host != "" {
		token := os.Getenv("COYOTE_API_TOKEN")
		if token == "" {
			token, _ = paths.ReadToken()
		}
		return &Client{
			http:  &http.Client{Timeout: 15 * time.Second},
			base:  "http://" + host,
			token: token,
		}
	}
	return &Client{base: "http://coyote", http: &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				d := net.Dialer{Timeout: 2 * time.Second}
				return d.DialContext(ctx, "unix", paths.SocketPath())
			},
		},
	}}
}

func (c *Client) do(method, path string, query url.Values, body any, out any, okCodes ...int) error {
	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return failed.Because("failed to encode request:", err)
		}
		rdr = bytes.NewReader(buf)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequest(http.MethodGet, u, rdr)
	if err != nil {
		return failed.Because("failed to build request:", err)
	}
	req.Method = method
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return failed.Because("daemon is not reachable:", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return failed.Because("failed to read daemon response:", err)
	}
	ok := false
	if len(okCodes) == 0 {
		ok = resp.StatusCode >= 200 && resp.StatusCode < 300
	} else {
		for _, code := range okCodes {
			if resp.StatusCode == code {
				ok = true
			}
		}
	}
	if !ok {
		apiErr := &api.Error{Status: resp.StatusCode}
		var env api.ErrorEnvelope
		if json.Unmarshal(data, &env) == nil && env.Error.Code != "" {
			apiErr.Code, apiErr.Message, apiErr.Cause = env.Error.Code, env.Error.Message, env.Error.Cause
		}
		return apiErr
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return failed.Because("failed to decode daemon response:", err)
		}
	}
	return nil
}

func (c *Client) CreateTask(req api.CreateTaskRequest) (api.Task, error) {
	var t api.Task
	return t, c.do(http.MethodPost, "/v1/tasks", nil, req, &t, http.StatusCreated)
}

func (c *Client) List() ([]api.Task, error) {
	var r api.TasksResponse
	if err := c.do(http.MethodGet, "/v1/tasks", nil, nil, &r); err != nil {
		return nil, err
	}
	return r.Tasks, nil
}

func (c *Client) Get(id string) (api.Task, error) {
	var t api.Task
	return t, c.do(http.MethodGet, "/v1/tasks/"+id, nil, nil, &t)
}

func (c *Client) Action(id, action string) (api.Task, error) {
	var t api.Task
	return t, c.do(http.MethodPost, "/v1/tasks/"+id+"/"+action, nil, nil, &t)
}

func (c *Client) Delete(id string, deleteQueue, purge bool) (api.Task, error) {
	var t api.Task
	q := url.Values{}
	if deleteQueue {
		q.Set("queue", api.QueueDelete)
	} else {
		q.Set("queue", api.QueueKeep)
	}
	if purge {
		q.Set("purge", "true")
	}
	return t, c.do(http.MethodDelete, "/v1/tasks/"+id, q, nil, &t)
}

func (c *Client) Messages(id string, q api.MessagesQuery) (api.MessagesResponse, error) {
	var r api.MessagesResponse
	params := url.Values{}
	if q.Limit > 0 {
		params.Set("limit", strconv.Itoa(q.Limit))
	}
	if q.Offset > 0 {
		params.Set("offset", strconv.Itoa(q.Offset))
	}
	setFilter := func(key, val string) {
		if val != "" {
			params.Set(key, val)
		}
	}
	setFilter("exchange", q.Filter.Exchange)
	setFilter("routingKey", q.Filter.RoutingKey)
	setFilter("correlationId", q.Filter.CorrelationID)
	setFilter("replyTo", q.Filter.ReplyTo)
	setFilter("headers", q.Filter.Headers)
	setFilter("body", q.Filter.Body)
	return r, c.do(http.MethodGet, "/v1/tasks/"+id+"/messages", params, nil, &r)
}

// Message fetches one stored message by id.
func (c *Client) Message(id string, msgID int64) (api.Message, error) {
	var m api.Message
	return m, c.do(http.MethodGet, "/v1/tasks/"+id+"/messages/"+strconv.FormatInt(msgID, 10), nil, nil, &m)
}

type LogsResponse struct {
	Lines []string `json:"lines"`
}

func (c *Client) Logs(id string, tail int) ([]string, error) {
	var r LogsResponse
	q := url.Values{}
	if tail > 0 {
		q.Set("tail", strconv.Itoa(tail))
	}
	if err := c.do(http.MethodGet, "/v1/tasks/"+id+"/logs", q, nil, &r); err != nil {
		return nil, err
	}
	return r.Lines, nil
}

// Status returns the daemon's GET /v1/status.
func (c *Client) Status() (api.Status, error) {
	var st api.Status
	return st, c.do(http.MethodGet, "/v1/status", nil, nil, &st)
}

// StartScenario starts a run; it returns once the daemon is capturing.
func (c *Client) StartScenario(req api.StartScenarioRequest) (api.ScenarioRun, error) {
	var r api.ScenarioRun
	return r, c.do(http.MethodPost, "/v1/scenarios", nil, req, &r, http.StatusCreated)
}

// Scenario returns the live state of a run.
func (c *Client) Scenario(id string) (api.ScenarioRun, error) {
	var r api.ScenarioRun
	return r, c.do(http.MethodGet, "/v1/scenarios/"+url.PathEscape(id), nil, nil, &r)
}

// StopScenario ends a run and returns its final verdict.
func (c *Client) StopScenario(id string) (api.ScenarioRun, error) {
	var r api.ScenarioRun
	return r, c.do(http.MethodPost, "/v1/scenarios/"+url.PathEscape(id)+"/stop", nil, nil, &r)
}

// DeleteScenario stops and forgets a run.
func (c *Client) DeleteScenario(id string) error {
	return c.do(http.MethodDelete, "/v1/scenarios/"+url.PathEscape(id), nil, nil, nil)
}

func (c *Client) Shutdown() error {
	return c.do(http.MethodPost, "/v1/shutdown", nil, nil, nil, http.StatusAccepted)
}

// Probe reports whether a daemon answers on the socket.
func Probe() bool {
	c := NewClient()
	c.http.Timeout = 2 * time.Second
	return c.do(http.MethodGet, "/v1/healthz", nil, nil, nil, http.StatusNoContent) == nil
}

// VersionSkew returns a warning when the daemon and the CLI are different
// builds, or "" when they match or either is an unversioned dev build.
func VersionSkew(daemonVersion, clientVersion string) string {
	if daemonVersion == "" || daemonVersion == clientVersion ||
		daemonVersion == "development" || clientVersion == "development" {
		return ""
	}
	return fmt.Sprintf("daemon is version %s but this CLI is %s; run 'coyote daemon stop' to restart it with the current binary",
		daemonVersion, clientVersion)
}
