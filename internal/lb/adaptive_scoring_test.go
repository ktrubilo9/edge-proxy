package lb

import (
	"container/heap"
	"math/rand/v2"
	"testing"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/metrics"
)

func newTestBackends(weights ...int32) (*metrics.Metrics, []*config.BackendConfig) {
	m := metrics.NewMetrics()
	backends := make([]*config.BackendConfig, 0, len(weights))
	for i, weight := range weights {
		id := string(rune('a' + i))
		m.Backends.Register(id)
		backends = append(backends, &config.BackendConfig{Id: id, URL: id, Weight: weight, Enabled: true})
	}
	return m, backends
}

func countPicks(t *testing.T, balancer LoadBalancer, backends []*config.BackendConfig, picks int) map[string]int {
	t.Helper()
	counts := make(map[string]int)
	for range picks {
		backend, err := balancer.Next(backends)
		if err != nil {
			t.Fatalf("select backend: %v", err)
		}
		counts[backend.Id]++
	}
	return counts
}

func TestAdaptiveLBHighWeightsDoNotOverflow(t *testing.T) {
	m, backends := newTestBackends(10, 10)
	counts := countPicks(t, NewAdaptiveLB(m), backends, 2000)
	if counts["a"] < 800 || counts["b"] < 800 {
		t.Errorf("equal backends with weight 10 were picked unevenly: %v", counts)
	}

	m, backends = newTestBackends(10, 5)
	counts = countPicks(t, NewAdaptiveLB(m), backends, 2000)
	if counts["a"] <= counts["b"] {
		t.Errorf("weight 10 was picked less often than weight 5: %v", counts)
	}
}

func TestAdaptiveLBReadsResourceUsageAsPercent(t *testing.T) {
	for _, resource := range []string{"cpu", "memory"} {
		m, backends := newTestBackends(1, 1)
		for id, percent := range map[string]float64{"a": 5, "b": 95} {
			bm := m.Backends.Get(id)
			field := &bm.CpuPercentBits
			if resource == "memory" {
				field = &bm.MemoryPercentBits
			}
			metrics.StoreFloat64Bits(field, percent)
		}
		counts := countPicks(t, NewAdaptiveLB(m), backends, 2000)
		if counts["a"] < 1900 {
			t.Errorf("%s: backend at 5%% was not preferred over 95%%: %v", resource, counts)
		}
	}
}

// TestAdaptiveLBAvoidsOverloadedBackend simulates 150 closed-loop clients and
// three backends, one of which is 20 times slower and reports 95% CPU.
func TestAdaptiveLBAvoidsOverloadedBackend(t *testing.T) {
	const (
		clients  = 150
		requests = 30000
	)
	m, backends := newTestBackends(1, 1, 1)
	serviceMs := map[string]float64{"a": 5, "b": 5, "c": 100}
	for id, percent := range map[string]float64{"a": 30, "b": 30, "c": 95} {
		metrics.StoreFloat64Bits(&m.Backends.Get(id).CpuPercentBits, percent)
	}

	balancer := NewAdaptiveLB(m)
	counts := make(map[string]int)
	var pending completionQueue
	send := func(now float64) {
		backend, err := balancer.Next(backends)
		if err != nil {
			t.Fatalf("select backend: %v", err)
		}
		counts[backend.Id]++
		m.IncrementActiveConnections(backend.URL)
		latency := serviceMs[backend.Id] * (0.5 + rand.Float64())
		heap.Push(&pending, completion{at: now + latency, latency: latency, url: backend.URL})
	}

	for range clients {
		send(0)
	}
	for range requests - clients {
		done := heap.Pop(&pending).(completion)
		m.DecrementActiveConnections(done.url)
		m.RecordRequestEnd(done.url, done.latency, false, 200)
		send(done.at)
	}

	if share := float64(counts["c"]) / requests; share > 0.05 {
		t.Errorf("overloaded backend received %.1f%% of requests, want at most 5%%: %v", share*100, counts)
	}
}

type completion struct {
	at, latency float64
	url         string
}

type completionQueue []completion

func (q completionQueue) Len() int           { return len(q) }
func (q completionQueue) Less(i, j int) bool { return q[i].at < q[j].at }
func (q completionQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *completionQueue) Push(x any)        { *q = append(*q, x.(completion)) }
func (q *completionQueue) Pop() any {
	old := *q
	last := old[len(old)-1]
	*q = old[:len(old)-1]
	return last
}
