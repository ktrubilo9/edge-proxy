package lb

import (
	"math/rand/v2"
	"sync/atomic"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/metrics"
)

// LeastConnections picks the backend with the fewest active connections relative
// to its weight. Ties are broken at random in proportion to weight: they are the
// normal case under light load, where a fixed order would send everything to one
// backend.
type LeastConnections struct {
	metrics *metrics.Metrics
}

func NewLeastConnections(metrics *metrics.Metrics) *LeastConnections {
	return &LeastConnections{metrics: metrics}
}

func (lc *LeastConnections) Next(backends []*config.BackendConfig) (*config.BackendConfig, error) {
	backend, _, err := lc.NextExplained(backends)
	return backend, err
}

func (lc *LeastConnections) NextExplained(backends []*config.BackendConfig) (*config.BackendConfig, []Candidate, error) {
	if len(backends) == 0 {
		return nil, nil, ErrNoAvailableBackend
	}

	candidates := make([]Candidate, 0, len(backends))
	var best *config.BackendConfig
	var lowestLoad float64
	var tiedWeight int64
	for _, b := range backends {
		if !b.Enabled {
			continue
		}
		bm := lc.metrics.Backends.Get(b.URL)
		if bm == nil {
			continue
		}

		weight := max(int64(b.Weight), 1)
		connections := atomic.LoadUint64(&bm.ActiveConnections)
		load := float64(connections) / float64(weight)
		candidates = append(candidates, Candidate{
			BackendID: b.Id,
			Score:     load,
			// Divided by the total weight of the tied backends below.
			Probability: float64(weight),
			Signals:     Signals{ActiveConnections: connections},
		})
		switch {
		case best == nil || load < lowestLoad:
			best, lowestLoad, tiedWeight = b, load, weight
		case load == lowestLoad:
			// Replacing the pick with probability weight/total gives every tied
			// backend its weighted share without collecting them first.
			tiedWeight += weight
			if rand.Int64N(tiedWeight) < weight {
				best = b
			}
		}
	}

	if best == nil {
		return nil, nil, ErrNoAvailableBackend
	}
	for i := range candidates {
		if candidates[i].Score == lowestLoad {
			candidates[i].Probability /= float64(tiedWeight)
		} else {
			candidates[i].Probability = 0
		}
	}
	return best, candidates, nil
}
