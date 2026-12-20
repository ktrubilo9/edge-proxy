package config

import "testing"

func FuzzNormalizeHost(f *testing.F) {
	seeds := []string{
		"",
		"example.com",
		"EXAMPLE.COM.",
		"a.example..",
		"example.com:443",
		"[::1]:8080",
		"[::1]",
		"[[::1]]",
		"[a.example.]:8080",
		"a.example.:8080",
		"127.0.0.1:80",
		"...",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, host string) {
		once := NormalizeHost(host)
		twice := NormalizeHost(once)
		if once != twice {
			t.Fatalf("NormalizeHost not idempotent for %q: once=%q twice=%q", host, once, twice)
		}
	})
}
