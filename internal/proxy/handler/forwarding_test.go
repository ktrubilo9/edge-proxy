package handler

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ktrubilo9/edge-proxy/internal/config"
	"github.com/ktrubilo9/edge-proxy/internal/proxy/runtime"
	"github.com/ktrubilo9/edge-proxy/internal/testutil"
)

// These tests run the handler behind a real server: redirects, flushing and
// aborted connections cannot be observed through httptest.ResponseRecorder.

func startBackend(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func startProxy(t *testing.T, rt *runtime.Runtime) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(ProxyHandler(rt))
	t.Cleanup(server.Close)
	return server
}

func proxyRequest(t *testing.T, proxy *httptest.Server, method, path string, body io.Reader) (*http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, method, proxy.URL+path, body)
	if err != nil {
		t.Fatalf("create request: %v", err)
	}
	req.Host = "app.local"
	resp, err := proxy.Client().Transport.RoundTrip(req)
	if err == nil {
		t.Cleanup(func() { _ = resp.Body.Close() })
	}
	return resp, err
}

func mustProxyGet(t *testing.T, proxy *httptest.Server, path string) *http.Response {
	t.Helper()
	resp, err := proxyRequest(t, proxy, http.MethodGet, path, nil)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

// preferOtherBackends makes a backend look busy so that least-connections tries
// the others first.
func preferOtherBackends(rt *runtime.Runtime, url string) {
	rt.Metrics.IncrementActiveConnections(url)
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func activeConnections(rt *runtime.Runtime, url string) uint64 {
	return atomic.LoadUint64(&rt.Metrics.Backends.Get(url).ActiveConnections)
}

func TestProxyHandlerPassesRedirectsToClient(t *testing.T) {
	var followed atomic.Int32
	target := startBackend(t, func(http.ResponseWriter, *http.Request) { followed.Add(1) })
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/elsewhere", http.StatusFound)
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))

	resp := mustProxyGet(t, proxy, "/")

	if resp.StatusCode != http.StatusFound {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusFound)
	}
	if got, want := resp.Header.Get("Location"), target.URL+"/elsewhere"; got != want {
		t.Errorf("Location = %q, want %q", got, want)
	}
	if followed.Load() != 0 {
		t.Error("proxy fetched the redirect target itself")
	}
}

func TestProxyHandlerStreamsChunksAndTracksConnectionUntilBodyEnds(t *testing.T) {
	release := make(chan struct{})
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "first\n")
		_ = http.NewResponseController(w).Flush()
		<-release
		_, _ = io.WriteString(w, "last\n")
	})
	rt := newSingleRouteTestRuntime(t, "app.local", backend.URL, nil)
	proxy := startProxy(t, rt)

	// Release the backend even if the first chunk never arrives.
	timer := time.AfterFunc(700*time.Millisecond, func() { close(release) })
	resp := mustProxyGet(t, proxy, "/")
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "first\n" {
		t.Fatalf("first chunk = %q, %v", line, err)
	}
	if !timer.Stop() {
		t.Fatal("first chunk was held back until the backend finished")
	}
	if got := activeConnections(rt, backend.URL); got != 1 {
		t.Errorf("active connections while streaming = %d, want 1", got)
	}

	close(release)
	if rest, err := io.ReadAll(reader); err != nil || string(rest) != "last\n" {
		t.Fatalf("rest of body = %q, %v", rest, err)
	}
	eventually(t, "connection to be released", func() bool { return activeConnections(rt, backend.URL) == 0 })
}

func TestProxyHandlerMeasuresDurationUntilResponseEnds(t *testing.T) {
	const bodyTime = 300 * time.Millisecond
	tests := map[string]struct {
		finish     func() // ends the backend response
		disconnect bool
	}{
		"complete response":  {finish: func() {}},
		"backend breaks off": {finish: func() { panic(http.ErrAbortHandler) }},
		"client disconnects": {finish: func() {}, disconnect: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "start")
				_ = http.NewResponseController(w).Flush()
				if tt.disconnect {
					<-r.Context().Done()
					return
				}
				time.Sleep(bodyTime)
				tt.finish()
			})
			rt := newSingleRouteTestRuntime(t, "app.local", backend.URL, nil)
			proxy := startProxy(t, rt)

			resp := mustProxyGet(t, proxy, "/")
			if got := activeConnections(rt, backend.URL); got != 1 {
				t.Errorf("active connections during the response = %d, want 1", got)
			}
			if tt.disconnect {
				time.Sleep(bodyTime)
				_ = resp.Body.Close()
			} else {
				_, _ = io.ReadAll(resp.Body)
			}

			eventually(t, "duration to be recorded", func() bool {
				count, _, _ := rt.Metrics.RequestDuration.Snapshot()
				return count == 1
			})
			if _, sum, _ := rt.Metrics.RequestDuration.Snapshot(); sum < bodyTime.Seconds()*0.9 {
				t.Errorf("duration = %.3fs, want at least the %v the body took", sum, bodyTime)
			}
			if latency := rt.Metrics.ToBackendMetricsResponse(backend.URL).LatencyEWMA; latency > 200 {
				t.Errorf("backend latency = %.0fms, want only the time to the headers", latency)
			}
			if got := activeConnections(rt, backend.URL); got != 0 {
				t.Errorf("active connections after the response = %d, want 0", got)
			}
		})
	}
}

func TestProxyHandlerSendsHeadersBeforeFirstStreamedChunk(t *testing.T) {
	release := make(chan struct{})
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = http.NewResponseController(w).Flush()
		<-release
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))

	timer := time.AfterFunc(700*time.Millisecond, func() { close(release) })
	mustProxyGet(t, proxy, "/")
	if !timer.Stop() {
		t.Fatal("headers were held back until the backend finished")
	}
	close(release)
}

func TestProxyHandlerAllowsBodyLongerThanResponseTimeout(t *testing.T) {
	// The test runtime uses a one second response timeout.
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		for range 6 {
			_, _ = io.WriteString(w, "x")
			_ = http.NewResponseController(w).Flush()
			time.Sleep(250 * time.Millisecond)
		}
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))

	resp := mustProxyGet(t, proxy, "/")
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "xxxxxx" {
		t.Fatalf("body = %q, %v; want the complete body", body, err)
	}
}

func TestProxyHandlerForwardsResponseTrailers(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "X-Internal, X-Late-Internal")
		w.Header().Set("Trailer", "X-Checksum, X-Internal, X-Request-ID")
		_, _ = io.WriteString(w, "payload")
		w.Header().Add("X-Checksum", "one")
		w.Header().Add("X-Checksum", "two")
		w.Header().Set("X-Internal", "skip")
		w.Header().Set("X-Request-ID", "skip")
		w.Header().Set(http.TrailerPrefix+"X-Result", "complete")
		w.Header().Set(http.TrailerPrefix+"X-Late-Internal", "skip")
		w.Header().Set(http.TrailerPrefix+"Keep-Alive", "skip")
		w.Header().Set(http.TrailerPrefix+"Content-Type", "skip")
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))
	resp := mustProxyGet(t, proxy, "/")
	if _, ok := resp.Trailer["X-Checksum"]; !ok || len(resp.Trailer) != 1 {
		t.Errorf("announced trailers = %v, want only X-Checksum", resp.Trailer)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "payload" {
		t.Fatalf("body = %q, %v", body, err)
	}
	want := http.Header{"X-Checksum": {"one", "two"}, "X-Result": {"complete"}}
	if !reflect.DeepEqual(resp.Trailer, want) {
		t.Errorf("trailers = %v, want %v", resp.Trailer, want)
	}
}

func TestProxyHandlerForwardsUnannouncedTrailers(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = http.NewResponseController(w).Flush()
		w.Header().Set(http.TrailerPrefix+"X-Result", "empty")
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))
	resp := mustProxyGet(t, proxy, "/")
	if body, err := io.ReadAll(resp.Body); err != nil || len(body) != 0 {
		t.Fatalf("body = %q, %v", body, err)
	}
	if got := resp.Trailer.Get("X-Result"); got != "empty" {
		t.Errorf("X-Result = %q, want empty", got)
	}
}

func TestProxyHandlerPreservesFixedLengthResponse(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "2")
		_, _ = io.WriteString(w, "ok")
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))
	resp := mustProxyGet(t, proxy, "/")
	if body, err := io.ReadAll(resp.Body); err != nil || string(body) != "ok" {
		t.Fatalf("body = %q, %v", body, err)
	}
	if resp.ContentLength != 2 || len(resp.Trailer) != 0 {
		t.Errorf("content length = %d, trailers = %v", resp.ContentLength, resp.Trailer)
	}
}

func TestProxyHandlerForwardsTrailersWithHTTP2ContentLength(t *testing.T) {
	backend := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("backend protocol = %s, want HTTP/2", r.Proto)
		}
		w.Header().Set("Content-Length", "2")
		w.Header().Set("Trailer", "X-Result")
		_, _ = io.WriteString(w, "ok")
		w.Header().Set("X-Result", "done")
	}))
	backend.EnableHTTP2 = true
	backend.StartTLS()
	t.Cleanup(backend.Close)
	rt := newSingleRouteTestRuntime(t, "app.local", backend.URL, nil)
	rt.State().HTTPClient.Transport = backend.Client().Transport
	proxy := startProxy(t, rt)
	head, err := proxyRequest(t, proxy, http.MethodHead, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := head.Header.Get("Content-Length"); got != "2" {
		t.Errorf("HEAD Content-Length = %q, want 2", got)
	}

	resp := mustProxyGet(t, proxy, "/")
	if body, err := io.ReadAll(resp.Body); err != nil || string(body) != "ok" {
		t.Fatalf("body = %q, %v", body, err)
	}
	if got := resp.Trailer.Get("X-Result"); got != "done" {
		t.Errorf("X-Result = %q, want done", got)
	}
}

func TestProxyHandlerDoesNotPassTruncatedBodyOffAsComplete(t *testing.T) {
	tests := map[string]http.HandlerFunc{
		"backend stalls": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "partial")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		},
		"backend drops connection": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "partial")
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		},
		"backend drops connection before trailers": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Trailer", "X-Result")
			_, _ = io.WriteString(w, "partial")
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		},
	}
	for name, handler := range tests {
		t.Run(name, func(t *testing.T) {
			backend := startBackend(t, handler)
			rt := newSingleRouteTestRuntime(t, "app.local", backend.URL, nil)
			proxy := startProxy(t, rt)

			resp := mustProxyGet(t, proxy, "/")
			if body, err := io.ReadAll(resp.Body); err == nil {
				t.Fatalf("client read %q without an error", body)
			}
			eventually(t, "failure to be recorded", func() bool { return rt.Metrics.GetTotalFailedRequests() == 1 })
			eventually(t, "connection to be released", func() bool { return activeConnections(rt, backend.URL) == 0 })
		})
	}
}

func TestProxyHandlerTimesOutWhenBackendSendsNoHeaders(t *testing.T) {
	backend := startBackend(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	rt := newSingleRouteTestRuntime(t, "app.local", backend.URL, nil)
	proxy := startProxy(t, rt)

	resp := mustProxyGet(t, proxy, "/")
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusBadGateway)
	}
	if got := atomic.LoadUint64(&rt.Metrics.Backends.Get(backend.URL).Timeouts); got != 1 {
		t.Errorf("timeouts = %d, want 1", got)
	}
}

func TestProxyHandlerSlowUploadIsNotABackendTimeout(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write(body)
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))

	reader, writer := io.Pipe()
	go func() {
		_, _ = io.WriteString(writer, "a")
		time.Sleep(1300 * time.Millisecond)
		_, _ = io.WriteString(writer, "b")
		_ = writer.Close()
	}()
	resp, err := proxyRequest(t, proxy, http.MethodPost, "/", reader)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if body, err := io.ReadAll(resp.Body); err != nil || string(body) != "ab" {
		t.Fatalf("echoed body = %d %q, %v", resp.StatusCode, body, err)
	}
}

func TestProxyHandlerClientDisconnectDoesNotBlameBackend(t *testing.T) {
	tests := map[string]string{
		"while waiting for headers": "GET / HTTP/1.1\r\nHost: app.local\r\n\r\n",
		"during upload":             "POST / HTTP/1.1\r\nHost: app.local\r\nContent-Length: 100\r\n\r\npartial",
	}
	for name, rawRequest := range tests {
		t.Run(name, func(t *testing.T) {
			arrived := make(chan struct{}, 1)
			backend := startBackend(t, func(_ http.ResponseWriter, r *http.Request) {
				arrived <- struct{}{}
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
			})
			rt := newPassiveHealthTestRuntime(t, backend.URL)
			proxy := startProxy(t, rt)

			conn, err := net.Dial("tcp", proxy.Listener.Addr().String())
			if err != nil {
				t.Fatalf("dial proxy: %v", err)
			}
			if _, err := io.WriteString(conn, rawRequest); err != nil {
				t.Fatalf("send request: %v", err)
			}
			<-arrived
			_ = conn.Close()

			eventually(t, "request to finish", func() bool { return rt.Metrics.GetTotalRequests() == 1 })
			status, _ := rt.State().BackendStatus("backend")
			if !status.IsActive() {
				t.Error("client disconnect marked the backend unhealthy")
			}
			if got := atomic.LoadUint64(&rt.Metrics.Backends.Get(backend.URL).Failures); got != 0 {
				t.Errorf("backend failures = %d, want 0", got)
			}
		})
	}
}

func TestProxyHandlerBuildsUpstreamPath(t *testing.T) {
	strip := &config.PathRoute{Path: "/api", StripPrefix: true}
	tests := []struct {
		name, base, path, want string
		route                  *config.PathRoute
	}{
		{name: "unchanged", path: "/a/b?q=1", want: "/a/b?q=1"},
		{name: "encoded slash", path: "/a%2Fb", want: "/a%2Fb"},
		{name: "strip prefix", path: "/api/users", route: strip, want: "/users"},
		{name: "strip whole path", path: "/api", route: strip, want: "/"},
		{name: "strip keeps encoded slash", path: "/api/a%2Fb", route: strip, want: "/a%2Fb"},
		{name: "strip encoded prefix", path: "/%61pi/x", route: strip, want: "/x"},
		{name: "base path", base: "/base", path: "/x?q=1", want: "/base/x?q=1"},
		{name: "base path with trailing slash", base: "/base/", path: "/x", want: "/base/x"},
		{name: "base path and strip", base: "/base", path: "/api/a%2Fb", route: strip, want: "/base/a%2Fb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.RequestURI) })
			proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL+tt.base, tt.route))

			body, err := io.ReadAll(mustProxyGet(t, proxy, tt.path).Body)
			if err != nil || string(body) != tt.want {
				t.Fatalf("backend saw %q, %v; want %q", body, err, tt.want)
			}
		})
	}
}

func TestProxyHandlerMatchesHostCaseInsensitively(t *testing.T) {
	backend := startBackend(t, func(http.ResponseWriter, *http.Request) {})
	for _, domain := range []string{"app.local", "App.Local"} {
		rt := newSingleRouteTestRuntime(t, domain, backend.URL, nil)
		for _, host := range []string{"app.local", "APP.local", "App.Local:8080", "app.local."} {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Host = host
			rec := httptest.NewRecorder()
			ProxyHandler(rt).ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("domain %q, host %q: status = %d, want 200", domain, host, rec.Code)
			}
		}
	}
}

func TestProxyHandlerDoesNotDuplicateRequestID(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	})
	proxy := startProxy(t, newSingleRouteTestRuntime(t, "app.local", backend.URL, nil))

	if got := mustProxyGet(t, proxy, "/").Header.Values("X-Request-ID"); len(got) != 1 {
		t.Fatalf("X-Request-ID values = %v, want exactly one", got)
	}
}

func TestProxyHandlerCountsEachRequestOnce(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	tests := []struct {
		name, host, backendURL string
		wantBackendFailures    uint64
	}{
		{name: "unreachable backend", host: "app.local", backendURL: "http://127.0.0.1:1", wantBackendFailures: 1},
		{name: "backend answers 500", host: "app.local", backendURL: backend.URL, wantBackendFailures: 1},
		{name: "unknown host", host: "other.local", backendURL: backend.URL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := newSingleRouteTestRuntime(t, "app.local", tt.backendURL, nil)
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Host = tt.host
			ProxyHandler(rt).ServeHTTP(httptest.NewRecorder(), req)

			if total, failed := rt.Metrics.GetTotalRequests(), rt.Metrics.GetTotalFailedRequests(); total != 1 || failed != 1 {
				t.Errorf("total = %d, failed = %d; want 1 and 1", total, failed)
			}
			if got := atomic.LoadUint64(&rt.Metrics.Backends.Get(tt.backendURL).Failures); got != tt.wantBackendFailures {
				t.Errorf("backend failures = %d, want %d", got, tt.wantBackendFailures)
			}
		})
	}
}

func TestProxyHandlerRetry(t *testing.T) {
	const deadURL = "http://127.0.0.1:1"
	tests := []struct {
		name, body string
		wantStatus int
	}{
		{name: "records the failed attempt", wantStatus: http.StatusOK},
		{name: "is skipped when the body cannot be replayed", body: "payload", wantStatus: http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			backend := startBackend(t, func(http.ResponseWriter, *http.Request) {})
			cfg := forwardingTestConfig(
				&config.BackendConfig{Id: "dead", URL: deadURL, Weight: 1, Enabled: true},
				&config.BackendConfig{Id: "alive", URL: backend.URL, Weight: 1, Enabled: true},
			)
			rt := newTestRuntime(t, cfg)
			preferOtherBackends(rt, backend.URL)

			var body io.Reader
			if tt.body != "" {
				body = strings.NewReader(tt.body)
			}
			req := httptest.NewRequest(http.MethodGet, "/", body)
			req.Host = "app.local"
			rec := httptest.NewRecorder()
			ProxyHandler(rt).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := atomic.LoadUint64(&rt.Metrics.Backends.Get(deadURL).Failures); got != 1 {
				t.Errorf("failures of the dead backend = %d, want 1", got)
			}
			if got := rt.Metrics.GetTotalRequests(); got != 1 {
				t.Errorf("total requests = %d, want 1", got)
			}
		})
	}
}

func TestProxyHandlerRetryChargesWastedTimeToFailedBackend(t *testing.T) {
	stuck := startBackend(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	fast := startBackend(t, func(http.ResponseWriter, *http.Request) {})
	rt := newTestRuntime(t, forwardingTestConfig(
		&config.BackendConfig{Id: "stuck", URL: stuck.URL, Weight: 1, Enabled: true},
		&config.BackendConfig{Id: "fast", URL: fast.URL, Weight: 1, Enabled: true},
	))
	preferOtherBackends(rt, fast.URL)
	proxy := startProxy(t, rt)

	if resp := mustProxyGet(t, proxy, "/"); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	eventually(t, "request to finish", func() bool { return rt.Metrics.GetTotalRequests() == 1 })
	stuckMs := rt.Metrics.ToBackendMetricsResponse(stuck.URL).LatencyEWMA
	fastMs := rt.Metrics.ToBackendMetricsResponse(fast.URL).LatencyEWMA
	if stuckMs < 900 || fastMs > 500 {
		t.Fatalf("latency: stuck = %.0fms, fast = %.0fms; want the timeout charged to stuck", stuckMs, fastMs)
	}
}

func TestProxyHandlerBackendFailureDuringUploadBlamesBackend(t *testing.T) {
	backend := startBackend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadFull(r.Body, make([]byte, 1))
		// Panicking would make the test server drain the upload first.
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack backend connection: %v", err)
			return
		}
		_ = conn.Close()
	})
	rt := newPassiveHealthTestRuntime(t, backend.URL)
	proxy := startProxy(t, rt)

	reader, writer := io.Pipe()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				_ = writer.Close()
				return
			case <-time.After(5 * time.Millisecond):
				if _, err := io.WriteString(writer, "chunk"); err != nil {
					return
				}
			}
		}
	}()
	start := time.Now()
	resp, err := proxyRequest(t, proxy, http.MethodPost, "/", reader)
	if err != nil {
		t.Fatalf("client did not receive the error response: %v", err)
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusBadGateway)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("error response took %v; the proxy waited for the rest of the upload", elapsed)
	}
	eventually(t, "backend failure to be recorded", func() bool {
		status, _ := rt.State().BackendStatus("backend")
		return !status.IsActive() && atomic.LoadUint64(&rt.Metrics.Backends.Get(backend.URL).Failures) == 1
	})
}

func newPassiveHealthTestRuntime(t *testing.T, backendURL string) *runtime.Runtime {
	t.Helper()
	cfg := forwardingTestConfig(&config.BackendConfig{Id: "backend", URL: backendURL, Weight: 1, Enabled: true})
	cfg.HealthCheck.Passive.Enabled = true
	cfg.HealthCheck.Thresholds.Unhealthy = 1
	return newTestRuntime(t, cfg)
}

func forwardingTestConfig(backends ...*config.BackendConfig) *config.FullConfig {
	ids := make([]string, 0, len(backends))
	for _, backend := range backends {
		ids = append(ids, backend.Id)
	}
	return &config.FullConfig{
		LoadBalancer: config.LoadBalancingConfig{Strategy: "least-connections"},
		Backends:     backends,
		HealthCheck:  testutil.DefaultHealthCheckConfig(),
		Timeouts: config.TimeoutsConfig{
			ConnectTimeoutMs:   1000,
			ResponseTimeoutMs:  1000,
			KeepAliveTimeoutMs: 1000,
			IdleConnTimeoutMs:  1000,
		},
		VirtualHosts: []config.VirtualHost{{Domain: "app.local", BackendIDs: ids}},
	}
}
