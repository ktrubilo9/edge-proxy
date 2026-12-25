// Package decision keeps the most recent routing decisions in memory, so that
// operators can see why requests went where they did.
package decision

import (
	"strings"
	"sync/atomic"
	"time"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/lb"
)

// Capacity is the number of decisions kept before the oldest are overwritten.
const Capacity = 1000

// maxClientText bounds text chosen by clients, which would otherwise let them
// decide how much memory the log uses.
const maxClientText = 128

type Outcome string

const (
	// Responded means the backend answered, with any status code.
	Responded Outcome = "responded"
	// TimedOut means the backend made no progress within the response timeout.
	TimedOut Outcome = "timed_out"
	// Failed means the request could not be exchanged with the backend.
	Failed Outcome = "failed"
	// ClientGone means the client gave up first.
	ClientGone Outcome = "client_gone"
	// NoBackend means there was nothing to choose from.
	NoBackend Outcome = "no_backend"
)

type Reason string

const (
	Disabled     Reason = "disabled"
	Unhealthy    Reason = "unhealthy"
	AlreadyTried Reason = "already_tried"
)

// Excluded is a backend of the route that the strategy never got to see.
type Excluded struct {
	BackendID string
	Reason    Reason
}

// Decision describes one attempt to send a request to a backend. The request
// path and query are left out on purpose, as they can contain secrets.
type Decision struct {
	Time      time.Time
	RequestID string
	Method    string
	Host      string // configured domain
	Route     string // configured path, empty if no path route matched
	Strategy  string
	Attempt   int // 1 for the first attempt, 2 for a retry

	// Set if the route was part of a trial. The side is the one the client was
	// assigned to, even if a backend of the other side had to step in.
	TrialID   string
	TrialSide string

	BackendID  string // empty if none was chosen
	Candidates []lb.Candidate
	Excluded   []Excluded

	Outcome    Outcome
	StatusCode int // 0 without a response
	Latency    time.Duration
}

// Log is a fixed-size ring of decisions. Writers never wait for each other or
// for readers.
type Log struct {
	next  atomic.Uint64
	slots [Capacity]atomic.Pointer[Decision]
}

func NewLog() *Log {
	return &Log{}
}

// Add stores a decision, which must not be modified afterwards.
func (l *Log) Add(d Decision) {
	d.RequestID = clientText(d.RequestID)
	d.Method = clientText(d.Method)
	l.slots[(l.next.Add(1)-1)%Capacity].Store(&d)
}

// Filter selects decisions. Empty fields match everything.
type Filter struct {
	Host      string
	BackendID string
}

// Recent returns up to limit matching decisions, newest first. Decisions that
// are added meanwhile may be missing or replace the oldest ones.
func (l *Log) Recent(filter Filter, limit int) []*Decision {
	var found []*Decision
	newest := l.next.Load()
	for age := uint64(1); age <= min(newest, Capacity) && len(found) < limit; age++ {
		d := l.slots[(newest-age)%Capacity].Load()
		if d == nil ||
			filter.Host != "" && config.NormalizeHost(filter.Host) != config.NormalizeHost(d.Host) ||
			filter.BackendID != "" && filter.BackendID != d.BackendID {
			continue
		}
		found = append(found, d)
	}
	return found
}

// clientText makes text received from a client safe to keep and to send over
// gRPC, which rejects a whole response over one invalid UTF-8 string. It copies
// the text because a header value otherwise keeps all headers of its request in
// memory.
func clientText(text string) string {
	return strings.Clone(strings.ToValidUTF8(text[:min(len(text), maxClientText)], "?"))
}
