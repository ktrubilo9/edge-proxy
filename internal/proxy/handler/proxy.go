package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ktrubilo9/edge-proxy/internal/config"
	"github.com/ktrubilo9/edge-proxy/internal/decision"
	"github.com/ktrubilo9/edge-proxy/internal/lb"
	"github.com/ktrubilo9/edge-proxy/internal/logger"
	"github.com/ktrubilo9/edge-proxy/internal/proxy/runtime"
)

// statusClientClosedRequest is the non-standard code nginx uses for a client that
// gave up before the response was ready. It only reaches logs and metrics.
const statusClientClosedRequest = 499

// errClientGone marks failures caused by the client, which must not count
// against the backend.
var errClientGone = errors.New("client closed the request")

func ProxyHandler(state *runtime.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// Deferred so that aborted responses, which end in a panic, count as well.
		defer func() {
			state.Metrics.RequestDuration.Observe(time.Since(start))
		}()
		state.Metrics.HTTP.RecordMethod(r.Method)
		current := state.State()
		snapshot := current.Snapshot
		originalPath := r.URL.Path
		requestID := ensureRequestID(w, r)

		host := config.NormalizeHost(r.Host)

		var targetBackends []string
		var pathRoute *config.PathRoute
		backendsFrom := "" // path of the route that targetBackends belong to
		longestPathMatch := -1
		vhost := snapshot.VirtualHostForHost(r.Host)
		if vhost != nil {
			targetBackends = vhost.BackendIDs
			// Prefer the longest matching route so specific prefixes beat broader catch-all routes.
			for i := range vhost.PathRoutes {
				pr := &vhost.PathRoutes[i]
				if pathRouteMatches(r.URL.Path, pr.Path) && len(pr.Path) > longestPathMatch {
					pathRoute = pr
					longestPathMatch = len(pr.Path)
					// Without backends of its own, a route uses those of the virtual
					// host, not those of a shorter route that matched before.
					targetBackends, backendsFrom = vhost.BackendIDs, ""
					if len(pr.BackendIDs) > 0 {
						targetBackends, backendsFrom = pr.BackendIDs, pr.Path
					}
				}
			}
		}

		logAndReturn := func(statusCode int, responseMsg string, backendURL string, fields map[string]interface{}, err error) {
			duration := time.Since(start)
			if fields == nil {
				fields = make(map[string]interface{})
			}
			fields["host"] = host
			fields["duration_ms"] = duration.Milliseconds()

			fields["status_code"] = statusCode
			fields["backend_url"] = backendURL
			fields["response_message"] = responseMsg
			fields["error_message"] = err
			if statusCode >= 500 {
				logger.Error("Proxy request failed with 5xx", fields)
			} else if statusCode >= 400 {
				logger.Warn("Proxy request failed with 4xx", fields)
			} else {
				logger.Info("Proxy request succeeded", fields)
			}

			state.Metrics.HTTP.RecordStatusCode(statusCode)
			http.Error(w, responseMsg, statusCode)
		}

		// reject answers requests that never reached a backend.
		reject := func(statusCode int, responseMsg string) {
			state.Metrics.RecordRejectedRequest()
			logAndReturn(statusCode, responseMsg, "", nil, nil)
		}

		if isUpgradeRequest(r.Header) {
			reject(http.StatusNotImplemented, "HTTP protocol upgrades are not supported")
			return
		}

		if vhost == nil || len(targetBackends) == 0 {
			reject(http.StatusForbidden, "Unknown host")
			return
		}

		routing := decision.Decision{
			RequestID: requestID,
			Method:    r.Method,
			Host:      vhost.Domain,
			Strategy:  snapshot.Raw.LoadBalancer.Strategy,
		}
		if pathRoute != nil {
			routing.Route = pathRoute.Path
		}

		trialReq := joinTrial(current, r, vhost, backendsFrom, start)
		trialReq.describe(&routing)
		// Deferred so that aborted responses, which end in a panic, count as well.
		defer trialReq.record()

		var backends, rescuers []*config.BackendConfig
		if trialReq.usesTrialBackends() {
			backends, routing.Excluded = availableBackends(current, trialReq.run.TrialBackendIDs)
			// The current backends step in if those of the trial cannot answer.
			var excluded []decision.Excluded
			rescuers, excluded = availableBackends(current, targetBackends)
			if len(backends) == 0 {
				trialReq.observe(decision.NoBackend, "", 0, 0)
				backends, rescuers = rescuers, nil
				routing.Excluded = append(routing.Excluded, excluded...)
			}
		} else {
			backends, routing.Excluded = availableBackends(current, targetBackends)
		}

		if len(backends) == 0 {
			trialReq.observe(decision.NoBackend, "", 0, 0)
			routing.Time = time.Now()
			routing.Attempt = 1
			routing.Outcome = decision.NoBackend
			state.Decisions.Add(routing)
			reject(http.StatusServiceUnavailable, "No active backends available")
			return
		}

		var requestSize int64
		if r.ContentLength > 0 {
			requestSize = r.ContentLength
			state.Metrics.RecordRequestSize(requestSize)
		}

		fields := make(map[string]interface{})
		fields["host"] = host
		fields["request_id"] = requestID
		fields["request_size"] = requestSize
		if pathRoute != nil {
			fields["path_route"] = pathRoute.Path
			fields["strip_prefix"] = pathRoute.StripPrefix
		}

		var upload *clientBody
		if hasBody(r) {
			upload = &clientBody{body: r.Body, controller: http.NewResponseController(w)}
			defer func() {
				_ = upload.Close()
			}()
		}

		resp, backend, latency, err := executeProxyRequest(state, current, r, upload, pathRoute, host, requestID, backends, rescuers, routing, trialReq)
		if upload != nil {
			upload.closeUnfinishedUpload(w.Header())
		}
		duration := time.Since(start)
		fields["duration_ms"] = duration.Milliseconds()
		latencyMs := durationMs(latency)

		if errors.Is(err, errClientGone) {
			fields["error_type"] = "client_closed"
			fields["error_details"] = err.Error()
			if backend != nil {
				fields["attempted_backend"] = backend.URL
				state.Metrics.RecordRequestCanceled(backend.URL)
			}
			logAndReturn(statusClientClosedRequest, "Client closed request", "", fields, err)
			return
		}
		if err != nil {
			statusCode := http.StatusBadGateway
			responseMessage := "Backend error"
			fields["error_type"] = "upstream_request"
			if errors.Is(err, lb.ErrNoAvailableBackend) {
				statusCode = http.StatusServiceUnavailable
				responseMessage = "No available backend"
				fields["error_type"] = "backend_selection"
			}
			fields["error_details"] = err.Error()
			var netErr net.Error
			if errors.As(err, &netErr) {
				fields["timeout"] = netErr.Timeout()
			}
			if backend != nil {
				fields["attempted_backend"] = backend.URL
				state.Metrics.RecordRequestEnd(backend.URL, latencyMs, true, int32(statusCode))
			} else {
				state.Metrics.RecordRejectedRequest()
			}
			logAndReturn(statusCode, responseMessage, "", fields, err)
			return
		}
		defer func() {
			_ = resp.Body.Close()
		}()
		state.Metrics.HTTP.RecordStatusCode(resp.StatusCode)

		// Filter only the upstream header map before copying it. The response
		// writer already contains proxy-owned headers such as X-Request-ID.
		blocked := removeHopByHopHeaders(resp.Header)
		resp.Header.Del("X-Request-ID")
		for k, v := range resp.Header {
			for _, vv := range v {
				w.Header().Add(k, vv)
			}
		}
		announced := blocked.announceTrailers(w.Header(), resp.Trailer)
		if len(announced) > 0 && r.Method != http.MethodHead {
			// HTTP/1.1 needs chunked framing for trailers. HEAD has no body
			// and its Content-Length describes the corresponding GET.
			w.Header().Del("Content-Length")
		}
		w.WriteHeader(resp.StatusCode)

		responseSize, readErr, writeErr := copyResponse(w, resp)
		fields["backend_latency_ms"] = latency.Milliseconds()
		duration = time.Since(start)
		fields["duration_ms"] = duration.Milliseconds()
		state.Metrics.RecordResponseSize(responseSize)
		fields["response_size"] = responseSize
		fields["status"] = resp.StatusCode
		fields["backend_url"] = backend.URL

		if writeErr != nil || (readErr != nil && r.Context().Err() != nil) {
			fields["error_type"] = "client_closed"
			trialReq.clientLeft()
			state.Metrics.RecordRequestCanceled(backend.URL)
			logger.Info("Client disconnected before the response was complete", fields)
			return
		}
		if readErr != nil {
			fields["error_type"] = "upstream_body"
			fields["error"] = readErr.Error()
			trialReq.bodyBroken()
			state.Metrics.RecordRequestEnd(backend.URL, latencyMs, true, http.StatusBadGateway)
			logger.Error("Backend response ended early after headers were sent", fields)
			// The status line is already on the wire. Returning normally would
			// end the response cleanly and pass truncated data off as complete,
			// so drop the connection instead.
			panic(http.ErrAbortHandler)
		}
		if len(resp.Trailer) > 0 {
			blocked.copyTrailers(w.Header(), resp.Trailer, announced)
		}

		// Latency is the time until the backend's headers arrived. Including the
		// body would make backends that serve large files look slow.
		state.Metrics.RecordRequestEnd(backend.URL, latencyMs, resp.StatusCode >= http.StatusInternalServerError, int32(resp.StatusCode))
		logger.LogRequest(start, "", r.Method, originalPath, resp.StatusCode, backend.URL, duration, "", fields)
	}
}

// availableBackends returns the enabled and healthy backends, and why the others
// were left out.
func availableBackends(current *runtime.RuntimeState, ids []string) (available []*config.BackendConfig, excluded []decision.Excluded) {
	for _, id := range ids {
		b := current.Snapshot.BackendsById[id]
		if b == nil {
			continue
		}
		if !b.Enabled {
			excluded = append(excluded, decision.Excluded{BackendID: b.Id, Reason: decision.Disabled})
			continue
		}
		if status, ok := current.BackendStatus(b.Id); ok && status.IsActive() {
			available = append(available, b)
		} else {
			excluded = append(excluded, decision.Excluded{BackendID: b.Id, Reason: decision.Unhealthy})
		}
	}
	return available, excluded
}

func pathRouteMatches(requestPath string, routePath string) bool {
	if routePath == "/" {
		return strings.HasPrefix(requestPath, "/")
	}
	// Prefixes match path segments, not arbitrary strings: /api must not route
	// /apiv2. This also keeps route selection stable as more prefixes are added.
	return requestPath == routePath || strings.HasPrefix(requestPath, routePath+"/")
}

func ensureRequestID(w http.ResponseWriter, r *http.Request) string {
	requestID := r.Header.Get("X-Request-ID")
	if requestID == "" {
		requestID = newRequestID()
		r.Header.Set("X-Request-ID", requestID)
	}
	w.Header().Set("X-Request-ID", requestID)
	return requestID
}

func newRequestID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("20060102150405.000000000")))
	}
	return hex.EncodeToString(buf)
}

// executeProxyRequest returns the response together with the backend that gave the
// final result and how long that backend took. Time lost on an earlier attempt is
// charged to the backend that failed. If rescuers are given, they serve the retry
// instead of the remaining backends.
func executeProxyRequest(
	state *runtime.Runtime,
	current *runtime.RuntimeState,
	original *http.Request,
	upload *clientBody,
	pathRoute *config.PathRoute,
	host string,
	requestID string,
	backends []*config.BackendConfig,
	rescuers []*config.BackendConfig,
	routing decision.Decision,
	trialReq *trialRequest,
) (*http.Response, *config.BackendConfig, time.Duration, error) {
	retryable := isRetryableRequest(original)
	candidates := append([]*config.BackendConfig(nil), backends...)
	var lastErr error
	var lastBackend *config.BackendConfig
	var latency time.Duration

	for attempt := 0; len(candidates) > 0; attempt++ {
		attemptStart := time.Now()
		routing.Time = attemptStart
		routing.Attempt = attempt + 1

		backend, considered, err := lb.Choose(current.LoadBalancer, candidates)
		routing.Candidates = considered
		if err != nil {
			routing.Outcome = decision.NoBackend
			trialReq.observe(routing.Outcome, "", 0, 0)
			state.Decisions.Add(routing)
			return nil, lastBackend, latency, fmt.Errorf("select backend: %w", err)
		}
		if backend == nil {
			return nil, lastBackend, latency, errors.New(
				"load balancer returned nil backend without an error",
			)
		}
		lastBackend = backend

		resp, err := doProxyRequest(state, current, original, upload, pathRoute, host, requestID, backend)
		latency = time.Since(attemptStart)

		routing.BackendID = backend.Id
		routing.Latency = latency
		routing.Outcome, routing.StatusCode = attemptOutcome(resp, err)
		trialReq.observe(routing.Outcome, backend.Id, routing.StatusCode, latency)
		state.Decisions.Add(routing)
		if err == nil {
			return resp, backend, latency, nil
		}

		lastErr = err
		if !retryable || attempt > 0 || errors.Is(err, errClientGone) {
			break
		}

		// A retry is allowed only when the request can be replayed safely. Remove
		// the failed peer so the load balancer cannot select it twice.
		if len(rescuers) > 0 {
			candidates = rescuers
		}
		candidates = filterOutBackend(candidates, backend.Id)
		if len(candidates) == 0 {
			break
		}
		// A new slice, because the recorded decision still uses the old one.
		routing.Excluded = append(slices.Clone(routing.Excluded), decision.Excluded{BackendID: backend.Id, Reason: decision.AlreadyTried})
		routing.BackendID, routing.StatusCode, routing.Latency = "", 0, 0

		// The final attempt is recorded with the request. Record this one here, or
		// a successful retry would hide the failure from the load balancer.
		state.Metrics.RecordBackendResult(backend.URL, durationMs(latency), true, http.StatusBadGateway)

		logger.Warn("Retrying request on alternate backend", map[string]interface{}{
			"request_id":     requestID,
			"failed_backend": backend.URL,
			"host":           host,
			"path":           original.URL.Path,
			"method":         original.Method,
			"error":          err.Error(),
		})
	}

	return nil, lastBackend, latency, lastErr
}

func attemptOutcome(resp *http.Response, err error) (decision.Outcome, int) {
	var netErr net.Error
	switch {
	case err == nil:
		return decision.Responded, resp.StatusCode
	case errors.Is(err, errClientGone):
		return decision.ClientGone, 0
	case errors.As(err, &netErr) && netErr.Timeout():
		return decision.TimedOut, 0
	default:
		return decision.Failed, 0
	}
}

func durationMs(d time.Duration) float64 {
	return float64(d.Nanoseconds()) / 1e6
}

func doProxyRequest(
	state *runtime.Runtime,
	current *runtime.RuntimeState,
	original *http.Request,
	upload *clientBody,
	pathRoute *config.PathRoute,
	host string,
	requestID string,
	backend *config.BackendConfig,
) (*http.Response, error) {
	targetURL, err := url.Parse(backend.URL)
	if err != nil {
		return nil, err
	}
	requestURL, err := upstreamURL(targetURL, original.URL, pathRoute)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancelCause(original.Context())
	responseTimeout := time.Duration(current.Snapshot.Raw.Timeouts.ResponseTimeoutMs) * time.Millisecond
	watchdog := newUpstreamWatchdog(responseTimeout, cancel)

	// Clone preserves the inbound request for a possible retry.
	req := original.Clone(ctx)
	if upload != nil {
		upload.watchdog = watchdog
		req.Body = upload
	}

	// ClientIPResolver has already replaced any untrusted forwarding chain with
	// one resolved address. Preserve that value while filtering client headers.
	forwardedFor := clientAddress(original)
	removeHopByHopHeaders(req.Header)
	// Request.Clone also copies connection framing stored outside Header.
	// Reset it so the upstream transport chooses framing for its own connection.
	req.Close = false
	req.TransferEncoding = nil
	req.Trailer = nil

	req.URL = requestURL
	req.RequestURI = ""
	req.Host = targetURL.Host
	req.Header.Set("X-Request-ID", requestID)
	req.Header.Set("X-Forwarded-Host", host)
	req.Header.Set("X-Forwarded-Proto", forwardedProto(original))
	req.Header.Set("X-Forwarded-For", forwardedFor)

	state.Metrics.IncrementActiveConnections(backend.URL)

	// Use the transport directly. http.Client would follow redirects, hiding them
	// from the client and letting a backend make the proxy fetch arbitrary URLs.
	resp, err := current.HTTPClient.Transport.RoundTrip(req)
	if err != nil {
		timedOut := isUpstreamTimeout(ctx)
		watchdog.stop()
		state.Metrics.DecrementActiveConnections(backend.URL)

		if original.Context().Err() != nil || (upload != nil && upload.failed.Load()) {
			return nil, fmt.Errorf("%w: %w", errClientGone, err)
		}
		if timedOut {
			err = upstreamTimeoutError{}
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			state.Metrics.RecordTimeout(backend.URL)
		}
		recordPassiveHealth(current, backend, nil, err)
		return nil, err
	}

	watchdog.disarm()
	resp.Body = &upstreamBody{
		ReadCloser: resp.Body,
		ctx:        ctx,
		watchdog:   watchdog,
		release:    func() { state.Metrics.DecrementActiveConnections(backend.URL) },
	}
	recordPassiveHealth(current, backend, resp, nil)
	return resp, nil
}

func recordPassiveHealth(
	current *runtime.RuntimeState,
	backend *config.BackendConfig,
	resp *http.Response,
	requestErr error,
) {
	healthCfg := current.Snapshot.Raw.HealthCheck
	if !healthCfg.Enabled || !healthCfg.Passive.Enabled {
		return
	}

	healthy := requestErr == nil && resp != nil && resp.StatusCode < http.StatusInternalServerError
	resultErr := requestErr
	if resultErr == nil && !healthy && resp != nil {
		resultErr = fmt.Errorf("backend returned status %d", resp.StatusCode)
	}

	status, ok := current.BackendStatus(backend.Id)
	if !ok {
		return
	}
	if status.ApplyPassiveResult(healthy, resultErr, healthCfg.Thresholds, time.Now()) {
		logger.Info("Passive health changed backend status", map[string]interface{}{
			"backend": backend.URL,
			"healthy": healthy,
		})
	}
}

// isRetryableRequest allows a retry only for safe methods without a body. A
// server-side request body is a one-shot stream, and the failed attempt may have
// consumed part of it.
func isRetryableRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return !hasBody(r)
	default:
		return false
	}
}

func hasBody(r *http.Request) bool {
	return r.Body != nil && r.Body != http.NoBody
}

func filterOutBackend(backends []*config.BackendConfig, targetID string) []*config.BackendConfig {
	filtered := backends[:0]
	for _, backend := range backends {
		if backend.Id != targetID {
			filtered = append(filtered, backend)
		}
	}
	return filtered
}

func forwardedProto(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}
