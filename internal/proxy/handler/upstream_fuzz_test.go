package handler

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ktrubilo9/edge-proxy/internal/config"
)

func FuzzUpstreamURL(f *testing.F) {
	seeds := []struct {
		target string
		raw    string
	}{
		{"http://backend:8080", "/api/v1/items"},
		{"http://backend:8080/base", "/api/a%2Fb/c"},
		{"http://backend:8080/base/", "/%61pi/x%2Fy?k=v"},
		{"http://backend:8080", "/"},
		{"http://backend:8080", "/a%20b/c%252Fd"},
	}
	for _, s := range seeds {
		f.Add(s.target, s.raw)
	}
	f.Fuzz(func(t *testing.T, targetRaw, reqPath string) {
		target, err := url.Parse(targetRaw)
		if err != nil || target.Scheme == "" || target.Host == "" {
			return
		}
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		req, err := http.NewRequest(http.MethodGet, "http://proxy.local"+reqPath, nil)
		if err != nil {
			return
		}

		got, err := upstreamURL(target, req.URL, nil)
		if err != nil {
			t.Fatalf("upstreamURL(%q, %q, nil) returned unexpected error: %v", targetRaw, reqPath, err)
		}
		if !strings.HasPrefix(got.RawPath, "/") && got.RawPath != "" {
			t.Fatalf("upstreamURL returned RawPath not starting with '/': %q", got.RawPath)
		}
		// An encoded slash (%2F / %2f) in the client's escaped path must remain escaped.
		origEsc := req.URL.EscapedPath()
		origSlashes := strings.Count(origEsc, "/")
		baseSlashes := strings.Count(strings.TrimRight(target.EscapedPath(), "/"), "/")
		if strings.Contains(strings.ToLower(origEsc), "%2f") {
			gotSlashes := strings.Count(got.EscapedPath(), "/")
			if gotSlashes > origSlashes+baseSlashes {
				t.Fatalf("encoded slash turned into real slash: orig=%q target=%q got=%q", origEsc, target.EscapedPath(), got.EscapedPath())
			}
		}
	})
}

func FuzzUpstreamURLStripPrefix(f *testing.F) {
	seeds := []struct {
		target string
		raw    string
		prefix string
	}{
		{"http://backend:8080", "/api/v1/users", "/api"},
		{"http://backend:8080/base", "/%61pi/a%2Fb", "/api"},
		{"http://backend:8080", "/api", "/api"},
		{"http://backend:8080", "/api/", "/api"},
		{"http://backend:8080", "/%2F/x", "/"},
		{"http://backend:8080", "/a%2Fb/c", "/a"},
	}
	for _, s := range seeds {
		f.Add(s.target, s.raw, s.prefix)
	}
	f.Fuzz(func(t *testing.T, targetRaw, reqPath, prefix string) {
		target, err := url.Parse(targetRaw)
		if err != nil || target.Scheme == "" || target.Host == "" {
			return
		}
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		if !strings.HasPrefix(prefix, "/") {
			prefix = "/" + prefix
		}
		req, err := http.NewRequest(http.MethodGet, "http://proxy.local"+reqPath, nil)
		if err != nil {
			return
		}
		if !strings.HasPrefix(req.URL.Path, prefix) {
			return
		}

		route := &config.PathRoute{Path: prefix, StripPrefix: true}
		stripped := stripRoutePrefix(req.URL.EscapedPath(), prefix)
		if !strings.HasPrefix(stripped, "/") {
			t.Fatalf("stripRoutePrefix(%q, %q) = %q, does not start with '/'", req.URL.EscapedPath(), prefix, stripped)
		}

		got, err := upstreamURL(target, req.URL, route)
		if err != nil {
			t.Fatalf("upstreamURL(%q, %q, strip=%q) returned error: %v", targetRaw, reqPath, prefix, err)
		}
		if !strings.HasPrefix(got.EscapedPath(), "/") {
			t.Fatalf("upstreamURL with StripPrefix returned path not starting with '/': %q", got.EscapedPath())
		}
		// An encoded slash (%2F / %2f) left after removing the prefix must remain escaped.
		if strings.Contains(strings.ToLower(stripped), "%2f") {
			strippedSlashes := strings.Count(stripped, "/")
			baseSlashes := strings.Count(strings.TrimRight(target.EscapedPath(), "/"), "/")
			if gotSlashes := strings.Count(got.EscapedPath(), "/"); gotSlashes > strippedSlashes+baseSlashes {
				t.Fatalf("encoded slash turned into real slash after prefix removal: stripped=%q target=%q got=%q", stripped, target.EscapedPath(), got.EscapedPath())
			}
		}
	})
}
