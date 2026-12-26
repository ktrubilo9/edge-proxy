# Configuration

The default configuration is `configs/config.json`. There are more examples in
`configs/examples/`.

When running the binary directly, `CONFIG_PATH` selects the file loaded by the
proxy. Use a separate file for each environment when backend addresses or routing
rules differ.

Changes made through the admin API are saved to the same file.

## Checking a file

Check a file without starting the proxy or changing the file:

```bash
reverse-proxy -check-config configs/config.json
```

It prints `configuration is valid` and exits with 0, or prints all problems
together and exits with 1. A mistake that only exists because an earlier one
failed, such as every route naming a backend ID that was rejected, is not
repeated.

Unknown settings are an error, so that a misspelled or renamed one cannot be
replaced by its default without notice.

## Fields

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
| `logging` | `enabled`, and `level`: `debug`, `info`, `warn` or `error`. Requests are logged with the matching `path_routes` entry, never with their real path or query, as those can contain secrets |
| `security.policies` | Reusable security policies referenced by `security_policy_id` |

The file uses concrete, non-secret values. In Docker Compose, backend URLs can use
service names from the shared Docker network:

```json
{
  "id": "backend-1",
  "url": "http://backend-a:3000",
  "weight": 1,
  "enabled": true
}
```

## Environment variables

Secrets and process-level settings come from the environment. They are not
expanded inside the JSON file. Docker Compose reads them from `.env`, and
`.env.example` documents the ones you may want to change for the local stack.

The admin API and its gRPC connection to the proxy use separate tokens:

```dotenv
ADMIN_AUTH_ENABLED=true
ADMIN_API_TOKEN=replace-with-a-random-value
ADMIN_GRPC_TOKEN=replace-with-another-random-value
```

Set `ADMIN_AUTH_ENABLED=false` only in an isolated local environment. The gRPC
token is always required, and the unencrypted gRPC transport must remain on a
trusted private network.

### Behind another proxy

When another proxy is placed in front of Tryout, set `TRUSTED_PROXY_CIDRS` to
only its network ranges. Forwarded client IP headers from other peers are ignored.
Without this setting, all users look like one client to rate limiting and trials.

## Containers

The containers run as user 10001, not as root. To use your own configuration in a
container, mount a directory at `/config` and set `CONFIG_PATH` to a file in it,
such as `/config/config.json`. Mount the directory, not only the file, because
saving replaces the file. User 10001 must be able to write to the directory; on
Linux, run `sudo chown -R 10001:10001` on it.

Without such a mount, changes made through the admin API are lost when the
container is replaced.

## Routing

Virtual hosts match the `Host` header without regard to letter case, the port or a
final dot. Domains that differ only in these ways count as duplicates.

Path routes are matched as exact paths or slash-delimited subtrees. For example,
`/api` matches `/api` and `/api/users`, but not `/apix`. When multiple routes
match, the longest route wins. `strip_prefix` is applied only after a route has
matched.

Routes other than `/` must not end with a trailing slash, and duplicate route
paths on the same virtual host are rejected.

## Rate limiting

A policy allows each client IP `rate_per_ip` requests per `window_sec`. `burst`
is how many of them may arrive at once; used requests are earned back evenly over
the window. For example, 60 requests per 60 seconds with a burst of 10 allows 10
immediate requests and then one per second.

Policy changes apply to the next request and start clients with a full burst.
Changes to other parts of the configuration do not reset their limits.

`DELETE /api/security/policies/{id}` removes a policy that no virtual host uses.
Assign another policy to its virtual hosts first. The `default` policy always
exists and cannot be removed.

A blocked request gets `429 Too Many Requests` with a `Retry-After` header. It
gives the whole number of seconds, at least 1, until the next request will be
allowed, rounded up so that a client which waits that long is allowed.

## Backend health

When active health checking is enabled, every enabled backend is checked
immediately at startup and then according to `schedule.interval_ms` with
optional `schedule.jitter_ms`. Checks run in a bounded worker pool. Duplicate
checks for the same backend are coalesced, and work that does not fit in the
queue is retried during the next scheduling cycle.

`thresholds.healthy` and `thresholds.unhealthy` define how many consecutive
results are required to change backend state. Recovery backoff reduces probe
frequency for unhealthy backends and is capped by `recovery.backoff.max_ms`.

When passive checking is enabled, upstream connection errors and HTTP 5xx
responses count as failures, while responses below 500 count as successes.
Requests abandoned by the client are ignored. Passive observations use the same
thresholds as active probes.

If health checking is disabled, enabled backends are considered available
immediately.

## Metrics

Prometheus scrapes the internal operational endpoint:

```text
http://reverse-proxy:9091/metrics/prometheus
```

`reverse_proxy_request_duration_seconds` covers a whole request, up to the last
byte sent to the client. `reverse_proxy_backend_latency_ewma` is in milliseconds
and ends when the response headers of the backend arrive.

Three metrics compare the two sides of a trial, `current` and `trial`:

| Metric | Labels | Meaning |
| --- | --- | --- |
| `reverse_proxy_trial_running` | none | 1 while a trial is running, otherwise 0 |
| `reverse_proxy_trial_requests_total` | `side` | Requests, without those given up by the client |
| `reverse_proxy_trial_errors_total` | `side`, `kind` | Failed requests. `kind` is `server_error`, `timed_out`, `failed`, `broken_off` or `no_backend` |

The counters start at zero with every trial and keep their last values when it
ends. Without a trial since the start of the proxy, only
`reverse_proxy_trial_running` exists. This query gives the error rate of both
sides since the start of the running trial:

```promql
sum by (side) (reverse_proxy_trial_errors_total)
  / sum by (side) (reverse_proxy_trial_requests_total)
  and on () (reverse_proxy_trial_running == 1)
```

The public proxy port exposes only a minimal `/health` response. Detailed
operational endpoints are kept on the internal `OPS_ADDR`.
