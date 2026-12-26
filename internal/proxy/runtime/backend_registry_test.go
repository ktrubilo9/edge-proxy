package runtime

import (
	"errors"
	"github.com/ktrubilo9/tryout/internal/config"
	"sync"
	"testing"
	"time"
)

func TestBackendRegistryReconcileAddsNewBackends(t *testing.T) {
	registry := NewBackendRegistry()

	registry.Reconcile([]*config.BackendConfig{
		{Id: "backend-1", URL: "http://backend-1"},
	})

	status, ok := registry.Get("backend-1")
	if !ok || status == nil {
		t.Fatal("expected reconciled backend status")
	}
}

func TestBackendRegistryReconcilePreservesExistingStatus(t *testing.T) {
	registry := NewBackendRegistry()
	backends := []*config.BackendConfig{{Id: "backend-1", URL: "http://backend-1"}}
	registry.Reconcile(backends)

	original, ok := registry.Get("backend-1")
	if !ok {
		t.Fatal("expected initial backend status")
	}

	thresholds := config.HealthThresholdConfig{Healthy: 1, Unhealthy: 5}
	failure := errors.New("temporary failure")
	for i := 0; i < 3; i++ {
		original.ApplyProbeResult(false, failure, thresholds, time.Now())
	}

	registry.Reconcile(backends)

	current, ok := registry.Get("backend-1")
	if !ok {
		t.Fatal("expected preserved backend status")
	}
	if current != original {
		t.Fatal("reconcile replaced the existing backend status")
	}

	snap := current.Snapshot()
	if snap.ConsecutiveFailures != 3 {
		t.Fatalf("consecutive failures = %d, want 3", snap.ConsecutiveFailures)
	}
	if got := current.Snapshot().LastError; got != "temporary failure" {
		t.Fatalf("last error = %q, want %q", got, "temporary failure")
	}
}

func TestBackendRegistryReconcileReplacesOutdatedStatus(t *testing.T) {
	enabled := config.BackendConfig{Id: "backend-1", URL: "http://old", Enabled: true}
	disabled := config.BackendConfig{Id: "backend-1", URL: "http://old"}
	tests := map[string]struct {
		before, after config.BackendConfig
		wantNew       bool
	}{
		"moved to another URL": {enabled, config.BackendConfig{Id: "backend-1", URL: "http://new", Enabled: true}, true},
		"enabled again":        {disabled, enabled, true},
		"disabled":             {enabled, disabled, false},
		"other weight":         {enabled, config.BackendConfig{Id: "backend-1", URL: "http://old", Enabled: true, Weight: 5}, false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			registry := NewBackendRegistry()
			before := registry.Reconcile([]*config.BackendConfig{&tc.before})["backend-1"]
			before.MarkHealthy()

			after := registry.Reconcile([]*config.BackendConfig{&tc.after})["backend-1"]
			if replaced := after != before; replaced != tc.wantNew {
				t.Fatalf("status replaced = %t, want %t", replaced, tc.wantNew)
			}
			if after.IsActive() == tc.wantNew {
				t.Errorf("active = %t after the change", after.IsActive())
			}
			// Requests that started before the change still use the old status.
			if !before.IsActive() {
				t.Error("the old status was modified")
			}
			if current, _ := registry.Get("backend-1"); current != after {
				t.Error("the registry holds another status than the one it returned")
			}
		})
	}
}

func TestBackendRegistryReconcileRemovesMissingBackends(t *testing.T) {
	registry := NewBackendRegistry()
	registry.Reconcile([]*config.BackendConfig{
		{Id: "backend-1", URL: "http://backend-1"},
		{Id: "backend-2", URL: "http://backend-2"},
	})

	registry.Reconcile([]*config.BackendConfig{
		{Id: "backend-2", URL: "http://backend-2"},
	})

	if _, ok := registry.Get("backend-1"); ok {
		t.Fatal("removed backend status is still registered")
	}
	if _, ok := registry.Get("backend-2"); !ok {
		t.Fatal("remaining backend status was removed")
	}
}

func TestBackendRegistryReconcileIgnoresNilBackends(t *testing.T) {
	registry := NewBackendRegistry()

	registry.Reconcile([]*config.BackendConfig{
		nil,
		{Id: "backend-1", URL: "http://backend-1"},
	})

	if _, ok := registry.Get("backend-1"); !ok {
		t.Fatal("valid backend was not registered")
	}
}

func TestBackendRegistrySupportsConcurrentReadsAndReconcile(t *testing.T) {
	registry := NewBackendRegistry()
	registry.Reconcile([]*config.BackendConfig{{Id: "backend-1", URL: "http://backend-1"}})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = registry.Get("backend-1")
			}
		}()
	}

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			registry.Reconcile([]*config.BackendConfig{
				{Id: "backend-1", URL: "http://backend-1"},
				{Id: "backend-2", URL: "http://backend-2"},
			})
		}()
	}

	wg.Wait()

	if _, ok := registry.Get("backend-1"); !ok {
		t.Fatal("existing backend status disappeared")
	}
	if _, ok := registry.Get("backend-2"); !ok {
		t.Fatal("new backend status was not registered")
	}
}
