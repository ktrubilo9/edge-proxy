package lb

import (
	"math"
	"math/rand/v2"
	"sync/atomic"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/metrics"
)

// AdaptiveLB implements a load balancer that scores backends using
// runtime metrics and selects a backend probabilistically using softmax.
type AdaptiveLB struct {
	metrics *metrics.Metrics

	// temperature controls the softness of the softmax selection.
	temperature float64

	// latencyWeight determines how much latency affects the score.
	latencyWeight float64

	// errorWeight scales the impact of backend error rate.
	errorWeight float64

	// failStreakWeight increases penalty for consecutive failures.
	failStreakWeight float64

	// connsWeight controls the impact of active connections.
	connsWeight float64

	// weightFactor adjusts the importance of configured backend weight.
	weightFactor float64

	// resourceInfluence is the largest share of a score that CPU or memory usage
	// can each take away. Usage is collected every few seconds and is out of date
	// by the time it is used. If it outweighs the live connection count, all
	// requests go to whichever backend last looked idle until the next reading.
	resourceInfluence float64

	// idleProbability is the lowest chance of a backend without active requests.
	// A score only changes when its backend gets requests, so without it a backend
	// would never return after a bad moment. A backend that is still busy with a
	// request does not get it, or requests would pile up on one that hangs.
	idleProbability float64

	// maxIdleShare limits what all backends together get from idleProbability.
	maxIdleShare float64
}

// NewAdaptiveLB creates a new AdaptiveLB using the provided metrics store.
func NewAdaptiveLB(m *metrics.Metrics) *AdaptiveLB {
	return &AdaptiveLB{
		metrics:           m,
		temperature:       0.2,
		latencyWeight:     2.0,
		errorWeight:       100.0,
		failStreakWeight:  5.0,
		connsWeight:       2.0,
		weightFactor:      0.1,
		resourceInfluence: 0.5,
		idleProbability:   0.02,
		maxIdleShare:      0.1,
	}
}

// Next returns the next backend to use from a list of candidates.
// It returns an error if no backends are available.
func (alb *AdaptiveLB) Next(backends []*config.BackendConfig) (*config.BackendConfig, error) {
	backend, _, err := alb.NextExplained(backends)
	return backend, err
}

func (alb *AdaptiveLB) NextExplained(backends []*config.BackendConfig) (*config.BackendConfig, []Candidate, error) {
	if len(backends) == 0 {
		return nil, nil, ErrNoAvailableBackend
	}

	scored := alb.scoreBackends(backends)
	if len(scored) == 0 {
		enabled := make([]*config.BackendConfig, 0, len(backends))

		for _, b := range backends {
			if b.Enabled {
				enabled = append(enabled, b)
			}
		}
		if len(enabled) == 0 {
			return nil, nil, ErrNoAvailableBackend
		}
		// backends enabled, but no metrics -> fallback random
		return enabled[rand.IntN(len(enabled))], nil, nil
	}

	candidates := make([]Candidate, len(scored))
	for i, s := range scored {
		candidates[i] = Candidate{BackendID: s.Backend.Id, Score: s.Score, Signals: s.signals}
	}
	picked := alb.softmaxPick(scored)
	for i, s := range scored {
		candidates[i].Probability = s.probability
	}
	return picked, candidates, nil
}

func (alb *AdaptiveLB) scoreBackends(backends []*config.BackendConfig) []ScoredBackend {
	scored := make([]ScoredBackend, 0, len(backends))

	for _, b := range backends {
		if !b.Enabled {
			continue
		}

		bm := alb.metrics.Backends.Get(b.URL)
		if bm == nil {
			continue
		}

		score, signals := alb.computeScore(b, bm)
		scored = append(scored, ScoredBackend{
			Backend: b,
			Score:   score,
			signals: signals,
		})
	}

	return scored
}

func (alb *AdaptiveLB) computeScore(b *config.BackendConfig, bm *metrics.BackendMetrics) (float64, Signals) {
	latency := alb.loadFloat(&bm.LatencyEWMABits)
	errorRate := alb.loadFloat(&bm.ErrorRateEWMABits)
	activeConnections := atomic.LoadUint64(&bm.ActiveConnections)
	conns := float64(activeConnections)
	failStreak := float64(atomic.LoadUint32(&bm.ConsecutiveFailures))

	base := 1.0 / (1.0 +
		latency/alb.latencyWeight +
		errorRate*alb.errorWeight +
		failStreak*alb.failStreakWeight +
		conns/alb.connsWeight)

	weightBonus := 1.0 + float64(b.Weight)*alb.weightFactor

	cpuPercent := alb.loadFloat(&bm.CpuPercentBits)
	memPercent := alb.loadFloat(&bm.MemoryPercentBits)
	cpuFactor := alb.resourceFactor(cpuPercent)
	memFactor := alb.resourceFactor(memPercent)

	score := base * weightBonus * cpuFactor * memFactor

	if score < 0.001 {
		score = 0.001
	}
	return score, Signals{
		ActiveConnections: activeConnections,
		LatencyMs:         &latency,
		ErrorRate:         &errorRate,
		CPUPercent:        &cpuPercent,
		MemoryPercent:     &memPercent,
	}
}

func (alb *AdaptiveLB) loadFloat(p *uint64) float64 {
	bits := atomic.LoadUint64(p)
	if bits == 0 {
		return 0
	}
	return math.Float64frombits(bits)
}

// resourceFactor lowers a score in proportion to resource usage on a 0-100 scale.
func (alb *AdaptiveLB) resourceFactor(percent float64) float64 {
	return 1.0 - alb.resourceInfluence*min(max(percent, 0), 100)/100
}

func (alb *AdaptiveLB) softmaxPick(scored []ScoredBackend) *config.BackendConfig {
	if len(scored) == 1 {
		scored[0].probability = 1
		return scored[0].Backend
	}

	best := scored[0].Score
	for _, s := range scored[1:] {
		best = math.Max(best, s.Score)
	}

	// Exponentiate distances from the best score. That leaves the probabilities
	// unchanged but keeps every exponent <= 0; raw scores overflow to +Inf once
	// weights reach 5, which turns the sum into NaN and always picks the last.
	var sum float64
	for i := range scored {
		scored[i].Score = math.Exp((scored[i].Score - best) * 100 / alb.temperature)
		sum += scored[i].Score
	}
	for i := range scored {
		scored[i].probability = scored[i].Score / sum
	}
	alb.raiseIdle(scored)

	r := rand.Float64()
	for _, s := range scored {
		r -= s.probability
		if r <= 0 {
			return s.Backend
		}
	}
	return scored[len(scored)-1].Backend
}

// raiseIdle gives backends without active requests at least the minimum
// probability and takes it from the others in proportion.
func (alb *AdaptiveLB) raiseIdle(scored []ScoredBackend) {
	minimum := min(alb.idleProbability, alb.maxIdleShare/float64(len(scored)))
	raised := func(s ScoredBackend) bool {
		return s.signals.ActiveConnections == 0 && s.probability < minimum
	}

	var raisedTotal, othersTotal float64
	for _, s := range scored {
		if raised(s) {
			raisedTotal += minimum
		} else {
			othersTotal += s.probability
		}
	}
	if raisedTotal == 0 {
		return
	}
	// othersTotal is never 0: the most likely backend has at least 1/len(scored),
	// which is above the minimum.
	for i := range scored {
		if raised(scored[i]) {
			scored[i].probability = minimum
		} else {
			scored[i].probability *= (1 - raisedTotal) / othersTotal
		}
	}
}

// ScoredBackend pairs a backend with its computed score.
type ScoredBackend struct {
	Backend *config.BackendConfig
	Score   float64

	signals     Signals
	probability float64
}
