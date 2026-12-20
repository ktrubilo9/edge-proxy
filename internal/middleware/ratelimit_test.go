package middleware

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ktrubilo9/edge-proxy/internal/config"
	"github.com/ktrubilo9/edge-proxy/internal/proxy/runtime"
)

func newRateLimitTest(t *testing.T) (*runtime.Runtime, *RateLimitMiddleware, func(host string, requests int) (allowed int)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{
		"backends": [{"id": "b", "url": "http://backend", "weight": 1, "enabled": true}],
		"security": {"policies": [
			{"id": "strict", "rate_limiting": {"enabled": true, "rate_per_ip": 1, "burst": 1, "window_sec": 60}},
			{"id": "loose", "rate_limiting": {"enabled": true, "rate_per_ip": 1, "burst": 5, "window_sec": 60}}
		]},
		"virtual_hosts": [{"domain": "app.local", "backend_ids": ["b"], "security_policy_id": "strict"}]
	}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	rt, err := runtime.NewRuntime(path)
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	limits := NewRateLimitMiddleware(rt, nil)
	handler := limits.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	return rt, limits, func(host string, requests int) (allowed int) {
		for range requests {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Host = host
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code == http.StatusOK {
				allowed++
			}
		}
		return allowed
	}
}

func TestRateLimitCannotBeBypassedWithHostVariants(t *testing.T) {
	_, _, send := newRateLimitTest(t)
	allowed := send("app.local", 1) + send("APP.local", 1) + send("App.Local:8080", 1) + send("app.local.", 1)
	if allowed != 1 {
		t.Fatalf("allowed requests = %d, want 1 shared across host variants", allowed)
	}
}

func TestRateLimitFollowsPolicyChanges(t *testing.T) {
	tests := map[string]func(*runtime.Runtime) error{
		"virtual host update": func(rt *runtime.Runtime) error {
			return rt.UpdateVirtualHost("app.local", config.VirtualHost{BackendIDs: []string{"b"}, SecurityPolicyID: "loose"})
		},
		"virtual host security update": func(rt *runtime.Runtime) error {
			return rt.SetVirtualHostSecurityPolicy("app.local", "loose")
		},
		"policy update": func(rt *runtime.Runtime) error {
			return rt.UpsertPolicy(config.SecurityPolicy{
				Id:           "strict",
				RateLimiting: config.RateLimitingConfig{Enabled: true, RatePerIP: 1, Burst: 5, WindowSec: 60},
			})
		},
	}
	for name, update := range tests {
		t.Run(name, func(t *testing.T) {
			rt, _, send := newRateLimitTest(t)
			if got := send("app.local", 10); got != 1 {
				t.Fatalf("allowed before the change = %d, want 1", got)
			}
			if err := update(rt); err != nil {
				t.Fatalf("update: %v", err)
			}
			if got := send("app.local", 10); got != 5 {
				t.Errorf("allowed after the change = %d, want 5", got)
			}
		})
	}
}

func TestRateLimitSurvivesUnrelatedChangesAndDropsRemovedHosts(t *testing.T) {
	rt, limits, send := newRateLimitTest(t)
	send("app.local", 1)

	if err := rt.AddVirtualHost(config.VirtualHost{Domain: "new.local", BackendIDs: []string{"b"}, SecurityPolicyID: "strict"}); err != nil {
		t.Fatalf("add virtual host: %v", err)
	}
	if got := send("app.local", 5); got != 0 {
		t.Errorf("unrelated change reset the limit: %d requests allowed, want 0", got)
	}

	if err := rt.RemoveVirtualHost("app.local"); err != nil {
		t.Fatalf("remove virtual host: %v", err)
	}
	send("new.local", 1)
	if _, exists := limits.limiters["app.local"]; exists || len(limits.limiters) != 1 {
		t.Errorf("limiters = %v, want only new.local", limits.limiters)
	}
}

func TestRateLimitedResponseTellsClientWhenToRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{
		"backends": [{"id": "b", "url": "http://backend", "weight": 1, "enabled": true}],
		"security": {"policies": [
			{"id": "strict", "rate_limiting": {"enabled": true, "rate_per_ip": 1, "burst": 1, "window_sec": 60}}
		]},
		"virtual_hosts": [{"domain": "app.local", "backend_ids": ["b"], "security_policy_id": "strict"}]
	}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	rt, err := runtime.NewRuntime(path)
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	handler := NewRateLimitMiddleware(rt, nil).Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = "app.local"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := send(); rec.Code != http.StatusOK || rec.Header().Get("Retry-After") != "" {
		t.Fatalf("first request: status %d, Retry-After %q; want 200 without Retry-After", rec.Code, rec.Header().Get("Retry-After"))
	}
	rec := send()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second request: status %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Errorf("Retry-After = %q, want %q for 1 request per 60 seconds", got, "60")
	}
}
