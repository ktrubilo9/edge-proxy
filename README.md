# Edge Proxy

[![CI](https://github.com/ktrubilo9/edge-proxy/actions/workflows/ci.yml/badge.svg)](https://github.com/ktrubilo9/edge-proxy/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Project status: pre-alpha](https://img.shields.io/badge/status-pre--alpha-orange.svg)](#project-status)

Edge Proxy is a runtime-configurable reverse proxy and edge gateway written in
Go. It routes HTTP traffic by host and path, tracks backend health, applies
per-virtual-host rate limiting, exposes Prometheus metrics, and accepts
authenticated runtime configuration updates. It is developed as an open-source
learning project for exploring HTTP proxy internals and edge infrastructure.

## What Edge Proxy Does Today

At runtime, Edge Proxy:

- accepts HTTP requests on the public proxy port;
- selects a virtual host by the request `Host` header;
- selects optional path routes using longest-match precedence;
- can strip a matched path prefix before forwarding upstream;
- forwards only to enabled backends that are currently marked active;
- supports `least-connections`, `random-two`, and experimental `adaptive` load balancing;
- retries retryable requests once on an alternate backend;
- tests other backends on a share of real clients before you keep them;
- runs active backend health checks and exposes backend status;
- resolves client IPs using forwarding headers only from trusted proxy CIDRs;
- applies per-virtual-host rate limiting through reusable security policies;
- publishes validated configuration snapshots atomically;
- persists runtime configuration changes to the configured JSON file;
- exposes a token-protected admin HTTP API backed by token-protected gRPC;
- exports operational metrics for Prometheus;
- includes a Docker Compose stack with two mock backends, Prometheus, and
  Grafana.

Requests always use one complete runtime snapshot. During a configuration
update, a request either sees the previous valid snapshot or the next valid
snapshot; it does not observe a partially applied update.

## Architecture

```mermaid
flowchart LR
    Client["Client"] --> Proxy["Reverse proxy"]
    Admin["Admin HTTP API"] --> GRPC["Authenticated gRPC control plane"]
    GRPC --> Runtime["Atomic runtime state"]
    Runtime --> Proxy
    Proxy --> LB["Load balancer"]
    LB --> A["Backend A"]
    LB --> B["Backend B"]
    Health["Health checker"] --> A
    Health --> B
    Proxy --> Metrics["Prometheus metrics"]
    Metrics --> Grafana["Grafana"]
```

```text
cmd/
  admin-api/        HTTP API for runtime configuration
  mock-backend/     Demo backend used by Docker Compose
  reverse-proxy/    Main proxy process

internal/
  admin/            HTTP handlers and gRPC control plane
  api/              Protocol Buffers definition and generated Go code
  config/           Loading, validation, persistence, and snapshots
  decision/         Recent routing decisions and their reasons
  health/           Backend health checking
  lb/               Load-balancing strategies
  metrics/          Runtime and Prometheus metrics
  middleware/       Request middleware and client IP resolution
  proxy/            Proxy runtime, orchestration, and handlers
```

## Quick Start

Requirements:

- Go 1.25.2 or newer, matching `go.mod`;
- Docker and Docker Compose for the complete local stack.

Create a local environment file:

```bash
cp .env.example .env
```

Replace the example secrets in `.env`, then start the stack:

```bash
docker compose up --build
```

The stack exposes:

| Service | Address |
| --- | --- |
| Reverse proxy | `http://localhost:8080` |
| Admin API | `http://localhost:8081` |
| Prometheus | `http://localhost:9090` |
| Grafana | `http://localhost:3000` |

Send a request through the configured virtual host:

```bash
curl -H "Host: app.example.local" http://localhost:8080/
```

Health checks start immediately. A backend becomes available after it reaches
the configured healthy threshold.

## Configuration

The default configuration is stored in `configs/config.json`. Additional
examples are available in `configs/examples/`.

Proxy configuration uses concrete, non-secret values. In Docker Compose,
backend URLs can use service names from the shared Docker network:

```json
{
  "id": "backend-1",
  "url": "http://backend-a:3000",
  "weight": 1,
  "enabled": true
}
```

Use a separate configuration file for each environment when backend addresses
or routing rules differ. When running the binary directly, `CONFIG_PATH`
selects the file loaded by the proxy. Runtime changes made through the Admin API
are persisted as concrete values to that file.

Check a file without starting the proxy or changing the file:

```bash
reverse-proxy -check-config configs/config.json
```

Exit 0 prints `configuration is valid`. A missing file, broken JSON, or invalid
settings are printed together and the command exits 1. A mistake that only
exists because an earlier one failed, such as every route naming a backend id
that was rejected, is not repeated.
The containers run as user 10001, not as root. To use your own configuration in a
container, mount a directory at `/config` and set `CONFIG_PATH` to a file in it,
such as `/config/config.json`. Mount the directory, not only the file, because
saving replaces the file. User 10001 must be able to write to the directory; on
Linux, run `sudo chown -R 10001:10001` on it.

Environment variables remain available for secrets and process-level startup
settings. They are not expanded inside the JSON configuration. The local
`.env` file is used by Docker Compose for values such as admin tokens and the
Grafana password, `.env.example` documents settings intended to be customized
for the local stack.

Important fields:

| Field | Purpose |
| --- | --- |
| `server.proxy_port` | Public proxy HTTP port |
| `server.admin_grpc_port` | Persisted admin gRPC port setting; the listener currently uses `ADMIN_GRPC_ADDR` |
| `load_balancing.strategy` | Load-balancing strategy: `least-connections` (fewest active connections relative to `weight`), `random-two` (two backends drawn in proportion to `weight`, then the one with fewer active connections), or experimental `adaptive` |
| `backends` | Upstream backend definitions with stable `id` values |
| `virtual_hosts` | Host-based routing policies using `backend_ids` |
| `path_routes` | Optional path-specific backend selection |
| `health_check` | Active and passive checks, scheduling, thresholds, concurrency, recovery backoff, and transport limits |
| `timeouts` | Outbound HTTP transport timeouts. `response_timeout_ms` limits each wait for the backend (for headers, then for each part of the body), not the whole response |
| `logging` | Log level and asynchronous logging settings |
| `security.policies` | Reusable security policies referenced by `security_policy_id` |

Unknown settings are an error, so that a misspelled or renamed one cannot be
replaced by its default without notice.

### Rate limiting

A policy allows each client IP `rate_per_ip` requests per `window_sec`. `burst`
is how many of them may arrive at once; used requests are earned back evenly over
the window. For example, 60 requests per 60 seconds with a burst of 10 allows 10
immediate requests and then one per second.

Policy changes apply to the next request and start clients with a full burst.
Changes to other parts of the configuration do not reset their limits.

A blocked request gets `429 Too Many Requests` with a `Retry-After` header. It
gives the whole number of seconds, at least 1, until the next request will be
allowed, rounded up so that a client which waits that long is allowed.

### Backend health

When active health checking is enabled, every configured backend is checked
immediately at startup and then according to `schedule.interval_ms` with
optional `schedule.jitter_ms`. Checks run in a bounded worker pool. Duplicate
checks for the same backend are coalesced, and work that does not fit in the
queue is retried during the next scheduling cycle.

`thresholds.healthy` and `thresholds.unhealthy` define how many consecutive
results are required to change backend state. Recovery backoff reduces probe
frequency for unhealthy backends and is capped by `recovery.backoff.max_ms`.

When passive checking is enabled, upstream connection errors and HTTP 5xx
responses count as failures, while responses below 500 count as successes.
Requests abandoned by the client are ignored.
Passive observations use the same thresholds as active probes. If health
checking is disabled, enabled backends are considered available immediately.

Runtime changes made through the admin API are persisted to the configured JSON
file. Mount its directory as a volume when configuration must survive container
replacement.

Virtual hosts match the `Host` header without regard to letter case, the port or a
final dot. Domains that differ only in these ways count as duplicates.

Path routes are matched as exact paths or slash-delimited subtrees. For example,
`/api` matches `/api` and `/api/users`, but not `/apix`. Routes other than `/`
must not end with a trailing slash, and duplicate route paths on the same
virtual host are rejected. When multiple routes
match, the longest route wins. `strip_prefix` is applied only after a route has
matched.

## Admin API

Authentication is enabled by default. Configure separate HTTP and gRPC tokens:

```dotenv
ADMIN_AUTH_ENABLED=true
ADMIN_API_TOKEN=replace-with-a-random-value
ADMIN_GRPC_TOKEN=replace-with-another-random-value
```

Set `ADMIN_AUTH_ENABLED=false` only in an isolated local environment. The gRPC
token is always required, and the unencrypted gRPC transport must remain on a
trusted private network.

Main routes:

```text
GET|POST             /api/backend
GET|PUT|DELETE       /api/backend/{id}
GET|POST             /api/vhost
GET|PUT|DELETE       /api/vhost/{domain}
GET|PUT              /api/vhost/{domain}/security
GET                  /api/security/policies
PUT                  /api/security/policies/{id}
GET|PUT              /api/config/server
GET|PUT              /api/config/lb
GET                  /api/decisions
GET|POST             /api/trial
POST                 /api/trial/{id}/keep
POST                 /api/trial/{id}/stop
```

`GET /api/decisions` shows why the proxy chose a backend for recent requests: the
readings of every candidate, its chance of being chosen, and which backends were
left out and why. Filter with `host`, `backend` and `limit`. The last 1000
decisions are kept in memory. They contain the matched route, never the request
path or query.

### Trying a change on real traffic

A trial sends a share of a route's clients to other backends and compares both
sides. Start one for the backends of a host, or name a path route with `path`:

```bash
curl http://localhost:8081/api/trial \
  -H "Authorization: Bearer $ADMIN_API_TOKEN" \
  -d '{"domain": "app.example.com", "backend_ids": ["app-v2"], "share_percent": 5, "duration_minutes": 60}'
```

The client address decides the side, so every client stays on one side. If a
trial backend is not available or fails a request that can be retried, the
current backends step in, but the error still counts for the trial.

Read the results with `GET /api/trial`. For each side it shows requests, clients,
errors by kind, status classes, latency percentiles and requests per backend.
`error_rate_difference` is how much higher the trial's error rate is, with a 95%
interval:

- If `low` is above 0, the trial fails more often than the current backends.
- If the interval contains 0, no difference was found yet. That is no proof that
  there is none: a few hundred requests can hide one. Wait for more.
- The interval takes into account that requests of one client are related: 2,000
  requests from 20 clients carry less information than 2,000 from 2,000 clients,
  and the interval is wider.
- A backend that answers 404 to everything has no errors. Compare the
  `status_classes` of both sides as well.

Then keep the trial with `POST /api/trial/{id}/keep`, which saves its backends
as the route's backends, or end it with `POST /api/trial/{id}/stop`. A trial that
was not decided ends after its duration and can still be kept afterwards.

A trial that clearly fails more often ends by itself, and all clients go back to
the current backends. The limit is 5 percentage points more errors, or what you
set as `max_error_increase`; 100 turns this off. A version that fails every request
is stopped after about 20 trial requests, if they came from at least 10 clients.
Smaller differences take longer, and so does a version that first works and then
breaks. Keep the share small.

Only one trial runs at a time, and it lives in memory: a restart ends it. It ends
by itself if a configuration change affects what it compares, or if it gets far
more than its share, which happens when many users share one address. The
[design](docs/design/trials.md) explains the details. Decisions in
`GET /api/decisions` show the trial and side of each request.

API documentation:

- [OpenAPI 3.1 specification](docs/openapi.yaml)
- [Admin API guide](docs/api-reference.md)
- [Browsable API reference](https://ktrubilo9.github.io/edge-proxy/api/)

The browsable reference is generated from the checked-in specification and
published through this repository's GitHub Pages workflow.

Example:

```bash
curl http://localhost:8081/api/backend \
  -H "Authorization: Bearer $ADMIN_API_TOKEN"
```

## Observability

Prometheus scrapes the internal operational endpoint:

```text
http://reverse-proxy:9091/metrics/prometheus
```

`reverse_proxy_request_duration_seconds` covers a whole request, up to the last
byte sent to the client. `reverse_proxy_backend_latency_ewma` is in milliseconds
and ends when the response headers of the backend arrive.

The public proxy port exposes only a minimal `/health` response. Detailed
operational endpoints are kept on the internal `OPS_ADDR`.

When another proxy is placed in front of Edge Proxy, configure
`TRUSTED_PROXY_CIDRS` with only its network ranges. Forwarded client IP headers
from other peers are ignored.

## Development

Run the complete quality suite:

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
```

Run the proxy outside Docker with a configuration whose backend URLs are
reachable from the host:

```bash
ADMIN_GRPC_TOKEN=development-only \
  CONFIG_PATH=/path/to/config.json \
  go run ./cmd/reverse-proxy
```

To compare the load-balancing strategies under load, see the
[benchmark guide](docs/benchmark.md).

## Project Status

Edge Proxy is an early preview under active development. Configuration formats and
APIs may change before the first stable release. The
[changelog](CHANGELOG.md) lists what changed and how to upgrade.

The project originated from an engineering thesis. The current repository is a
substantial refactor with a consolidated Go module, immutable configuration
snapshots, atomic runtime publication, a backend state registry, and an
authenticated control plane.

### Roadmap

The goal is a proxy that tests its own routing changes on real traffic before
committing to them.

| Version | Goal |
| --- | --- |
| 0.1 | Forward requests reliably and explain every routing decision |
| 0.2 | Try a routing change on a small share of real traffic |
| 0.3 | Keep or undo the change automatically, based on its results |
| 0.4 | Show that this works, with published benchmarks and failure tests |

Feature parity with established proxies is not a goal. Progress is tracked in the
[milestones](https://github.com/ktrubilo9/edge-proxy/milestones).

## Current Limitations

- Admin gRPC authentication uses bearer tokens, but the transport is plaintext.
  Keep it on a trusted private network.
- The public proxy listener serves plain HTTP; TLS termination is not
  implemented yet.
- Updating `server.proxy_port` persists the new value, but does not restart the
  listener. `server.admin_grpc_port` does not currently configure the live
  listener, which is controlled by `ADMIN_GRPC_ADDR`.
- Newly added or freshly started backends may return 503 until health checks
  mark them active.
- The adaptive load balancer is implemented but still experimental. It spreads
  connections less evenly than `least-connections`, even between equal backends.
- HTTP upgrades and request trailers are not yet supported.
- Request size, URL length, and header limits are not yet configurable per
  virtual host.

## Contributing and Security

- Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.
- Use [GitHub Issues](https://github.com/ktrubilo9/edge-proxy/issues) for bugs
  and feature proposals.
- Report vulnerabilities according to [SECURITY.md](SECURITY.md), not through a
  public issue.

## License

Edge Proxy is available under the [MIT License](LICENSE).
