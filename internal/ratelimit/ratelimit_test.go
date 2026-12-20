package ratelimit

import (
	"testing"
	"testing/synctest"
	"time"
)

func countAllowed(limiter *RateLimiter, ip string, attempts int) int {
	allowed := 0
	for range attempts {
		if limiter.Allow(ip) {
			allowed++
		}
	}
	return allowed
}

func TestRateLimiterCountsRequestsPerWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limiter := NewRateLimiter(60, 10, time.Minute)
		defer limiter.Stop()

		if got := countAllowed(limiter, "client", 100); got != 10 {
			t.Errorf("initial burst allowed %d requests, want 10", got)
		}
		time.Sleep(5 * time.Second)
		if got := countAllowed(limiter, "client", 100); got != 5 {
			t.Errorf("allowed %d requests after 5s at 60 per minute, want 5", got)
		}
		if got := countAllowed(limiter, "other client", 100); got != 10 {
			t.Errorf("other client was allowed %d requests, want its own burst of 10", got)
		}
	})
}

func TestRateLimiterCleanupDoesNotRefillBuckets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// One request every six minutes: after 15 minutes only two are earned.
		limiter := NewRateLimiter(10, 10, time.Hour)
		defer limiter.Stop()

		countAllowed(limiter, "client", 100)
		time.Sleep(15 * time.Minute)
		if got := countAllowed(limiter, "client", 100); got != 2 {
			t.Errorf("allowed %d requests after 15 minutes, want 2", got)
		}

		time.Sleep(2 * time.Hour)
		synctest.Wait()
		limiter.mu.Lock()
		defer limiter.mu.Unlock()
		if len(limiter.limits) != 0 {
			t.Errorf("%d refilled buckets were kept, want 0", len(limiter.limits))
		}
	})
}

func TestRetryAfterWaitIsEnough(t *testing.T) {
	tests := []struct {
		name            string
		requests, burst int32
		window          time.Duration
		want            time.Duration
	}{
		{"one per second", 60, 10, time.Minute, time.Second},
		{"one per 60 seconds", 1, 1, time.Minute, time.Minute},
		{"three per 10 seconds", 3, 1, 10 * time.Second, 4 * time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limiter := NewRateLimiter(tc.requests, tc.burst, tc.window)
				defer limiter.Stop()

				countAllowed(limiter, "client", int(tc.burst))
				allowed, retryAfter := limiter.AllowWithRetryAfter("client")
				if allowed {
					t.Fatal("request after the burst was allowed, want blocked")
				}
				if retryAfter != tc.want {
					t.Errorf("retryAfter = %v, want %v", retryAfter, tc.want)
				}

				// Probing early would itself spend the token, so only the wait is checked.
				time.Sleep(retryAfter)
				if allowed, _ := limiter.AllowWithRetryAfter("client"); !allowed {
					t.Error("request after waiting retryAfter was blocked")
				}
			})
		})
	}
}

func TestRetryAfterIsZeroWhenAllowed(t *testing.T) {
	limiter := NewRateLimiter(60, 2, time.Minute)
	defer limiter.Stop()

	if allowed, retryAfter := limiter.AllowWithRetryAfter("client"); !allowed || retryAfter != 0 {
		t.Errorf("AllowWithRetryAfter = %v, %v; want true, 0", allowed, retryAfter)
	}
}
