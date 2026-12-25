package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/decision"
	"github.com/ktrubilo9/tryout/internal/proxy/runtime"
)

func sendAndGetDecisions(t *testing.T, rt *runtime.Runtime, target string) []*decision.Decision {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Host = "APP.local:8080"
	req.Header.Set("X-Request-ID", "request-1")
	ProxyHandler(rt).ServeHTTP(httptest.NewRecorder(), req)
	return rt.Decisions.Recent(decision.Filter{Host: "app.local"}, 10)
}

func TestProxyHandlerRecordsDecisionsForRetry(t *testing.T) {
	const deadURL = "http://127.0.0.1:1"
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	cfg := forwardingTestConfig(
		&config.BackendConfig{Id: "dead", URL: deadURL, Weight: 1, Enabled: true},
		&config.BackendConfig{Id: "alive", URL: backend.URL, Weight: 1, Enabled: true},
		&config.BackendConfig{Id: "off", URL: "http://off", Weight: 1, Enabled: false},
	)
	cfg.VirtualHosts[0].PathRoutes = []config.PathRoute{{Path: "/api"}}
	rt := newTestRuntime(t, cfg)
	preferOtherBackends(rt, backend.URL)

	got := sendAndGetDecisions(t, rt, "/api/users?token=secret")
	if len(got) != 2 {
		t.Fatalf("recorded %d decisions, want one per attempt", len(got))
	}
	retry, first := got[0], got[1]

	if first.Attempt != 1 || first.BackendID != "dead" || first.Outcome != decision.Failed || first.StatusCode != 0 {
		t.Errorf("first attempt = %+v", first)
	}
	if len(first.Candidates) != 2 || len(first.Excluded) != 1 || first.Excluded[0] != (decision.Excluded{BackendID: "off", Reason: decision.Disabled}) {
		t.Errorf("first attempt considered %+v and excluded %+v", first.Candidates, first.Excluded)
	}
	if retry.Attempt != 2 || retry.BackendID != "alive" || retry.Outcome != decision.Responded || retry.StatusCode != http.StatusTeapot {
		t.Errorf("retry = %+v", retry)
	}
	if len(retry.Excluded) != 2 || retry.Excluded[1] != (decision.Excluded{BackendID: "dead", Reason: decision.AlreadyTried}) {
		t.Errorf("retry excluded %+v", retry.Excluded)
	}
	for _, d := range got {
		if d.RequestID != "request-1" || d.Host != "app.local" || d.Route != "/api" || d.Strategy != "least-connections" {
			t.Errorf("decision describes the wrong request: %+v", d)
		}
	}
}

func TestProxyHandlerRecordsWhyNoBackendWasAvailable(t *testing.T) {
	rt := newTestRuntime(t, forwardingTestConfig(&config.BackendConfig{Id: "sick", URL: "http://sick", Weight: 1, Enabled: true}))
	status, _ := rt.State().BackendStatus("sick")
	status.Reset()

	got := sendAndGetDecisions(t, rt, "/")
	if len(got) != 1 || got[0].Outcome != decision.NoBackend || got[0].BackendID != "" {
		t.Fatalf("decisions = %+v, want one without a backend", got)
	}
	if want := (decision.Excluded{BackendID: "sick", Reason: decision.Unhealthy}); len(got[0].Excluded) != 1 || got[0].Excluded[0] != want {
		t.Errorf("excluded = %+v, want %+v", got[0].Excluded, want)
	}
}
