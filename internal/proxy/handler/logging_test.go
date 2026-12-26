package handler

import (
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/logger"
)

const logTestChild = "TRYOUT_LOG_TEST_CHILD"

// Paths and queries can contain secrets, such as password reset tokens. The logger
// is global and can be set up only once, so the requests run in a process of their
// own that logs to its standard output.
func TestLogsNameRouteButNotRequestPath(t *testing.T) {
	if os.Getenv(logTestChild) != "" {
		sendRequestsWithSecrets(t)
		return
	}

	child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	child.Env = append(os.Environ(), logTestChild+"=1")
	output, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("child process: %v\n%s", err, output)
	}

	logs := string(output)
	for _, message := range []string{
		"HTTP request",
		"Retrying request on alternate backend",
		"Proxy request failed with 5xx",
		"Proxy request failed with 4xx",
		"Backend response ended early",
	} {
		if !strings.Contains(logs, message) {
			t.Errorf("no log entry %q, so this test does not cover it", message)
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
	if err := logger.Init(&config.LoggingConfig{Enabled: true, Level: "debug"}); err != nil {
		t.Fatal(err)
	}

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
}
