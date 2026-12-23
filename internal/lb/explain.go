package lb

import (
	"github.com/ktrubilo9/edge-proxy/internal/config"
)

// Explainer is implemented by strategies that can report why they chose a
// backend.
type Explainer interface {
	// NextExplained works like Next and also describes every backend that was
	// considered, using the same readings the choice was based on. Reading the
	// metrics again afterwards would give different numbers.
	NextExplained([]*config.BackendConfig) (*config.BackendConfig, []Candidate, error)
}

// Candidate describes a backend at the moment of a choice.
type Candidate struct {
	BackendID string

	// Score is what the strategy compared: connections per unit of weight for
	// least-connections, where the lowest wins; active connections for
	// random-two, where the lowest of the two drawn wins; and the overall
	// rating for adaptive, where a higher one is better.
	Score float64
	// Probability is the chance this backend had of being chosen, from 0 to 1.
	Probability float64

	Signals Signals
}

// Signals are the readings a strategy used. Those it ignores are nil.
type Signals struct {
	ActiveConnections uint64
	LatencyMs         *float64
	ErrorRate         *float64
	CPUPercent        *float64
	MemoryPercent     *float64
}

// Choose asks a strategy for the next backend, with an explanation if it can
// give one.
func Choose(balancer LoadBalancer, backends []*config.BackendConfig) (*config.BackendConfig, []Candidate, error) {
	if explainer, ok := balancer.(Explainer); ok {
		return explainer.NextExplained(backends)
	}
	backend, err := balancer.Next(backends)
	return backend, nil, err
}
