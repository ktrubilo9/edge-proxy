package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckConfigAcceptsAValidFileWithoutChangingIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	body := []byte(`{
		"backends": [{"id": "b", "url": "http://b", "weight": 1, "enabled": true}],
		"virtual_hosts": [{"domain": "app.local", "backend_ids": ["b"]}]
	}`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	if err := CheckConfig(path); err != nil {
		t.Fatalf("CheckConfig: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(after) != string(body) {
		t.Fatalf("file changed:\n%s", after)
	}
}

func TestCheckConfigListsIndependentProblems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	body := []byte(`{
		"server": {"proxy_port": 70000, "admin_grpc_port": 70001},
		"load_balancing": {"strategy": "round-robin"},
		"logging": {"level": "loud"},
		"backends": [{"id": "b", "url": "http://b", "weight": 1, "enabled": true}],
		"virtual_hosts": [{"domain": "app.local", "backend_ids": ["b"]}]
	}`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	err := CheckConfig(path)
	if err == nil {
		t.Fatal("expected problems, got nil")
	}
	for _, want := range []string{
		"invalid proxy port: 70000",
		"invalid admin grpc port: 70001",
		"invalid load balancer strategy: round-robin",
		"invalid logging level: loud",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, missing %q", err.Error(), want)
		}
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("read config: %v", readErr)
	}
	if string(after) != string(body) {
		t.Fatal("invalid file was modified")
	}
}

func TestCheckConfigReportsAnUnreadableFileAndBrokenJSON(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	err := CheckConfig(missing)
	if err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Fatalf("missing file error = %v", err)
	}
	if _, statErr := os.Stat(missing); !os.IsNotExist(statErr) {
		t.Fatal("check created the missing file")
	}

	path := filepath.Join(t.TempDir(), "broken.json")
	if writeErr := os.WriteFile(path, []byte("{"), 0o600); writeErr != nil {
		t.Fatalf("write config: %v", writeErr)
	}
	err = CheckConfig(path)
	if err == nil || !strings.Contains(err.Error(), "parse ") || !strings.Contains(err.Error(), "broken.json") {
		t.Fatalf("broken JSON error = %v", err)
	}
}
