package lb

import (
	"math"
	"testing"

	"github.com/ktrubilo9/edge-proxy/internal/config"
	"github.com/ktrubilo9/edge-proxy/internal/metrics"
)

func explainTestBackends(weights ...int32) (*metrics.Metrics, []*config.BackendConfig) {
	m := metrics.NewMetrics()
	backends := make([]*config.BackendConfig, 0, len(weights))
	for i, weight := range weights {
		id := string(rune('a' + i))
		m.Backends.Register(id)
		backends = append(backends, &config.BackendConfig{Id: id, URL: id, Weight: weight, Enabled: true})
	}
	return m, backends
}

// The reported probabilities are only useful if they match actual behavior.
func TestExplainedProbabilitiesMatchChoices(t *testing.T) {
	m, backends := explainTestBackends(1, 3, 1)
	m.IncrementActiveConnections("c")
	for name, balancer := range map[string]LoadBalancer{
		"least-connections": NewLeastConnections(m),
		"random-two":        NewRandomTwo(m),
		// A high temperature keeps more than one backend in play.
		"adaptive": func() LoadBalancer { a := NewAdaptiveLB(m); a.temperature = 50; return a }(),
	} {
		t.Run(name, func(t *testing.T) {
			const picks = 20000
			counts := make(map[string]int)
			var candidates []Candidate
			for range picks {
				backend, considered, err := Choose(balancer, backends)
				if err != nil {
					t.Fatalf("choose: %v", err)
				}
				counts[backend.Id]++
				candidates = considered
			}
			if len(candidates) != len(backends) {
				t.Fatalf("candidates = %d, want %d", len(candidates), len(backends))
			}
			var sum float64
			for _, c := range candidates {
				sum += c.Probability
				if share := float64(counts[c.BackendID]) / picks; math.Abs(share-c.Probability) > 0.02 {
					t.Errorf("%s: chosen in %.3f of picks, reported probability %.3f", c.BackendID, share, c.Probability)
				}
			}
			if math.Abs(sum-1) > 1e-9 {
				t.Errorf("probabilities add up to %v", sum)
			}
		})
	}
}

func TestExplanationContainsOnlyUsedSignals(t *testing.T) {
	m, backends := explainTestBackends(1)
	metrics.StoreFloat64Bits(&m.Backends.Get("a").CpuPercentBits, 40)
	m.IncrementActiveConnections("a")

	_, candidates, _ := Choose(NewAdaptiveLB(m), backends)
	if s := candidates[0].Signals; s.ActiveConnections != 1 || s.CPUPercent == nil || *s.CPUPercent != 40 {
		t.Errorf("adaptive signals = %+v", s)
	}
	_, candidates, _ = Choose(NewLeastConnections(m), backends)
	if s := candidates[0].Signals; s.ActiveConnections != 1 || s.CPUPercent != nil || s.LatencyMs != nil {
		t.Errorf("least-connections signals = %+v", s)
	}
}

func BenchmarkChoose(b *testing.B) {
	m, backends := explainTestBackends(1, 1, 1)
	for name, balancer := range map[string]LoadBalancer{"least-connections": NewLeastConnections(m), "adaptive": NewAdaptiveLB(m)} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _, _ = Choose(balancer, backends)
			}
		})
	}
}
