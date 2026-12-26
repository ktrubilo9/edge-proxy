package handler

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/ktrubilo9/tryout/internal/config"
)

// Paths and queries can contain secrets, such as password reset tokens.
func TestLogsNameRouteButNotRequestPath(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	var output bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))

	sendRequestsWithSecrets(t)

	logs := output.String()
	for _, entry := range []string{
		`level=INFO msg="HTTP request" `,
		`level=WARN msg="Retrying request on alternate backend" `,
		`level=ERROR msg="HTTP request failed" `,
		`level=WARN msg="HTTP request failed" `,
		`level=ERROR msg="Backend response ended early after headers were sent" `,
	} {
		if !strings.Contains(logs, entry) {
			t.Errorf("no log entry %s, so this test does not cover it", entry)
		}
	}
	if !strings.Contains(logs, "path_route=/account") {
		t.Error("the logs do not name the configured route")
	}
	for line := range strings.Lines(logs) {
		if strings.Contains(line, "secret") {
			t.Errorf("log entry contains part of the request URL: %s", line)
		}
	}
}

func sendRequestsWithSecrets(t *testing.T) {
	working := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Break") != "" {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "partial")
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	const deadURL = "http://127.0.0.1:1"
	cfg := forwardingTestConfig(
		&config.BackendConfig{Id: "dead", URL: deadURL, Weight: 1, Enabled: true},
		&config.BackendConfig{Id: "working", URL: working.URL, Weight: 1, Enabled: true},
	)
	cfg.HealthCheck.Passive.Enabled = false // keep the dead backend in use
	cfg.VirtualHosts[0].PathRoutes = []config.PathRoute{{Path: "/account"}}
	rt := newTestRuntime(t, cfg)
	proxy := startProxy(t, rt)

	send := func(method, host string, header http.Header) {
		req, err := http.NewRequest(method, proxy.URL+"/account/reset/secret-path?token=secret-query", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		if header != nil {
			req.Header = header
		}
		resp, err := proxy.Client().Do(req)
		if err != nil {
			return // expected if the proxy cuts off a broken response
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	preferOtherBackends(rt, working.URL)
	send(http.MethodGet, "app.local", nil)     // retried, then answered
	send(http.MethodPost, "app.local", nil)    // cannot be retried, so it fails
	send(http.MethodGet, "unknown.local", nil) // rejected
	send(http.MethodGet, "app.local", http.Header{"X-Break": {"1"}})

	// Entries are written after the response, so wait until all requests are done.
	proxy.Close()
}
