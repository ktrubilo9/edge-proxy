package runtime_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/health"
	runtimepkg "github.com/ktrubilo9/tryout/internal/proxy/runtime"
	"github.com/ktrubilo9/tryout/internal/testutil"
)

func TestAddEnabledBackendTriggersImmediateHealthCheckAndActivatesHealthyBackend(t *testing.T) {
	var checks atomic.Int32

	backendServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer backendServer.Close()

	rt := newHealthCheckTestRuntime(t, 60)
	_ = newHealthCheckerWithCallback(t, rt)

	if err := rt.AddBackend(config.BackendConfig{
		Id:      "backend-2",
		URL:     backendServer.URL,
		Weight:  1,
		Enabled: true,
	}); err != nil {
		t.Fatalf("add backend: %v", err)
	}

	status, ok := rt.State().BackendStatus("backend-2")
	if !ok {
		t.Fatal("backend status was not created")
	}

	waitFor(t, time.Second, func() bool {
		return checks.Load() >= 1 && status.IsActive()
	})

	if !status.IsActive() {
		t.Fatal("healthy backend was not activated after the immediate health check")
	}
}

func TestAddEnabledBackendTriggersImmediateHealthCheckAndKeepsUnhealthyBackendInactive(t *testing.T) {
	var checks atomic.Int32

	backendServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer backendServer.Close()

	rt := newHealthCheckTestRuntime(t, 60)
	_ = newHealthCheckerWithCallback(t, rt)

	if err := rt.AddBackend(config.BackendConfig{
		Id:      "backend-2",
		URL:     backendServer.URL,
		Weight:  1,
		Enabled: true,
	}); err != nil {
		t.Fatalf("add backend: %v", err)
	}

	status, ok := rt.State().BackendStatus("backend-2")
	if !ok {
		t.Fatal("backend status was not created")
	}

	waitFor(t, time.Second, func() bool {
		return checks.Load() >= 1
	})

	if status.IsActive() {
		t.Fatal("unhealthy backend became active after the immediate health check")
	}
}

func TestEnableDisabledBackendTriggersImmediateHealthCheckAndActivatesHealthyBackend(t *testing.T) {
	var checks atomic.Int32

	backendServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer backendServer.Close()

	rt := newHealthCheckTestRuntime(t, 60)
	_ = newHealthCheckerWithCallback(t, rt)

	if err := rt.UpdateBackend("backend-1", backendServer.URL, 1, true); err != nil {
		t.Fatalf("enable backend: %v", err)
	}

	status, ok := rt.State().BackendStatus("backend-1")
	if !ok {
		t.Fatal("backend status was not found")
	}

	waitFor(t, time.Second, func() bool {
		return checks.Load() >= 1 && status.IsActive()
	})

	if !status.IsActive() {
		t.Fatal("healthy backend was not activated after enable")
	}
}

func TestEnableDisabledBackendTriggersImmediateHealthCheckAndKeepsUnhealthyBackendInactive(t *testing.T) {
	var checks atomic.Int32
	var healthy atomic.Bool
	healthy.Store(true)

	backendServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer backendServer.Close()

	// Threshold greater than one so the test proves that enable resets
	// Active=false before the first failed check is evaluated.
	rt := newHealthCheckTestRuntime(t, 2)
	_ = newHealthCheckerWithCallback(t, rt)

	if err := rt.UpdateBackend("backend-1", backendServer.URL, 1, true); err != nil {
		t.Fatalf("initially enable backend: %v", err)
	}

	status, ok := rt.State().BackendStatus("backend-1")
	if !ok {
		t.Fatal("backend status was not found")
	}

	waitFor(t, time.Second, func() bool {
		return checks.Load() >= 1 && status.IsActive()
	})

	if err := rt.UpdateBackend("backend-1", backendServer.URL, 1, false); err != nil {
		t.Fatalf("disable backend: %v", err)
	}

	healthy.Store(false)
	previousChecks := checks.Load()

	if err := rt.UpdateBackend("backend-1", backendServer.URL, 1, true); err != nil {
		t.Fatalf("re-enable backend: %v", err)
	}
	status, ok = rt.State().BackendStatus("backend-1")
	if !ok {
		t.Fatal("backend status was not found after re-enable")
	}

	waitFor(t, time.Second, func() bool {
		return checks.Load() > previousChecks
	})

	if status.IsActive() {
		t.Fatal("unhealthy backend remained active after re-enable and immediate health check")
	}
}

// A probe that is under way while the backend moves says nothing about the new
// URL, even if it ends afterwards.
func TestProbeOfOldURLDoesNotVouchForNewOne(t *testing.T) {
	probing, answer := make(chan struct{}), make(chan struct{})
	var once sync.Once
	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(probing) })
		<-answer
		w.WriteHeader(http.StatusOK)
	}))
	defer oldServer.Close()
	var newProbes atomic.Int32
	newServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		newProbes.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer newServer.Close()

	rt := newHealthCheckTestRuntime(t, 1)
	_ = newHealthCheckerWithCallback(t, rt)
	if err := rt.UpdateBackend("backend-1", oldServer.URL, 1, true); err != nil {
		close(answer)
		t.Fatalf("enable backend: %v", err)
	}
	oldStatus, _ := rt.State().BackendStatus("backend-1")
	<-probing

	err := rt.UpdateBackend("backend-1", newServer.URL, 1, true)
	newStatus, _ := rt.State().BackendStatus("backend-1")
	close(answer)
	if err != nil {
		t.Fatalf("move backend: %v", err)
	}

	waitFor(t, 2*time.Second, oldStatus.IsActive)
	// The regular schedule is a minute away, so this is the immediate check.
	waitFor(t, 2*time.Second, func() bool { return newProbes.Load() > 0 })
	if newStatus.IsActive() {
		t.Fatal("the new URL counts as healthy because the old one answered")
	}
}

func TestDisabledHealthChecksKeepEnabledBackendsActive(t *testing.T) {
	rt := newHealthCheckTestRuntimeWithEnabled(t, 1, false)
	status, ok := rt.State().BackendStatus("backend-seed")
	if !ok {
		t.Fatal("backend status was not found")
	}
	if !status.IsActive() {
		t.Fatal("enabled backend is inactive while health checks are disabled")
	}

	if err := rt.UpdateBackend("backend-1", "http://backend-1", 1, true); err != nil {
		t.Fatalf("enable backend: %v", err)
	}
	status, ok = rt.State().BackendStatus("backend-1")
	if !ok || !status.IsActive() {
		t.Fatal("newly enabled backend is inactive while health checks are disabled")
	}
}

func newHealthCheckerWithCallback(t *testing.T, rt *runtimepkg.Runtime) *health.HealthManager {
	hm := health.NewHealthManager(rt, rt.Metrics)

	rt.SetOnBackendHealthCheckRequired(func(backend config.BackendConfig) {
		go hm.CheckBackend(backend.Id)
	})

	if err := hm.Start(); err != nil {
		t.Fatalf("start health manager: %v", err)
	}

	t.Cleanup(hm.Stop)

	return hm
}

func newHealthCheckTestRuntime(t *testing.T, healthyThreshold int32) *runtimepkg.Runtime {
	return newHealthCheckTestRuntimeWithEnabled(t, healthyThreshold, true)
}

func newHealthCheckTestRuntimeWithEnabled(
	t *testing.T,
	healthyThreshold int32,
	healthEnabled bool,
) *runtimepkg.Runtime {
	t.Helper()

	healthConfig := testutil.DefaultHealthCheckConfigWithInterval(60000)
	healthConfig.Enabled = healthEnabled
	cfg := config.FullConfig{
		Server: config.ServerConfig{
			ProxyPort:     8080,
			AdminGrpcPort: 50051,
		},
		LoadBalancer: config.LoadBalancingConfig{
			Strategy: "least-connections",
		},
		Backends: []*config.BackendConfig{
			{
				Id:      "backend-1",
				URL:     "http://backend-1",
				Weight:  1,
				Enabled: false,
			},
			{
				Id:      "backend-seed",
				URL:     "http://backend-seed",
				Weight:  1,
				Enabled: true,
			},
		},
		HealthCheck: healthConfig,
		Timeouts: config.TimeoutsConfig{
			ConnectTimeoutMs:   1000,
			ResponseTimeoutMs:  2000,
			KeepAliveTimeoutMs: 3000,
			IdleConnTimeoutMs:  4000,
		},
		VirtualHosts: []config.VirtualHost{
			{
				Domain:           "app.local",
				BackendIDs:       []string{"backend-1"},
				SecurityPolicyID: "default",
			},
		},
		Logging: config.LoggingConfig{
			Level:      "info",
			BufferSize: 16,
		},
	}

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	rt, err := runtimepkg.NewRuntime(path)
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}

	return rt
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}

	t.Fatal("condition was not satisfied before timeout")
}
