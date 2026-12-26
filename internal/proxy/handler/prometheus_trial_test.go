package handler

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/proxy/runtime"
	"github.com/ktrubilo9/tryout/internal/trial"
)

// trialMetrics returns the samples about trials, without comments.
func trialMetrics(t *testing.T, rt *runtime.Runtime) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	MetricsPrometheusHandler(rt).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics/prometheus", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var samples []string
	for line := range strings.Lines(rec.Body.String()) {
		if strings.HasPrefix(line, "reverse_proxy_trial_") {
			samples = append(samples, strings.TrimSpace(line))
		}
	}
	return samples
}

func TestPrometheusShowsBothSidesOfTrial(t *testing.T) {
	rt, run := newTrialProxy(t,
		startBackend(t, answering(200, "current")).URL,
		startBackend(t, answering(500, "broken")).URL,
	)
	for range 3 {
		sendAs(rt, clientOn(t, run, trial.Current), http.MethodGet, "/")
	}
	for range 2 {
		sendAs(rt, clientOn(t, run, trial.Trial), http.MethodGet, "/")
	}

	want := []string{
		`reverse_proxy_trial_errors_total{kind="broken_off",side="current"} 0`,
		`reverse_proxy_trial_errors_total{kind="broken_off",side="trial"} 0`,
		`reverse_proxy_trial_errors_total{kind="failed",side="current"} 0`,
		`reverse_proxy_trial_errors_total{kind="failed",side="trial"} 0`,
		`reverse_proxy_trial_errors_total{kind="no_backend",side="current"} 0`,
		`reverse_proxy_trial_errors_total{kind="no_backend",side="trial"} 0`,
		`reverse_proxy_trial_errors_total{kind="server_error",side="current"} 0`,
		`reverse_proxy_trial_errors_total{kind="server_error",side="trial"} 2`,
		`reverse_proxy_trial_errors_total{kind="timed_out",side="current"} 0`,
		`reverse_proxy_trial_errors_total{kind="timed_out",side="trial"} 0`,
		`reverse_proxy_trial_requests_total{side="current"} 3`,
		`reverse_proxy_trial_requests_total{side="trial"} 2`,
		`reverse_proxy_trial_running 1`,
	}
	if got := trialMetrics(t, rt); !slices.Equal(got, want) {
		t.Errorf("running trial:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The results stay, but the trial is no longer running.
	if err := rt.StopTrial(run.ID); err != nil {
		t.Fatal(err)
	}
	want[len(want)-1] = `reverse_proxy_trial_running 0`
	if got := trialMetrics(t, rt); !slices.Equal(got, want) {
		t.Errorf("stopped trial:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestPrometheusWithoutTrial(t *testing.T) {
	rt := newTestRuntime(t, forwardingTestConfig(
		&config.BackendConfig{Id: "current", URL: "http://127.0.0.1:1", Weight: 1, Enabled: true},
	))
	if got := trialMetrics(t, rt); !slices.Equal(got, []string{"reverse_proxy_trial_running 0"}) {
		t.Errorf("samples = %q", got)
	}
}
