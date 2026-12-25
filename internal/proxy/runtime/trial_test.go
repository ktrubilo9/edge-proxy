package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/trial"
)

// newTrialTestRuntime serves app.local with v1 and its route /api with api-v1.
// The route /inherit has no backends of its own.
func newTrialTestRuntime(t *testing.T) (*Runtime, string) {
	t.Helper()
	cfg := &config.FullConfig{
		LoadBalancer: config.LoadBalancingConfig{Strategy: "least-connections"},
		Timeouts:     defaultRuntimeTestTimeouts(),
		VirtualHosts: []config.VirtualHost{
			{Domain: "App.local", BackendIDs: []string{"v1"}, PathRoutes: []config.PathRoute{
				{Path: "/api", BackendIDs: []string{"api-v1"}},
				{Path: "/inherit"},
			}},
			{Domain: "other.local", BackendIDs: []string{"other"}},
		},
	}
	for _, id := range []string{"v1", "v2", "api-v1", "other", "off"} {
		cfg.Backends = append(cfg.Backends, &config.BackendConfig{Id: id, URL: "http://" + id, Weight: 1, Enabled: id != "off"})
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.SaveConfig(path, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	// Health checks are off, so every enabled backend is healthy.
	rt, err := NewRuntime(path)
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	return rt, path
}

func validTrialRequest() TrialRequest {
	return TrialRequest{Domain: "app.local", BackendIDs: []string{"v2"}, SharePercent: 5, Duration: time.Hour}
}

func mustStartTrial(t *testing.T, rt *Runtime, req TrialRequest) *trial.Run {
	t.Helper()
	run, err := rt.StartTrial(req)
	if err != nil {
		t.Fatalf("start trial: %v", err)
	}
	return run
}

func TestStartTrialRejectsUnsuitableRequests(t *testing.T) {
	rt, _ := newTrialTestRuntime(t)
	tests := map[string]struct {
		change    func(*TrialRequest)
		wantError string
	}{
		"unknown host":     {func(r *TrialRequest) { r.Domain = "nope.local" }, "virtual host does not exist in config: "},
		"unknown route":    {func(r *TrialRequest) { r.Path = "/nope" }, "path route not found"},
		"inheriting route": {func(r *TrialRequest) { r.Path = "/inherit" }, "without a path"},
		"unknown backend":  {func(r *TrialRequest) { r.BackendIDs = []string{"nope"} }, "backend does not exist in config: "},
		"disabled backend": {func(r *TrialRequest) { r.BackendIDs = []string{"off"} }, "disabled"},
		"current backend":  {func(r *TrialRequest) { r.BackendIDs = []string{"v1"} }, "same as the current"},
		"invalid share":    {func(r *TrialRequest) { r.SharePercent = 90 }, "share"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			req := validTrialRequest()
			tt.change(&req)
			if _, err := rt.StartTrial(req); err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Errorf("error = %v, want it to contain %q", err, tt.wantError)
			}
			if rt.State().Trial != nil {
				t.Fatal("rejected trial was published")
			}
		})
	}
}

func TestStartTrialNeedsHealthyBackend(t *testing.T) {
	rt, _ := newTrialTestRuntime(t)
	status, _ := rt.State().BackendStatus("v2")
	status.Reset()
	if _, err := rt.StartTrial(validTrialRequest()); !errors.Is(err, errNoHealthyTrialBackend) {
		t.Errorf("error = %v, want %v", err, errNoHealthyTrialBackend)
	}
}

func TestOnlyOneTrialRunsAtATime(t *testing.T) {
	rt, _ := newTrialTestRuntime(t)
	first := mustStartTrial(t, rt, validTrialRequest())
	if _, err := rt.StartTrial(validTrialRequest()); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second trial: error = %v, want already exists", err)
	}
	if err := rt.StopTrial("wrong"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("stop unknown trial: error = %v", err)
	}
	if err := rt.StopTrial(first.ID); err != nil {
		t.Fatalf("stop trial: %v", err)
	}
	if rt.State().ActiveTrial(time.Now()) != nil || rt.State().Trial != first {
		t.Error("a stopped trial must stay readable without being active")
	}
	if err := rt.KeepTrial(first.ID); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("keep stopped trial: error = %v", err)
	}
	mustStartTrial(t, rt, validTrialRequest())
}

func TestKeepTrialSavesBackendsOfTestedRoute(t *testing.T) {
	for _, path := range []string{"", "/api"} {
		t.Run("path "+path, func(t *testing.T) {
			rt, configPath := newTrialTestRuntime(t)
			req := validTrialRequest()
			req.Path = path
			run := mustStartTrial(t, rt, req)
			if err := rt.KeepTrial(run.ID); err != nil {
				t.Fatalf("keep trial: %v", err)
			}

			saved, err := config.LoadConfig(configPath)
			if err != nil {
				t.Fatalf("load saved config: %v", err)
			}
			wantHost, wantRoute := []string{"v2"}, []string{"api-v1"}
			if path == "/api" {
				wantHost, wantRoute = []string{"v1"}, []string{"v2"}
			}
			for name, vhost := range map[string]config.VirtualHost{"published": *rt.State().Snapshot.VirtualHostForHost("app.local"), "saved": saved.VirtualHosts[0]} {
				if !slices.Equal(vhost.BackendIDs, wantHost) || !slices.Equal(vhost.PathRoutes[0].BackendIDs, wantRoute) {
					t.Errorf("%s backends = %v and %v, want %v and %v", name, vhost.BackendIDs, vhost.PathRoutes[0].BackendIDs, wantHost, wantRoute)
				}
			}
			if end := run.Ended(time.Now()); end == nil || end.Reason != trial.Kept {
				t.Errorf("end = %+v, want kept", end)
			}
			if err := rt.KeepTrial(run.ID); err == nil {
				t.Error("trial was kept twice")
			}
		})
	}
}

func TestKeepTrialThatCannotBeSavedChangesNothing(t *testing.T) {
	rt, configPath := newTrialTestRuntime(t)
	run := mustStartTrial(t, rt, validTrialRequest())
	before := rt.State()

	// A directory in place of the temporary file makes saving fail.
	if err := os.Mkdir(configPath+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	if err := rt.KeepTrial(run.ID); !errors.Is(err, config.ErrPersistence) {
		t.Fatalf("error = %v, want %v", err, config.ErrPersistence)
	}
	if rt.State() != before || rt.State().ActiveTrial(time.Now()) != run {
		t.Error("a failed save changed the configuration or ended the trial")
	}

	if err := os.Remove(configPath + ".tmp"); err != nil {
		t.Fatal(err)
	}
	if err := rt.KeepTrial(run.ID); err != nil {
		t.Errorf("keep after the problem was solved: %v", err)
	}
}

func TestKeepTrialNeedsHealthyBackend(t *testing.T) {
	rt, _ := newTrialTestRuntime(t)
	run := mustStartTrial(t, rt, validTrialRequest())
	status, _ := rt.State().BackendStatus("v2")
	status.Reset()
	if err := rt.KeepTrial(run.ID); !errors.Is(err, errNoHealthyTrialBackend) {
		t.Errorf("error = %v, want %v", err, errNoHealthyTrialBackend)
	}
	if rt.State().ActiveTrial(time.Now()) != run {
		t.Error("refusing to keep the trial ended it")
	}
}

func TestExpiredTrialCanBeKeptUntilConfigurationChanges(t *testing.T) {
	req := validTrialRequest()
	req.Duration = time.Nanosecond

	rt, _ := newTrialTestRuntime(t)
	run := mustStartTrial(t, rt, req)
	time.Sleep(time.Millisecond)
	if rt.State().ActiveTrial(time.Now()) != nil {
		t.Fatal("trial is still active after its duration")
	}
	if err := rt.KeepTrial(run.ID); err != nil {
		t.Errorf("keep expired trial: %v", err)
	}

	rt, _ = newTrialTestRuntime(t)
	run = mustStartTrial(t, rt, req)
	time.Sleep(time.Millisecond)
	if err := rt.UpdateBackend("v2", "http://elsewhere", 1, true); err != nil {
		t.Fatal(err)
	}
	if err := rt.KeepTrial(run.ID); err == nil || !strings.Contains(err.Error(), "config_changed") {
		t.Errorf("keep outdated trial: error = %v, want config_changed", err)
	}
}

func TestConfigurationChangesEndOnlyAffectedTrials(t *testing.T) {
	routes := []config.PathRoute{{Path: "/api", BackendIDs: []string{"api-v1"}}, {Path: "/inherit"}}
	tests := map[string]struct {
		change func(*Runtime) error
		ends   bool
	}{
		"trial backend disabled": {func(rt *Runtime) error { return rt.UpdateBackend("v2", "", 1, false) }, true},
		"trial backend removed":  {func(rt *Runtime) error { return rt.RemoveBackend("v2") }, true},
		"current backend weight": {func(rt *Runtime) error { return rt.UpdateBackend("v1", "", 7, true) }, true},
		"strategy":               {func(rt *Runtime) error { return rt.UpdateLoadBalancerConfig("adaptive") }, true},
		"host removed":           {func(rt *Runtime) error { return rt.RemoveVirtualHost("app.local") }, true},
		"host gets other backend": {func(rt *Runtime) error {
			return rt.UpdateVirtualHost("app.local", config.VirtualHost{BackendIDs: []string{"other"}, PathRoutes: routes})
		}, true},
		"host gets another route": {func(rt *Runtime) error {
			return rt.UpdateVirtualHost("app.local", config.VirtualHost{BackendIDs: []string{"v1"}, PathRoutes: append(slices.Clone(routes), config.PathRoute{Path: "/new"})})
		}, true},

		"host saved unchanged": {func(rt *Runtime) error {
			return rt.UpdateVirtualHost("app.local", config.VirtualHost{BackendIDs: []string{"v1"}, PathRoutes: routes})
		}, false},
		"unrelated backend":      {func(rt *Runtime) error { return rt.UpdateBackend("other", "", 7, true) }, false},
		"unrelated host removed": {func(rt *Runtime) error { return rt.RemoveVirtualHost("other.local") }, false},
		"same strategy":          {func(rt *Runtime) error { return rt.UpdateLoadBalancerConfig("least-connections") }, false},
		"security policy": {func(rt *Runtime) error {
			return rt.UpsertPolicy(config.SecurityPolicy{Id: "default", RateLimiting: config.RateLimitingConfig{Enabled: true, RatePerIP: 1, Burst: 1, WindowSec: 1}})
		}, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rt, _ := newTrialTestRuntime(t)
			run := mustStartTrial(t, rt, validTrialRequest())
			if err := tt.change(rt); err != nil {
				t.Fatalf("change configuration: %v", err)
			}
			end := run.Ended(time.Now())
			if (end != nil) != tt.ends || end != nil && end.Reason != trial.ConfigChanged {
				t.Errorf("end = %+v, want config_changed = %t", end, tt.ends)
			}
			if rt.State().Trial != run {
				t.Error("the trial and its results are gone")
			}
		})
	}
}
