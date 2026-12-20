package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateConfigRejectsEquivalentDomains(t *testing.T) {
	variants := map[string]func(string) string{
		"case":         strings.ToUpper,
		"trailing dot": func(domain string) string { return domain + "." },
	}
	for name, variant := range variants {
		t.Run(name, func(t *testing.T) {
			cfg, err := LoadConfig("../../configs/config.json")
			if err != nil {
				t.Fatalf("load config: %v", err)
			}
			duplicate := cfg.VirtualHosts[0]
			duplicate.Domain = variant(duplicate.Domain)
			cfg.VirtualHosts = append(cfg.VirtualHosts, duplicate)

			if err := ValidateConfig(cfg); err == nil || !strings.Contains(err.Error(), "duplicate virtual host domain") {
				t.Fatalf("error = %v, want duplicate virtual host domain", err)
			}
		})
	}
}

func TestNormalizeHost(t *testing.T) {
	tests := map[string]string{
		"app.example.local":       "app.example.local",
		"APP.EXAMPLE.LOCAL":       "app.example.local",
		"app.example.local:8080":  "app.example.local",
		"app.example.local.":      "app.example.local",
		"App.Example.Local.:8080": "app.example.local",
		"127.0.0.1:8080":          "127.0.0.1",
		"[2001:DB8::1]:8080":      "2001:db8::1",
		"[2001:db8::1]":           "2001:db8::1",
		"2001:db8::1":             "2001:db8::1",
		"":                        "",
	}
	for host, want := range tests {
		if got := NormalizeHost(host); got != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestVirtualHostChangesAcceptEquivalentDomainsAndKeepTheOriginal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{
		"backends": [{"id": "b", "url": "http://backend", "weight": 1, "enabled": true}],
		"virtual_hosts": [{"domain": "App.Local.", "backend_ids": ["b"]}]
	}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	service, err := NewService(path)
	if err != nil {
		t.Fatalf("create service: %v", err)
	}

	vhost := VirtualHost{Domain: "app.local", BackendIDs: []string{"b"}}
	if err := service.AddVirtualHost(vhost); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("add equivalent domain: error = %v, want already exists", err)
	}
	if err := service.UpdateVirtualHost("app.local", vhost); err != nil {
		t.Fatalf("update: %v", err)
	}
	saved, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	if got := saved.VirtualHosts[0].Domain; got != "App.Local." {
		t.Errorf("saved domain = %q, want the original spelling", got)
	}
	if err := service.RemoveVirtualHost("APP.local"); err != nil {
		t.Errorf("remove: %v", err)
	}
}

func TestNormalizeHostIdempotentEdgeCases(t *testing.T) {
	tests := map[string]string{
		"a.example..":        "a.example",
		"a.example...":       "a.example",
		"[[::1]]":            "[[::1]]",
		"[a.example.]:8080":  "a.example",
		"[a.example..]:8080": "a.example",
		"[a:b]:80":           "[a:b]:80",
		"...":                "",
	}
	for host, want := range tests {
		once := NormalizeHost(host)
		if once != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", host, once, want)
		}
		if twice := NormalizeHost(once); twice != once {
			t.Errorf("NormalizeHost(%q) not idempotent: once=%q twice=%q", host, once, twice)
		}
	}
}

// A client controls the length of the Host header, so normalizing a very long
// malformed value must stay fast. Removing one pair of brackets per pass took
// about a minute for this input.
func TestNormalizeHostLongBracketedInput(t *testing.T) {
	host := strings.Repeat("[", 400000) + strings.Repeat("]", 400000)
	start := time.Now()
	got := NormalizeHost(host)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("NormalizeHost on %d bytes took %v, want well under a second", len(host), elapsed)
	}
	if got != host {
		t.Errorf("NormalizeHost on long bracketed input changed it")
	}
}
