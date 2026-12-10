# Coyote v1 Roadmap: Daemon and HTTP API

> Revision 3 (December 2026). Supersedes revision 2.
> The focus is the daemon and its HTTP API.
> Changes from earlier revisions are summarised at the end.

## Background

Coyote is a RabbitMQ message sink: it declares an interceptor queue, binds it
to `exchange=routingKey` pairs, consumes, prints, and optionally stores
messages in SQLite. On `main` it still runs as one foreground `urfave/cli/v3`
`Action` (`coyote.go`) that ends on `Ctrl-C`.

Work in flight against this roadmap (a stack of small PRs; #170 and #171 were
closed and re-split):

| PRs | What | State |
|---|---|---|
| #178-#186 | Phase 1: daemon + CLI, split into paths, api, store, consume, connect, ipc, daemon, CLI, fetch filters | open |
| #187-#196 | Phase 2: `/v1` contract (camelCase, error codes, validation, `queue=`, message by id, healthz/status, OpenAPI, version skew) | open |
| #197-#201 | Phase 3: limits, bearer token, Host check, TCP listener, CLI over TCP | open |
| #202-#204 | Phase 4: CI, contract/security tests, README | open |
| #167 | Replace Godog with plain Go tests | issue |
| #165 | RabbitMQ integration tests (testcontainers) | issue |
| #156 | Credentials in `--url` visible in `ps` | issue |

## Goal

One binary, two front ends over **one versioned HTTP API**:

1. **CLI** (docker-like): `coyote consume ...` auto-starts a background daemon
   and submits a task; `list`, `stop`, `logs`, `fetch` and friends manage it.
2. **HTTP API** (`/v1`): the single contract the daemon exposes. The CLI is a
   thin client over it; scripts and other tools can use it directly.

v1.0.0 ships when the daemon, CLI and API are done and the `/v1` contract is
frozen.

## Architecture

```text
             +-----------------+        +---------------------------+
 coyote CLI -| unix socket     |------->|  daemon                   |
             | (0600, trusted) |        |                           |
             +-----------------+        |  /v1  JSON API           |
             +-----------------+        |        |                  |
 scripts ----| 127.0.0.1:PORT  |------->|        v                  |
             | (opt-in, token) |        |  TaskService --> supervisor
             +-----------------+        |            (tasks, AMQP, store)
                                        +---------------------------+
```

- **Single binary dispatch:** `coyote.go` is wiring only. Hidden `daemon`
  command runs the background process.
- **Daemon detection and auto-start:** socket probe on
  `$XDG_CONFIG_HOME/coyote/coyote.sock` (default `~/.config/coyote`), dir
  `0700`, socket `0600`. On `ENOENT`/`ECONNREFUSED` spawn
  `os.Executable() daemon` with `Setsid`, then poll. Stale socket is removed
  on failed dial. `daemon.pid` is diagnostics only. Unix-only for v1.
- **Supervisor:** one goroutine and one AMQP connection per task;
  `NotifyClose` + exponential backoff (1s to 30s, 5 tries, then `failed`).
  `daemon.db` persists task specs (redacted URL, never secrets).
- **Per-task error isolation:** task code returns errors and never calls
  `log.Fatal`/`os.Exit`. The supervisor marks only that task `failed`
  (`stats.error`). Done in #170, with a regression test.
- **Service layer:** `ipc.TaskService` is the one interface the JSON handlers
  call. The CLI client goes through the same handlers as any other client, so
  there is no second code path to drift.
- **Listeners:**
  - Unix socket serves `/v1/*`. Trust comes from file permissions.
  - Loopback TCP serves `/v1/*` only when enabled. See *Security*.
- **Signals:** `SIGINT`/`SIGTERM` or `POST /v1/shutdown` drains gracefully.
- **Layout:**
  - `coyote.go`: CLI wiring
  - `internal/api/`: wire types, errors, redaction (the contract)
  - `internal/ipc/`: socket paths, JSON handlers, client, auto-start
  - `internal/daemon/`: supervisor, reconnect, listeners, shutdown
  - `internal/consume/`: runner extracted from `coyote.go`
  - `internal/store/`: SQLite open, schema, insert, filtered query
  - `internal/paths/`: config dir resolution
  - `api/openapi.yaml`: the published `/v1` contract

## CLI surface

```text
coyote consume --url U --exchange k=v [--oauth --redirect-url R --insecure
               --queue Q --store F --silent --foreground]
coyote list [--json]                                    # ps = hidden alias
coyote start|stop|pause|resume <task-id>                # unique ID prefix ok
coyote rm <task-id> [--purge] [--delete-queue|--keep-queue] [--yes]
coyote logs <task-id> [--tail N]
coyote fetch <task-id> [--limit 100 --offset 0 --json --store F]
             [--exchange --routing-key --correlation-id --reply-to
              --headers --body]                         # messages = alias
coyote daemon [start --foreground | stop | status]      # hidden
coyote version
```

- `consume --foreground` keeps the old one-shot behaviour (replaces the
  `--detach` idea from revision 1).
- Bare `coyote --url ...` still runs in the foreground with a deprecation
  warning. Removed in v2.

## HTTP API (`/v1`)

The API is a product surface, not just IPC. It is described in
`api/openapi.yaml`, and a test checks that every registered route is in the
spec and vice versa.

### Endpoints

| Method | Path | Request | Response |
|---|---|---|---|
| `GET` | `/v1/status` | | `200 Status{version, startedAt, taskCount, socketPath}` |
| `GET` | `/v1/healthz` | | `204` (liveness, no auth on loopback) |
| `POST` | `/v1/tasks` | `CreateTask` | `201 Task` |
| `GET` | `/v1/tasks` | `?status=` | `200 {tasks: Task[]}` |
| `GET` | `/v1/tasks/{id}` | | `200 Task` |
| `POST` | `/v1/tasks/{id}/start\|stop\|pause\|resume` | | `200 Task`, `409` on illegal transition |
| `DELETE` | `/v1/tasks/{id}` | `?queue=keep\|delete&purge=true` | `200 Task` |
| `GET` | `/v1/tasks/{id}/messages` | `?limit&offset&exchange&routingKey&correlationId&replyTo&headers&body` | `200 {total, messages: Message[]}` |
| `GET` | `/v1/tasks/{id}/messages/{msgId}` | | `200 Message` |
| `GET` | `/v1/tasks/{id}/logs` | `?tail=N` | `200 {lines: string[]}` |
| `POST` | `/v1/shutdown` | | `202` |

### Contract rules (to fix before the v1 freeze)

- **One naming style:** camelCase everywhere. Today `Task` is camelCase but
  `Message` uses `routing_key`, `correlation_id`, `reply_to`. Fix before
  anyone depends on it.
- **Errors:** `{"error": {"code", "message", "cause"?}}` where `code` is a
  stable string (`task_not_found`, `illegal_transition`, `invalid_argument`,
  `no_store`, `unauthorized`, `internal`). Status codes: `400`, `401`, `403`,
  `404`, `409`, `500`. The CLI keys off `code`, never message text.
- **Validation:** bad `limit`/`offset`/`tail` return `400` instead of silently
  becoming `0`. `limit` is capped (default 100, max 1000).
- **Delete options:** one `queue=keep|delete` parameter instead of separate
  booleans, so "keep and delete" can't both be sent.
- **Secrets:** `CreateTask.password`/`oauthToken` are write-only. No response
  ever includes a secret; `url` is always redacted.
- **Versioning:** additive changes (new fields, endpoints, query params) are
  allowed in `/v1`. Anything breaking goes to `/v2`. Clients must ignore
  unknown fields. `GET /v1/status.version` lets the CLI warn on
  client/daemon version skew (also covers #134).
- **Limits:** request bodies capped (e.g. 1 MiB); server read/write timeouts set.

## Security (loopback listener)

The Unix socket is protected by `0600`. A TCP port on `127.0.0.1` is not: any
local user and any web page the user visits can reach it. So the TCP listener
is off by default and needs its own protection when enabled;
"loopback only" is not enough.

- **Opt-in:** enabled with `--api-addr` (or `COYOTE_API_ADDR`), e.g.
  `127.0.0.1:24124`. A non-loopback address requires an explicit
  `--api-allow-remote` and logs a warning.
- **Bearer token:** the daemon generates a random token at start, stored
  `0600` in the config dir. Every request on the TCP listener (except
  `/v1/healthz`) must send `Authorization: Bearer <token>`, otherwise `401`.
  This stops other local users, who cannot read the token file. The token is
  never accepted in a URL or query string.
- **DNS rebinding:** reject requests whose `Host` is not `127.0.0.1:PORT`,
  `localhost:PORT` or `[::1]:PORT`.
- **Browsers:** no CORS headers are sent, and cookies are not used for auth,
  so a web page cannot read responses or forge authenticated requests.
  Mutating routes require `Content-Type: application/json` where they take a
  body.
- **Secrets:** passwords go in the request body, never the URL, are never
  logged and never echoed in errors. This also helps #156.

## Storage

- **v1:** per-task `--store` SQLite files; the daemon is the only writer.
  `fetch` and the API read through the daemon. `fetch` without a store
  returns `400 no_store`. Filters use `INSTR` (literal, case-sensitive,
  AND-combined; #171).
- **Index:** add an index on `timestamp` so paging stays fast for large stores.
- **Later:** central `messages.db` with `task_id` and unified fetch;
  `--store` stays as an export override.

## Auth, queue lifecycle, logs

- **Auth:** `Connect(Config)` replaces `*cli.Command`-coupled auth. The CLI
  resolves password/OAuth in the foreground at submit time; the secret goes
  once over the socket and lives in daemon RAM only. After a daemon restart,
  tasks with secrets come back `failed` with `credentials_required`.
- **Queue lifecycle:** no interactive prompts in the daemon.
  `pause` cancels the consumer and keeps the queue; `resume` redeclares and
  rebinds; `stop` cancels; `rm` optionally deletes the queue.
- **Logs:** per-task ring buffer (~1000 lines) plus
  `~/.config/coyote/tasks/<id>.log`. Polling in the CLI for v1.

## Phases

**Phase 1: Daemon + CLI** (#178-#186)
Package split, socket + auto-start, supervisor with error isolation, all CLI
verbs, auth extraction, queue lifecycle, per-task store, fetch filters.
Exit: stack merged.

**Phase 2: HTTP API v1 contract** (#187-#196)
camelCase `Message`, structured error codes, input validation and limits,
`queue=keep|delete`, `GET /messages/{msgId}`, `/v1/healthz`, richer
`/v1/status`, `?status=` filter, `api/openapi.yaml` + route/spec consistency
test, CLI version skew warning, `timestamp` index.
Exit: OpenAPI spec reviewed; contract tests green.

**Phase 3: Loopback TCP listener** (#197-#201)
Opt-in `--api-addr`, bearer token, Host check, timeouts and body limits,
`daemon status` shows the listener address, `COYOTE_HOST` for the CLI.
Exit: every CLI operation works over TCP with the token; security tests green.

**Phase 4: Release 1.0.0** (#202-#204 done; the rest is the release itself)
Done in PRs: README (CLI, API, security model), CI runs all packages and
`goreleaser check`, bare-flag deprecation warning (from Phase 1).
Left for the maintainer: review the OpenAPI spec, tag `v1.0.0`, and treat
`/v1` as frozen from that tag on (additive changes only).

**Phase 5: Mock server**
Coyote reacts to messages and keeps score. See *Mock server* below.

**Later (post-1.0):** central messages DB, SSE for `logs -f` and live message
streaming, daemon-hosted OAuth and token refresh, log rotation, Windows named
pipes, message export/replay.

## Mock server (Phase 5)

Grow the sink into a RabbitMQ mock: describe expectations and reactions, start a
run, and see each expectation turn green or red.

### Two ways to run a scenario

- **Files**, for CI and anything repeatable: kept in version control and run with
  `coyote test run`.
- **The UI**, for ad hoc use: write or paste a scenario, start it, watch the
  lights, stop it. Both use the same format and the same `/v1/scenarios` API, so
  an ad hoc scenario can be saved as a file as it is.

### Scenario format

```yaml
name: order-payment
rules:
  - name: ask for payment
    when: { exchange: orders, routingKey: order.created, body: { json: { customer: acme } } }
    then:
      - publish:
          exchange: payments
          routingKey: payment.requested
          delay: 200ms
          body: '{"order": {{ .body.order }}}'
expect:
  - name: payment is confirmed
    match: { exchange: payments, routingKey: payment.confirmed }
    atLeast: 1
    within: 5s
  - name: nothing is cancelled
    match: { exchange: orders, routingKey: order.cancelled }
    never: true
```

The broker URL and password are not part of the file; they are given when the
run starts.

### Semantics

- **Criteria:** `exchange` (exact, required), `routingKey` (topic pattern with
  `*` and `#`), `headers` (all must be equal), `body.contains` (substring) or
  `body.json` (the message must contain at least these fields).
- **Expectations:** `atLeast` (default 1) turns green as soon as it is met.
  `exactly` and `never` can turn red at once but only turn green on stop.
  `within` is measured from the start of the run.
- **Result:** `passed` only if every expectation passed. `error` if the broker
  connection dropped or an action failed, because the verdict can't be trusted.
- **Tap mode:** coyote binds its own exclusive queue, so real consumers still get
  their messages. Exchanges must already exist. For direct exchanges give a
  `routingKey`.
- **Publishing is opt-in:** rules with `then` are refused unless the daemon runs
  with `--allow-publish`. Published messages carry a hop counter so a rule
  can't loop forever.
- **Runs are in memory:** they hold broker credentials, so they don't survive a
  daemon restart.

### Steps

1. Reconnect budget fix (a test tool must not quietly give up).
2. Matching rules.
3. Scenario model and expectation evaluation.
4. Scenario runs (observe) and publish actions.
5. `/v1/scenarios` API.
6. `coyote test run scenario.yaml -- <command>` for CI.
7. Scenario screen in the UI: editor, start/stop, green and red lights.
8. Later: stand-in mode (declare missing exchanges), a form-based rule builder,
   JSON path criteria.

## Tests

Plain Go tests only, following #167 (Godog removed).

- **Unit:** store (filters, paging, literal wildcards), supervisor (isolation,
  restart), `httptest` table tests for every `/v1` route (400/401/404/409,
  redaction, transitions, paging).
- **Contract:** routes vs `openapi.yaml`; golden JSON for `Task`, `Message`,
  error envelope.
- **Security:** TCP listener rejects missing/wrong token, bad `Host`, and
  tokens in the URL; no secret appears in any response body.
- **Integration** (`-tags integration`, #165): RabbitMQ via testcontainers;
  consume to store, pause/resume, reconnect, persistent vs ephemeral queues,
  then drive the same flow through the API.
- **CLI:** help/version golden output, auto-start on `ECONNREFUSED`.

## Risks

- Loopback TCP is weaker than the `0600` socket: mitigated by opt-in, bearer
  token and Host check (see Security).
- Freezing `/v1` too early: the contract fixes land before 1.0 and before
  external users depend on the API.
- Stale socket or pid after crash: unlink on failed dial, respawn.
- OAuth tasks can't survive a daemon restart in v1 (documented).
- SQLite locking: daemon-only writes.
- Two listeners double the attack surface: TCP is opt-in only.

## Changes from earlier revisions

- Revision 2 added the HTTP API as a public, versioned contract. Revision 3
  narrows the scope to the daemon, CLI and that API.
- The loopback TCP listener is opt-in and uses bearer-token auth.
- Phases are now: 1 Daemon + CLI, 2 API contract, 3 Loopback TCP listener,
  4 Release.
- Tests are plain Go (#167) plus integration (#165) and contract tests.
- Per-task error isolation is marked done in #170.
