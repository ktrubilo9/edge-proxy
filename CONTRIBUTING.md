# Contributing

Edge Proxy is an early-stage project. Contributions, experiments, bug reports,
and documentation improvements are welcome.

## Before Writing Code

- For a small fix, open a pull request directly.
- For a larger feature or architectural change, open an issue first so the
  approach can be discussed.
- Report security vulnerabilities
  [privately on GitHub](https://github.com/ktrubilo9/edge-proxy/security/advisories/new),
  not in a public issue. Do not include real credentials or private traffic.

## Development

Create a local environment:

```bash
cp .env.example .env
docker compose up --build
```

Before opening a pull request, run:

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
```

To run the proxy outside Docker, use a configuration whose backend URLs are
reachable from the host:

```bash
ADMIN_GRPC_TOKEN=development-only \
  CONFIG_PATH=/path/to/config.json \
  go run ./cmd/reverse-proxy
```

This needs Go in the version given in `go.mod`, or newer. Use a copy of the
configuration, because changes made through the admin API are saved to it.

## Where Things Are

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
  ratelimit/        Token buckets for rate limiting
  trial/            Trials: client assignment, results and automatic stop
```

## Pull Requests

Keep pull requests focused on one change. Include:

- what problem the change solves;
- tests for new or changed behavior;
- documentation when configuration or APIs change;
- benchmark methodology when making performance claims; for load balancing, use
  the [benchmark](docs/benchmark.md).

Important project rules:

- configuration and mutable runtime state stay separate;
- runtime updates must remain atomic;
- forwarded headers are trusted only from configured proxies;
- secrets, tokens, request bodies, and full authentication claims must not be logged.

Not sure where to start? Look for issues marked `good first issue` or
`help wanted`, or comment on an issue that interests you.
