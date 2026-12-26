package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRemovePolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{
		"backends": [{"id": "b", "url": "http://backend", "weight": 1, "enabled": true}],
		"virtual_hosts": [{"domain": "app.local", "backend_ids": ["b"], "security_policy_id": "used"}],
		"security": {"policies": [{"id": "used"}, {"id": "unused"}]}
	}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	service, err := NewService(path)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	savedPolicies := func() []string {
		saved, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("load saved config: %v", err)
		}
		var ids []string
		for _, policy := range saved.Security.Policies {
			ids = append(ids, policy.Id)
		}
		slices.Sort(ids)
		return ids
	}

	for id, want := range map[string]string{
		"":        "cannot be empty",
		"default": "default security policy cannot be removed",
		"missing": "security policy does not exist in config: missing",
		"used":    "security policy is in use: used is assigned to virtual host app.local",
	} {
		if err := service.RemovePolicy(id); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("remove %q: error = %v, want %q", id, err, want)
		}
	}
	if service.Snapshot().PoliciesById["used"] == nil {
		t.Error("a refused removal changed the configuration")
	}

	if err := service.RemovePolicy("unused"); err != nil {
		t.Fatalf("remove unused policy: %v", err)
	}
	if service.Snapshot().PoliciesById["unused"] != nil {
		t.Error("the removed policy is still in the snapshot")
	}
	if got := savedPolicies(); !slices.Equal(got, []string{"default", "used"}) {
		t.Errorf("saved policies = %v", got)
	}

	if err := service.SetVirtualHostSecurityPolicy("app.local", "default"); err != nil {
		t.Fatalf("assign default policy: %v", err)
	}
	if err := service.RemovePolicy("used"); err != nil {
		t.Errorf("remove policy that is no longer used: %v", err)
	}
}
