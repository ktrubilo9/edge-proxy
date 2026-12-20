package middleware

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ktrubilo9/edge-proxy/internal/config"
	"github.com/ktrubilo9/edge-proxy/internal/proxy/runtime"
	"github.com/ktrubilo9/edge-proxy/internal/ratelimit"
)

type RateLimitMiddleware struct {
	state     *runtime.Runtime
	clientIPs *ClientIPResolver

	mu       sync.RWMutex
	limiters map[string]domainLimiter
}

// domainLimiter remembers the settings its limiter was built from, so that a
// changed policy is noticed however the change was made.
type domainLimiter struct {
	settings config.RateLimitingConfig
	limiter  *ratelimit.RateLimiter
}

func NewRateLimitMiddleware(state *runtime.Runtime, clientIPs *ClientIPResolver) *RateLimitMiddleware {
	if clientIPs == nil {
		clientIPs, _ = NewClientIPResolver("")
	}
	return &RateLimitMiddleware{
		state:     state,
		clientIPs: clientIPs,
		limiters:  make(map[string]domainLimiter),
	}
}

func (rl *RateLimitMiddleware) limiterFor(snapshot *config.Snapshot, domain string, settings config.RateLimitingConfig) *ratelimit.RateLimiter {
	rl.mu.RLock()
	current, exists := rl.limiters[domain]
	rl.mu.RUnlock()
	if exists && current.settings == settings {
		return current.limiter
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Another request may have replaced the limiter in the meantime.
	current, exists = rl.limiters[domain]
	if exists && current.settings == settings {
		return current.limiter
	}
	if exists {
		current.limiter.Stop()
	}

	// This path only runs after a configuration change, which makes it a cheap
	// place to drop limiters of virtual hosts that no longer exist.
	for name, stale := range rl.limiters {
		if snapshot.VHostsByDomain[name] == nil {
			stale.limiter.Stop()
			delete(rl.limiters, name)
		}
	}

	limiter := ratelimit.NewRateLimiter(
		settings.RatePerIP,
		settings.Burst,
		time.Duration(settings.WindowSec)*time.Second,
	)
	rl.limiters[domain] = domainLimiter{settings: settings, limiter: limiter}
	return limiter
}

func (rl *RateLimitMiddleware) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snapshot := rl.state.State().Snapshot
		vhost := snapshot.VirtualHostForHost(r.Host)
		if vhost == nil {
			next.ServeHTTP(w, r)
			return
		}
		policy := snapshot.PoliciesById[vhost.SecurityPolicyID]
		if policy == nil || !policy.RateLimiting.Enabled {
			next.ServeHTTP(w, r)
			return
		}
		settings := policy.RateLimiting

		// Key by the configured domain so that variants of the Host header share
		// one limiter.
		limiter := rl.limiterFor(snapshot, config.NormalizeHost(vhost.Domain), settings)
		if allowed, retryAfter := limiter.AllowWithRetryAfter(rl.clientIPs.Resolve(r)); !allowed {
			rl.state.Metrics.RecordRateLimitBlock()
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(int(settings.RatePerIP)))
			w.Header().Set("X-RateLimit-Window", strconv.Itoa(int(settings.WindowSec)))
			w.Header().Set("X-RateLimit-Blocked", "true")
			w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter/time.Second)))
			http.Error(w, "Too many requests", http.StatusTooManyRequests)
			return
		}
		rl.state.Metrics.RecordRateLimitAllow()

		next.ServeHTTP(w, r)
	})
}
