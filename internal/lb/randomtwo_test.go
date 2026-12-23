package lb

import (
	"math"
	"testing"

	"github.com/ktrubilo9/edge-proxy/internal/config"
)

func TestRandomTwoNoAvailableBackend(t *testing.T) {
	m, _ := newTestBackends(1)
	cases := [][]*config.BackendConfig{
		nil,
		{{Id: "off", URL: "off", Enabled: false}},
		{{Id: "missing", URL: "missing", Enabled: true}},
	}
	balancer := NewRandomTwo(m)
	for _, backends := range cases {
		backend, candidates, err := balancer.NextExplained(backends)
		if backend != nil || candidates != nil || err != ErrNoAvailableBackend {
			t.Fatalf("NextExplained(%v) = %v, %v, %v", backends, backend, candidates, err)
		}
	}
}

func TestRandomTwoSingleBackend(t *testing.T) {
	m, backends := newTestBackends(4)
	m.IncrementActiveConnections("a")
	backend, candidates, err := NewRandomTwo(m).NextExplained(backends)
	if err != nil || backend.Id != "a" {
		t.Fatalf("got %v, %v", backend, err)
	}
	if len(candidates) != 1 || candidates[0].Probability != 1 || candidates[0].Score != 1 {
		t.Fatalf("candidates = %+v", candidates)
	}
}

func TestRandomTwoIgnoresWeightWhenComparing(t *testing.T) {
	m, backends := newTestBackends(1, 50)
	for range 8 {
		m.IncrementActiveConnections("b")
	}
	const picks = 200
	counts := countPicks(t, NewRandomTwo(m), backends, picks)
	if counts["a"] != picks {
		t.Fatalf("idle backend was not always chosen: %v", counts)
	}
}

func TestRandomTwoProbabilitiesMatchChoices(t *testing.T) {
	m, backends := explainTestBackends(1, 3, 1)
	m.IncrementActiveConnections("c")
	balancer := NewRandomTwo(m)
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
		share := float64(counts[c.BackendID]) / picks
		if math.Abs(share-c.Probability) > 0.02 {
			t.Errorf("%s: chosen in %.3f of picks, reported probability %.3f", c.BackendID, share, c.Probability)
		}
		if c.Signals.LatencyMs != nil || c.Signals.CPUPercent != nil {
			t.Errorf("%s signals include a reading the strategy ignores: %+v", c.BackendID, c.Signals)
		}
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Errorf("probabilities add up to %v", sum)
	}
}

func TestGetLoadBalancerUsesRandomTwo(t *testing.T) {
	metrics, _ := newTestBackends(1)
	if _, ok := GetLoadBalancer("random-two", metrics).(*RandomTwo); !ok {
		t.Fatal("random-two did not build RandomTwo")
	}
}
