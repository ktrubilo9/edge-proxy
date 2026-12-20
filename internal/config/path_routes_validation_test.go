package config

import (
	"strings"
	"testing"
)

func TestValidateConfigRejectsTrailingSlashPathRoute(t *testing.T) {
	for _, badPath := range []string{"/api/", "/api/v1/", "//"} {
		cfg := validTestConfig()
		cfg.VirtualHosts[0].PathRoutes = []PathRoute{{Path: badPath, BackendIDs: []string{"backend-2"}}}
		err := ValidateConfig(cfg)
		if err == nil {
			t.Fatalf("expected error for path route %q, got nil", badPath)
		}
		if !strings.Contains(err.Error(), "must not end with /") {
			t.Fatalf("unexpected error for %q: %v", badPath, err)
		}
	}
}

func TestValidateConfigRejectsDuplicatePathRoutes(t *testing.T) {
	cfg := validTestConfig()
	cfg.VirtualHosts[0].PathRoutes = []PathRoute{
		{Path: "/api", BackendIDs: []string{"backend-1"}},
		{Path: "/api", BackendIDs: []string{"backend-2"}},
	}
	err := ValidateConfig(cfg)
	if err == nil {
		t.Fatal("expected duplicate path route error, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
		t.Fatalf("expected error to contain 'duplicate', got: %v", err)
	}
}

func TestValidateConfigAllowsRootAndDistinctNestedPathRoutes(t *testing.T) {
	cfg := validTestConfig()
	cfg.VirtualHosts[0].PathRoutes = []PathRoute{
		{Path: "/", BackendIDs: []string{"backend-1"}},
		{Path: "/api", BackendIDs: []string{"backend-2"}},
		{Path: "/api/v2", BackendIDs: []string{"backend-1"}},
	}
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}
}
