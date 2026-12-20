package trial

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/ktrubilo9/edge-proxy/internal/decision"
)

// simulation describes the clients of both sides. Each client gets an error
// rate and sends a number of requests.
type simulation struct {
	trialClients, currentClients int
	requests                     func(*rand.Rand) int
	errorRate                    func(r *rand.Rand, side Side) float64
}

// alarms runs the simulation and returns how often the interval excluded 0.
func (s simulation) alarms(t *testing.T, runs int, seed uint64) float64 {
	t.Helper()
	random := rand.New(rand.NewPCG(seed, 1))
	now := time.Now()
	alarms := 0
	for range runs {
		run, err := Start(Definition{TrialBackendIDs: []string{"b"}, SharePercent: 5, Duration: time.Hour}, now)
		if err != nil {
			t.Fatal(err)
		}
		// A map would change the order, and with it the result, on every run.
		for _, side := range []Side{Trial, Current} {
			clients := s.currentClients
			if side == Trial {
				clients = s.trialClients
			}
			for range clients {
				client := Assignment{Side: side, client: random.Uint64()}
				rate := s.errorRate(random, side)
				for range s.requests(random) {
					status := 200
					if random.Float64() < rate {
						status = 500
					}
					run.sides[side].add(client.client, Observation{Outcome: decision.Responded, StatusCode: status})
				}
			}
		}
		if d := run.Results().ErrorRateDifference; d != nil && (d.Low > 0 || d.High < 0) {
			alarms++
		}
	}
	return float64(alarms) / float64(runs)
}

func requests(n int) func(*rand.Rand) int { return func(*rand.Rand) int { return n } }

// failingClients makes a share of clients fail every request, on each side.
func failingClients(current, trial float64) func(*rand.Rand, Side) float64 {
	return func(r *rand.Rand, side Side) float64 {
		share := current
		if side == Trial {
			share = trial
		}
		if r.Float64() < share {
			return 1
		}
		return 0
	}
}

func independentErrors(current, trial float64) func(*rand.Rand, Side) float64 {
	return func(_ *rand.Rand, side Side) float64 {
		if side == Trial {
			return trial
		}
		return current
	}
}

// The interval is meant to exclude 0 in 5% of the cases where both sides are
// equal. Assuming independent requests, the first case gave 90%.
func TestIntervalKeepsFalseAlarmsRareWhenClientsDiffer(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	for name, s := range map[string]simulation{
		"20 clients, 1% fail every request": {20, 380, requests(50), failingClients(0.01, 0.01)},
		"a few clients send most requests": {50, 950, func(r *rand.Rand) int {
			return int(min(5/math.Pow(r.Float64(), 1/1.2), 5000)) // Pareto
		}, failingClients(0.05, 0.05)},
		"more clients than groups": {5000, 6000, requests(2), failingClients(0.02, 0.02)},
		"independent requests":     {20, 380, requests(50), independentErrors(0.01, 0.01)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := s.alarms(t, 400, 7); got > 0.09 {
				t.Errorf("false alarms = %.1f%%, want about 5%%", 100*got)
			}
		})
	}
}

// Being careful with clients must not hide a real difference between
// independent requests: 0.1% errors normally, 1.1% in the trial.
func TestIntervalStillFindsRealDifferences(t *testing.T) {
	s := simulation{100, 1900, requests(5), independentErrors(0.001, 0.011)}
	if got := s.alarms(t, 300, 11); got < 0.88 {
		t.Errorf("found the difference %.1f%% of the time, want about 95%%", 100*got)
	}
}

func TestQuantile975(t *testing.T) {
	for df, want := range map[int]float64{0: 12.706, 1: 12.706, 5: 2.571, 30: 2.042, 31: 2.040, 60: 2.000, 120: 1.980, 1_000_000: 1.960} {
		if got := quantile975(df); math.Abs(got-want) > 0.001 {
			t.Errorf("quantile975(%d) = %.4f, want %.3f", df, got, want)
		}
	}
}

// A thousand good requests from one client say little about other clients.
func TestOneClientTellsLittle(t *testing.T) {
	run, _ := Start(Definition{TrialBackendIDs: []string{"b"}, SharePercent: 5, Duration: time.Hour}, time.Now())
	for i := range 1000 {
		run.sides[Trial].add(1, Observation{Outcome: decision.Responded, StatusCode: 200})
		status := 200
		if i%100 == 0 {
			status = 500
		}
		run.sides[Current].add(uint64(i), Observation{Outcome: decision.Responded, StatusCode: status})
	}
	if d := run.Results().ErrorRateDifference; d == nil || d.High < 0.5 {
		t.Errorf("difference = %+v, want it to allow a much higher error rate", d)
	}
}
