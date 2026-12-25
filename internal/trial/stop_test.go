package trial

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/ktrubilo9/tryout/internal/decision"
)

// traffic sends requests of both sides in random order, as they would arrive.
type traffic struct {
	clients   int // in the trial; there are four times as many on the current side
	errorRate func(r *rand.Rand, side Side) float64
	heavy     bool // a few clients send most requests
}

// stoppedAfter returns the number of trial requests after which the trial ended,
// or 0 if it was still running after limit requests.
func (s traffic) stoppedAfter(t *testing.T, random *rand.Rand, limit int) int {
	t.Helper()
	run, err := Start(Definition{TrialBackendIDs: []string{"b"}, SharePercent: 20, Duration: time.Hour}, testStart)
	if err != nil {
		t.Fatal(err)
	}
	type client struct {
		id   uint64
		rate float64
	}
	var clients [2][]client
	for side, count := range []int{Current: 4 * s.clients, Trial: s.clients} {
		for range count {
			clients[side] = append(clients[side], client{random.Uint64(), s.errorRate(random, Side(side))})
		}
	}
	for trialRequests := 0; trialRequests < limit; {
		side := Current
		if random.IntN(5) == 0 {
			side = Trial
			trialRequests++
		}
		position := random.Float64()
		if s.heavy {
			position = math.Pow(position, 4)
		}
		c := clients[side][int(position*float64(len(clients[side])))]
		o := Observation{Outcome: decision.Responded, StatusCode: 200}
		if random.Float64() < c.rate {
			o.StatusCode = 500
		}
		if reason := run.Record(Assignment{Side: side, client: c.id}, o, testStart); reason == TooManyErrors {
			return trialRequests
		}
	}
	return 0
}

func TestEqualVersionsAreNotStopped(t *testing.T) {
	for name, s := range map[string]traffic{
		"independent 1%":                  {clients: 200, errorRate: independentErrors(0.01, 0.01)},
		"independent 30%":                 {clients: 200, errorRate: independentErrors(0.3, 0.3)},
		"5% of clients always fail":       {clients: 100, errorRate: failingClients(0.05, 0.05)},
		"30% of clients always fail":      {clients: 30, errorRate: failingClients(0.3, 0.3)},
		"a few failing clients send most": {clients: 100, errorRate: failingClients(0.1, 0.1), heavy: true},
		"3% more errors, below the limit": {clients: 200, errorRate: independentErrors(0.01, 0.04)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(3, 4))
			const runs = 200
			stopped := 0
			for range runs {
				if s.stoppedAfter(t, random, 3000) > 0 {
					stopped++
				}
			}
			t.Logf("stopped %d of %d", stopped, runs)
			if stopped > runs*3/100 {
				t.Errorf("stopped %d of %d trials", stopped, runs)
			}
		})
	}
}

func TestBrokenVersionsAreStoppedQuickly(t *testing.T) {
	for name, tt := range map[string]struct {
		traffic
		within int // trial requests, in nine of ten trials
	}{
		"every request fails": {traffic{clients: 200, errorRate: independentErrors(0.01, 1)}, 30},
		"half of them fail":   {traffic{clients: 200, errorRate: independentErrors(0.01, 0.5)}, 60},
		"one in five fails":   {traffic{clients: 200, errorRate: independentErrors(0.01, 0.2)}, 250},
		"a third of clients":  {traffic{clients: 200, errorRate: failingClients(0.01, 0.33)}, 300},
		"one in ten fails":    {traffic{clients: 200, errorRate: independentErrors(0.01, 0.1)}, 1500},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(5, 6))
			var after []int
			for range 100 {
				requests := tt.stoppedAfter(t, random, 4*tt.within)
				if requests == 0 {
					requests = math.MaxInt
				}
				after = append(after, requests)
			}
			slices.Sort(after)
			t.Logf("median %d, nine of ten within %d requests", after[50], after[89])
			if after[89] > tt.within {
				t.Errorf("nine of ten trials stopped within %d requests, want %d", after[89], tt.within)
			}
		})
	}
}
