package lb

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/metrics"
)

// Backend usage is collected every few seconds. A balancer that trusts it more
// than the live connection count sends everything to the backend that looked
// idle at the last reading, while the others have nothing to do.
func TestAdaptiveLBDoesNotHerdOnStaleUsage(t *testing.T) {
	tests := []struct {
		name  string
		speed []float64 // capacity left for requests, in cores
	}{
		{name: "equal backends", speed: []float64{1, 1, 1}},
		{name: "one overloaded backend", speed: []float64{1, 1, 0.3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, backends := newTestBackends(1, 1, 1)
			got := simulateStaleUsage(t, m, NewAdaptiveLB(m), backends, tt.speed)
			m, backends = newTestBackends(1, 1, 1)
			baseline := simulateStaleUsage(t, m, NewLeastConnections(m), backends, tt.speed)

			if got.completed < baseline.completed*0.9 {
				t.Errorf("completed %.0f requests, want at least 90%% of the %.0f of least-connections", got.completed, baseline.completed)
			}
			if got.busiestShare > 0.55 {
				t.Errorf("busiest backend held %.0f%% of connections on average, want at most 55%%", got.busiestShare*100)
			}
		})
	}
}

type staleUsageResult struct {
	completed    float64
	busiestShare float64
}

// simulateStaleUsage runs a closed loop of 60 clients for 30 simulated seconds.
// Each backend divides its capacity evenly between its requests, which need one
// millisecond of a core on average. Backends slower than one core are kept busy
// by other work.
func simulateStaleUsage(t *testing.T, m *metrics.Metrics, balancer LoadBalancer, backends []*config.BackendConfig, speed []float64) staleUsageResult {
	t.Helper()
	const (
		clients       = 60
		durationMs    = 30_000
		collectEvery  = 5_000
		usageWindowMs = 200
		sampleEvery   = 500
	)
	type request struct{ workLeft, startedAt float64 }

	running := make(map[string][]request)
	busyMs := make(map[string]float64) // within the current usage window
	var now, completed, shareSum, samples float64

	send := func() {
		backend, err := balancer.Next(backends)
		if err != nil {
			t.Fatalf("select backend: %v", err)
		}
		running[backend.URL] = append(running[backend.URL], request{workLeft: 0.5 + rand.Float64(), startedAt: now})
		m.IncrementActiveConnections(backend.URL)
	}
	for range clients {
		send()
	}

	nextSample, nextWindow, nextCollect := float64(sampleEvery), float64(collectEvery-usageWindowMs), float64(collectEvery)
	for now < durationMs {
		// Advance to the next finished request or timer, whichever comes first.
		step, finishedURL, finishedIndex := min(nextSample, nextWindow, nextCollect)-now, "", 0
		for i, backend := range backends {
			requests := running[backend.URL]
			for k, r := range requests {
				if left := r.workLeft * float64(len(requests)) / speed[i]; left < step {
					step, finishedURL, finishedIndex = left, backend.URL, k
				}
			}
		}
		now += step
		for i, backend := range backends {
			requests := running[backend.URL]
			for k := range requests {
				requests[k].workLeft -= step * speed[i] / float64(len(requests))
			}
			if len(requests) > 0 || speed[i] < 1 {
				busyMs[backend.URL] += step
			}
		}

		switch {
		case finishedURL != "":
			requests := running[finishedURL]
			latency := now - requests[finishedIndex].startedAt
			running[finishedURL] = append(requests[:finishedIndex], requests[finishedIndex+1:]...)
			m.DecrementActiveConnections(finishedURL)
			m.RecordRequestEnd(finishedURL, latency, false, 200)
			completed++
			send()
		case now >= nextCollect:
			nextCollect += collectEvery
			for _, backend := range backends {
				percent := math.Min(busyMs[backend.URL]/usageWindowMs*100, 100)
				metrics.StoreFloat64Bits(&m.Backends.Get(backend.URL).CpuPercentBits, percent)
			}
		case now >= nextWindow:
			nextWindow += collectEvery
			clear(busyMs)
		default:
			nextSample += sampleEvery
			busiest := 0
			for _, requests := range running {
				busiest = max(busiest, len(requests))
			}
			shareSum += float64(busiest) / clients
			samples++
		}
	}
	return staleUsageResult{completed: completed, busiestShare: shareSum / samples}
}
