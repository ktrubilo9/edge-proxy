package lb

import (
	"math/rand/v2"
	"sync/atomic"

	"github.com/ktrubilo9/edge-proxy/internal/config"
	"github.com/ktrubilo9/edge-proxy/internal/metrics"
)

// RandomTwo is power of two choices. It draws two different backends with
// probability proportional to weight, then keeps the one with fewer active
// connections. Weight is not used again in that comparison, because counting
// it twice favors a large backend. A tie is an even coin flip. A single
// available backend is used as it is.
type RandomTwo struct {
	metrics *metrics.Metrics
}

func NewRandomTwo(m *metrics.Metrics) *RandomTwo {
	return &RandomTwo{metrics: m}
}

type twoChoice struct {
	backend     *config.BackendConfig
	weight      int64
	connections uint64
}

func (rt *RandomTwo) Next(backends []*config.BackendConfig) (*config.BackendConfig, error) {
	backend, _, err := rt.NextExplained(backends)
	return backend, err
}

func (rt *RandomTwo) NextExplained(backends []*config.BackendConfig) (*config.BackendConfig, []Candidate, error) {
	choices := availableChoices(rt.metrics, backends)
	if len(choices) == 0 {
		return nil, nil, ErrNoAvailableBackend
	}

	probs := choiceProbabilities(choices)
	candidates := make([]Candidate, len(choices))
	for i, choice := range choices {
		candidates[i] = Candidate{
			BackendID:   choice.backend.Id,
			Score:       float64(choice.connections),
			Probability: probs[i],
			Signals:     Signals{ActiveConnections: choice.connections},
		}
	}
	if len(choices) == 1 {
		return choices[0].backend, candidates, nil
	}

	first, second := drawTwo(choices)
	winner := first
	if choices[second].connections < choices[first].connections ||
		(choices[first].connections == choices[second].connections && rand.IntN(2) == 0) {
		winner = second
	}
	return choices[winner].backend, candidates, nil
}

func availableChoices(m *metrics.Metrics, backends []*config.BackendConfig) []twoChoice {
	choices := make([]twoChoice, 0, len(backends))
	for _, backend := range backends {
		if !backend.Enabled {
			continue
		}
		stats := m.Backends.Get(backend.URL)
		if stats == nil {
			continue
		}
		weight := int64(backend.Weight)
		if weight < 1 {
			weight = 1
		}
		choices = append(choices, twoChoice{
			backend:     backend,
			weight:      weight,
			connections: atomic.LoadUint64(&stats.ActiveConnections),
		})
	}
	return choices
}

// choiceProbabilities is the exact chance each backend is drawn and then wins.
// The pair probability is weighted sampling without replacement, in either order.
func choiceProbabilities(choices []twoChoice) []float64 {
	probs := make([]float64, len(choices))
	if len(choices) == 1 {
		probs[0] = 1
		return probs
	}
	total := float64(weightTotal(choices))
	for i := range choices {
		for j := i + 1; j < len(choices); j++ {
			wi := float64(choices[i].weight)
			wj := float64(choices[j].weight)
			pair := (wi/total)*(wj/(total-wi)) + (wj/total)*(wi/(total-wj))
			switch {
			case choices[i].connections < choices[j].connections:
				probs[i] += pair
			case choices[j].connections < choices[i].connections:
				probs[j] += pair
			default:
				probs[i] += pair / 2
				probs[j] += pair / 2
			}
		}
	}
	return probs
}

func drawTwo(choices []twoChoice) (int, int) {
	total := weightTotal(choices)
	first := pickWeighted(choices, -1, rand.Int64N(total))
	second := pickWeighted(choices, first, rand.Int64N(total-choices[first].weight))
	return first, second
}

func weightTotal(choices []twoChoice) int64 {
	var total int64
	for _, choice := range choices {
		total += choice.weight
	}
	return total
}

func pickWeighted(choices []twoChoice, skip int, roll int64) int {
	var seen int64
	for i, choice := range choices {
		if i == skip {
			continue
		}
		seen += choice.weight
		if roll < seen {
			return i
		}
	}
	for i := len(choices) - 1; i >= 0; i-- {
		if i != skip {
			return i
		}
	}
	return 0
}
