# Coyote

Coyote is a RabbitMQ message sink. Creates an interceptor queue for the given exchange routing key pairs and captures messages.

Features:

- Basic and OAuth2.0 authentication
- Background daemon + CLI (docker-like): `consume` auto-starts the daemon
- Manage multiple consume tasks: `list`, `stop`, `pause`, `resume`, `rm`
- Fetch stored messages and inspect task logs through the daemon
- Store captured messages into SQLite database
- Capture messages from multiple exchanges and routing keys
- Create ephemeral or persistent queues

## Install

```shell
brew install ghokun/tap/coyote
```

## Usage

```shell
coyote consume --url amqps://user@myurl --exchange myexchange=# --store events.sqlite
coyote list
coyote logs <task-id> --tail 100
coyote fetch <task-id> --limit 100
coyote fetch <task-id> --exchange orders --body shipped
```

```shell
NAME:
   coyote - Coyote is a RabbitMQ message sink.

USAGE:
   coyote [global options] [command [command options]]

VERSION:
   development

DESCRIPTION:
   Coyote is a RabbitMQ message sink.

   Creates an interceptor queue for the given exchange/routing-key pairs and
   captures messages. The same binary acts as CLI and background daemon:
   'consume' auto-starts the daemon when needed.

   Exchange binding formats:
    --exchange myexchange=#                          # All messages in single exchange
    --exchange myexchange1=mykey1                    # Messages with routing key in a single exchange
    --exchange myexchange1=mykey1,myexchange1=mykey2 # Messages with routing keys in a single exchange
    --exchange myexchange1=#,myexchange2=#           # All messages in multiple exchanges
    --exchange myexchange1=mykey1,myexchange2=mykey2 # Messages with routing keys in multiple exchanges
    --exchange myexchange1=#,myexchange2=mykey2      # Messages with or without specific routing keys in multiple exchanges

COMMANDS:
   consume          Consume messages via the daemon (auto-starts it when needed).
   list, ps         List daemon tasks.
   start            Start a stopped or failed task.
   stop             Stop a running or paused task (keeps the queue).
   pause            Pause a running task (keeps the queue).
   resume           Resume a paused task.
   rm               Stop and remove a task.
   logs             Show a task's log.
   fetch, messages  Fetch stored messages of a task through the daemon.
   test             Run mock scenarios against a broker.
   help, h          Shows a list of commands or help for one command

GLOBAL OPTIONS:
   --url string                                           RabbitMQ url, must start with amqps:// or amqp://.
   --oauth                                                Use OAuth 2.0 for authentication.
   --redirect-url string                                  OIDC callback url for OAuth 2.0
   --insecure                                             Skips certificate verification.
   --exchange string=string [ --exchange string=string ]  Exchange & routing key combinations to listen messages. (default: myexchange=#)
   --queue string                                         Interceptor queue name. If provided, interceptor queue will not be auto deleted.
   --store string                                         SQLite filename to store events.
   --silent                                               Disables terminal print.
   --help, -h                                             show help
   --version, -v                                          print the version
```

## HTTP API

The daemon serves a versioned JSON API under `/v1`. The CLI is a thin client over it, and scripts can use it directly. The contract is [`api/openapi.yaml`](api/openapi.yaml); a test fails if a route and the spec disagree.

By default it is only reachable over the daemon's Unix socket (`~/.config/coyote/coyote.sock`, mode `0600`):

```shell
curl --unix-socket ~/.config/coyote/coyote.sock http://coyote/v1/tasks
curl --unix-socket ~/.config/coyote/coyote.sock \
  -H 'Content-Type: application/json' \
  -d '{"url":"amqps://user@host","password":"...","exchanges":{"orders":"#"},"store":"orders.sqlite"}' \
  http://coyote/v1/tasks
curl --unix-socket ~/.config/coyote/coyote.sock 'http://coyote/v1/tasks/<id>/messages?limit=10&body=shipped'
```

| Method | Path | Notes |
|---|---|---|
| `GET` | `/v1/status` | version, start time, task count, socket path, TCP address |
| `GET` | `/v1/healthz` | `204` liveness |
| `POST` | `/v1/tasks` | create and start a task |
| `GET` | `/v1/tasks` | `?status=running\|paused\|stopped\|failed` |
| `GET` | `/v1/tasks/{id}` | |
| `POST` | `/v1/tasks/{id}/start\|stop\|pause\|resume` | `409` on an illegal transition |
| `DELETE` | `/v1/tasks/{id}` | `?queue=keep\|delete&purge=true` |
| `GET` | `/v1/tasks/{id}/messages` | `limit` (default 100, max 1000), `offset`, and substring filters `exchange`, `routingKey`, `correlationId`, `replyTo`, `headers`, `body` |
| `GET` | `/v1/tasks/{id}/messages/{msgId}` | |
| `GET` | `/v1/tasks/{id}/logs` | `?tail=N` |
| `POST` | `/v1/shutdown` | `202`, drains tasks |

Conventions:

- JSON is camelCase everywhere.
- Errors look like `{"error": {"code": "task_not_found", "message": "..."}}`. Branch on `code` (`task_not_found`, `message_not_found`, `illegal_transition`, `invalid_argument`, `no_store`, `unauthorized`, `forbidden`, `internal`), not on the message.
- Bad `limit`, `offset` or `tail` values are `400`, not silently ignored.
- Request bodies are limited to 1 MiB and must be `application/json`.
- `/v1` only grows: new fields, endpoints and query parameters are additive, so clients must ignore unknown fields. Breaking changes will be `/v2`.

### TCP listener (opt-in)

```shell
coyote daemon start --api-addr 127.0.0.1:24124      # or COYOTE_API_ADDR=...
TOKEN=$(cat ~/.config/coyote/api.token)
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:24124/v1/tasks

COYOTE_HOST=127.0.0.1:24124 coyote list              # the CLI over TCP
```

Run `coyote daemon stop` first if a daemon is already running; the setting is read at daemon start.

## Security model

- **Unix socket (default).** Access is controlled by file permissions: the config directory is `0700` and the socket is `0600`, so only your user can talk to the daemon. Nothing listens on the network.
- **TCP listener (off by default).** A port on `127.0.0.1` is reachable by every local user and by any web page you visit, so loopback alone is not treated as safe. When enabled:
  - Every request except `/v1/healthz` needs `Authorization: Bearer <token>`. The token is random, regenerated on each daemon start, stored `0600` in `~/.config/coyote/api.token`, and never accepted in a URL or query string.
  - The `Host` header must be `127.0.0.1:PORT`, `localhost:PORT` or `[::1]:PORT`, which blocks DNS rebinding.
  - No CORS headers are sent and cookies are not used, so a web page cannot read responses or forge authenticated requests; creating a task also requires `Content-Type: application/json`.
  - A non-loopback address is refused unless you also pass `--api-allow-remote`, and the daemon logs a warning. The API is plain HTTP, so put TLS in front of it if you do this.
- **Secrets.** A password is sent once, in the request body, and held in the daemon's memory only. It is never written to disk and never returned by the API: task URLs are always redacted. After a daemon restart, running and paused tasks come back `failed` (the password is gone) and must be re-submitted with `consume`.

## Mock scenarios

Describe what should happen on the broker, and how to react, in a file:

```yaml
name: order-payment
rules:                          # optional: needs 'daemon start --allow-publish'
  - name: ask for payment
    when: { exchange: orders, routingKey: order.created }
    then:
      - publish:
          exchange: payments
          routingKey: payment.requested
          delay: 200ms
          body: '{"order": {{ .body.order }}}'
expect:
  - name: payment is confirmed
    match: { exchange: payments, routingKey: payment.confirmed }
    within: 5s
  - name: nothing is cancelled
    match: { exchange: orders, routingKey: order.cancelled }
    never: true
```

```shell
export COYOTE_AMQP_PASSWORD=...     # or put it in the URL, or be prompted
coyote test run order-payment.yaml --url amqp://user@localhost:5672/ -- ./run-my-tests.sh
```

The scenario is active while the command runs, plus `--settle` (2s). Without a command it runs for `--for` (10s). Exit codes: `0` passed, `1` an expectation failed, `2` there is no trustworthy result (bad file, unreachable broker, publishing disabled, lost connection, failed publish), `3` the command failed.

- **Matching:** `exchange` (exact, required), `routingKey` (topic `*` and `#`), `headers`, `body.contains`, `body.json` (the message has at least these fields).
- **Expectations:** `atLeast` (default 1), `exactly`, or `never`; `within` counts from the start.
- **Templates** can use `.body`, `.exchange`, `.routingKey`, `.headers`, `.correlationId`, `.replyTo` and the `json` function. Reply to a request with `exchange: ""` and `routingKey: "{{.replyTo}}"`.
- Coyote taps exchanges with its own queue, so real consumers still receive everything. The exchanges must already exist. For direct exchanges give a `routingKey`.
- Rules write to your broker. Don't point them at production.

## Development

```shell
go test ./...                       # unit, contract and security tests; no broker needed
```

Integration tests run against a real RabbitMQ that you provide (no container library is used):

```shell
docker run --rm -p 5672:5672 -p 15672:15672 rabbitmq:4-management
COYOTE_TEST_AMQP_URL=amqp://guest:guest@localhost:5672/ \
COYOTE_TEST_AMQP_MGMT_URL=http://localhost:15672 \
  go test -tags integration ./internal/integration/...
```

The tests skip when `COYOTE_TEST_AMQP_URL` is unset. `COYOTE_TEST_AMQP_MGMT_URL` is only needed by the reconnect test, which closes broker connections through the management API. CI runs them against a `rabbitmq:4-management` service container (`.github/workflows/integration.yml`).
