# Coyote v1 Roadmap: Daemon, HTTP API and Web UI

> Revision 2 (December 2026). Supersedes the daemon + CLI-only draft in PR #169.
> Changes from revision 1 are summarised at the end.

## Background

Coyote is a RabbitMQ message sink: it declares an interceptor queue, binds it
to `exchange=routingKey` pairs, consumes, prints, and optionally stores
messages in SQLite. On `main` it still runs as one foreground `urfave/cli/v3`
`Action` (`coyote.go`) that ends on `Ctrl-C`.

Work already in flight against this roadmap:

| PR / issue | What | State |
|---|---|---|
| #170 | Daemon + CLI (Phase 1 below) | open, implemented |
| #171 | Substring filters on `fetch` | open, stacked on #170 |
| #172 | htmx web UI served by the daemon | issue, not started |
| #167 | Replace Godog with plain Go tests | issue |
| #165 | RabbitMQ integration tests (testcontainers) | issue |
| #156 | Credentials in `--url` visible in `ps` | issue |

## Goal

One binary, three front ends over **one versioned HTTP API**:

1. **CLI** (docker-like): `coyote consume ...` auto-starts a background daemon
   and submits a task; `list`, `stop`, `logs`, `fetch` and friends manage it.
2. **HTTP API** (`/v1`): the single contract the daemon exposes. The CLI is a
   thin client over it; scripts can use it directly.
3. **Web UI**: server-rendered pages served by the daemon on loopback, with
   feature parity with the CLI, built on the same service layer as the API.

v1.0.0 ships when all three are done and the `/v1` contract is frozen.

## Architecture

```text
             +-----------------+        +---------------------------+
 coyote CLI -| unix socket     |---+    |  daemon                   |
             | (0600, trusted) |   |    |                           |
             +-----------------+   +--->|  /v1  JSON API  -+        |
             +-----------------+   |    |                  +--> TaskService --> supervisor
 browser ----| 127.0.0.1:PORT  |---+--->|  /    HTML UI   -+        |    (tasks, AMQP, store)
             | (token-gated)   |        |                           |
             +-----------------+        +---------------------------+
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
- **Service layer:** `ipc.TaskService` is the one interface both the JSON
  handlers and the UI handlers call. Nothing in `internal/ui` talks to the
  supervisor or store directly, so the UI and API cannot drift.
- **Two listeners, two path spaces:**
  - Unix socket serves `/v1/*` only. Trust comes from file permissions.
  - Loopback TCP serves the UI at `/` and, opt-in, `/v1/*`. See *Security*.
  - Path spaces are separate (`/v1` is JSON, everything else is HTML).
    No `Accept`-header content negotiation on the same route.
- **Signals:** `SIGINT`/`SIGTERM` or `POST /v1/shutdown` drains gracefully.
- **Layout:**
  - `coyote.go`: CLI wiring
  - `internal/api/`: wire types, errors, redaction (the contract)
  - `internal/ipc/`: socket paths, JSON handlers, client, auto-start
  - `internal/daemon/`: supervisor, reconnect, listeners, shutdown
  - `internal/consume/`: runner extracted from `coyote.go`
  - `internal/store/`: SQLite open, schema, insert, filtered query
  - `internal/ui/`: HTML handlers, `embed`ded templates, CSS, vendored htmx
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
coyote ui [--print]                                     # open UI in browser
coyote daemon [start --foreground | stop | status]      # hidden
coyote version
```

- `consume --foreground` keeps the old one-shot behaviour (replaces the
  `--detach` idea from revision 1).
- Bare `coyote --url ...` still runs in the foreground with a deprecation
  warning. Removed in v2.
- `coyote ui` asks the daemon for its UI URL (with login token) and opens it,
  or prints it with `--print`. `daemon status` also shows the UI URL.

## HTTP API (`/v1`)

The API is a product surface, not just IPC. It is described in
`api/openapi.yaml`, and a test checks that every registered route is in the
spec and vice versa.

### Endpoints

| Method | Path | Request | Response |
|---|---|---|---|
| `GET` | `/v1/status` | | `200 Status{version, startedAt, taskCount, socketPath, uiUrl?}` |
| `GET` | `/v1/healthz` | | `204` (liveness, no auth on loopback) |
| `POST` | `/v1/tasks` | `CreateTask` | `201 Task` |
| `GET` | `/v1/tasks` | `?status=` | `200 {tasks: Task[]}` |
| `GET` | `/v1/tasks/{id}` | | `200 Task` |
| `POST` | `/v1/tasks/{id}/start\|stop\|pause\|resume` | | `200 Task`, `409` on illegal transition |
| `DELETE` | `/v1/tasks/{id}` | `?queue=keep\|delete&purge=true` | `200 Task` |
| `GET` | `/v1/tasks/{id}/messages` | `?limit&offset&exchange&routingKey&correlationId&replyTo&headers&body` | `200 {total, messages: Message[]}` |
| `GET` | `/v1/tasks/{id}/messages/{msgId}` | | `200 Message` (UI detail view) |
| `GET` | `/v1/tasks/{id}/logs` | `?tail=N` | `200 {lines: string[]}` |
| `POST` | `/v1/shutdown` | | `202` |

### Contract rules (to fix before the v1 freeze)

- **One naming style:** camelCase everywhere. Today `Task` is camelCase but
  `Message` uses `routing_key`, `correlation_id`, `reply_to`. Fix in #170
  before anyone depends on it.
- **Errors:** `{"error": {"code", "message", "cause"?}}` where `code` is a
  stable string (`task_not_found`, `illegal_transition`, `invalid_argument`,
  `no_store`, `unauthorized`, `internal`). Status codes: `400`, `401`, `403`,
  `404`, `409`, `500`. The CLI and UI key off `code`, never message text.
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

## Web UI

Scope follows #172: server-rendered `html/template` + vendored htmx, no build
step, no other JS or CSS framework, hand-written CSS.

### Pages

| Route | Purpose | CLI equivalent |
|---|---|---|
| `/` | Task list: ID, redacted URL, exchanges, queue, status, received count, error. Polls every 5s. | `list` |
| `/tasks/new` | Create form: URL, username, password, exchange rows (add/remove), queue, store, insecure | `consume` |
| `/tasks/{id}` | Detail + stats + start/stop/pause/resume/remove buttons | `start/stop/...`, `rm` |
| `/tasks/{id}/messages` | Paged table, all six substring filters, total count, row expands to headers/body | `fetch` |
| `/tasks/{id}/logs` | Tail selector, polling refresh, `aria-live="polite"` | `logs --tail` |
| `/daemon` | Version, uptime, socket path, task count, shutdown with confirm step | `daemon status/stop` |

### Rules

- **Progressive enhancement:** every action is a real `<form method="post">`
  or link and works with JS disabled. htmx only swaps fragments. Full page on
  normal GET, fragment when `HX-Request: true`.
- **POST-only mutations** from forms (`POST /tasks/{id}/remove`, not
  `DELETE`), with Post/Redirect/Get so refresh never resubmits.
- **Accessibility:** semantic landmarks, `<label for>` on every input, visible
  focus, status shown as text and not only colour, errors rendered as text
  from the API `code`.
- **Zero custom `<script>`.** The only script tag is the vendored htmx file,
  served from `embed.FS` with a pinned version and SRI hash.
- **OAuth in the UI:** out of scope for v1.0 (same as the CLI-detached case).
  The create form offers basic auth only and links to `coyote consume
  --oauth`. Daemon-hosted OAuth is a good fit for the UI later, since a
  browser is already present (see Later).

## Security (loopback listener)

The Unix socket is protected by `0600`. A TCP port on `127.0.0.1` is not: any
local user and any web page the user visits can reach it. So the UI listener
needs its own protection; "loopback only" is not enough.

- **Bind:** `127.0.0.1` only by default (`--ui-addr`, `COYOTE_UI_ADDR`;
  default fixed port `127.0.0.1:24124`, falling back to an ephemeral port if
  taken). `--no-ui` disables it. A non-loopback address requires an explicit
  `--ui-allow-remote` and logs a warning.
- **Access token:** the daemon generates a random token at start, stored
  `0600` in the config dir. `coyote ui` opens `http://127.0.0.1:PORT/login?t=TOKEN`,
  which sets an `HttpOnly; SameSite=Strict` cookie and redirects to `/`.
  Every other request without the cookie gets `401`. This stops other local
  users (who cannot read the token file).
- **DNS rebinding:** reject requests whose `Host` is not `127.0.0.1:PORT`,
  `localhost:PORT` or `[::1]:PORT`.
- **CSRF:** `SameSite=Strict` plus an `Origin` check on all POSTs, plus a
  per-session CSRF token in forms.
- **Headers:** `Content-Security-Policy: default-src 'self'` (no inline
  script, which the zero-JS rule makes free), `X-Frame-Options: DENY`,
  `Referrer-Policy: no-referrer`.
- **Secrets in the create form:** the password goes in a separate
  `type=password` field and is never put in the URL, never echoed back on
  validation errors, and never logged. This also helps #156.
- **JSON API on TCP:** off by default. `--ui-api` exposes `/v1` on the
  loopback listener behind the same token (as `Authorization: Bearer`).

## Storage

- **v1:** per-task `--store` SQLite files; the daemon is the only writer.
  `fetch`, the API and the UI all read through the daemon. `fetch` without a
  store returns `400 no_store`; the UI shows "this task does not store
  messages". Filters use `INSTR` (literal, case-sensitive, AND-combined; #171).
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
  `~/.config/coyote/tasks/<id>.log`. Polling in CLI and UI for v1.

## Phases

**Phase 1: Daemon + CLI** (#170, #171)
Package split, socket + auto-start, supervisor with error isolation, all CLI
verbs, auth extraction, queue lifecycle, per-task store, fetch filters.
Exit: #170 and #171 merged after the contract fixes below.

**Phase 2: HTTP API v1 contract**
camelCase `Message`, structured error codes, input validation and limits,
`queue=keep|delete`, `GET /messages/{msgId}`, `/v1/healthz`, richer
`/v1/status`, `api/openapi.yaml` + route/spec consistency test, CLI version
skew warning.
Exit: OpenAPI spec reviewed; contract tests green.

**Phase 3: Web UI** (#172)
Loopback listener with token, Host, Origin and CSRF checks; `coyote ui`;
`internal/ui` pages above; vendored htmx; a11y pass.
Exit: every CLI operation doable in the browser, works with JS off.

**Phase 4: Release 1.0.0**
README (CLI, API, UI, security model), GoReleaser check, deprecation notice
for bare flags, `/v1` frozen.

**Later (post-1.0):** central messages DB, SSE for `logs -f` and live UI
updates, daemon-hosted OAuth (UI first) and token refresh, log rotation,
Windows named pipes, message export/replay from the UI.

## Tests

Plain Go tests only, following #167 (Godog removed).

- **Unit:** store (filters, paging, literal wildcards), supervisor (isolation,
  restart), `httptest` table tests for every `/v1` route (400/401/404/409,
  redaction, transitions, paging).
- **Contract:** routes vs `openapi.yaml`; golden JSON for `Task`, `Message`,
  error envelope.
- **UI:** `httptest` for every page: full page vs `HX-Request` fragment,
  POST/redirect/GET, error rendering, no secret in any response body, token,
  Host, Origin and CSRF rejections. HTML checked for labels and landmarks.
- **Integration** (`-tags integration`, #165): RabbitMQ via testcontainers;
  consume to store, pause/resume, reconnect, persistent vs ephemeral queues,
  then drive the same flow through the API and the UI handlers.
- **CLI:** help/version golden output, auto-start on `ECONNREFUSED`.

## Risks

- Loopback UI is weaker than the `0600` socket: mitigated by token, Host,
  Origin, CSRF and CSP (see Security).
- Freezing `/v1` too early: the contract fixes land before 1.0 and before
  external users depend on the API.
- Stale socket or pid after crash: unlink on failed dial, respawn.
- OAuth tasks can't survive a daemon restart in v1 (documented).
- SQLite locking: daemon-only writes.
- Two listeners double the attack surface: JSON on TCP is opt-in only.

## Changes from revision 1 (PR #169)

- Scope now includes the HTTP API as a public, versioned contract and the web
  UI (#172), with v1.0.0 gated on both.
- New Security section for the loopback listener (revision 1 only covered the
  socket).
- API table updated to what #170 built (`/v1/status`, delete options,
  filters from #171) plus contract fixes: camelCase `Message`, coded errors,
  validation, message detail, health check, OpenAPI spec.
- CLI: `--foreground` instead of `--detach`, fetch filters, new `coyote ui`.
- Tests switch from Godog to plain Go (#167) and add integration (#165),
  contract and UI tests.
- Phases restructured: 1 Daemon + CLI, 2 API contract, 3 UI, 4 Release.
  Revision 1's "Phase 2" items moved to Later.
- Per-task error isolation marked done in #170.
