package grpc

import (
	"testing"
	"time"

	"github.com/ktrubilo9/tryout/internal/api/adminpb"
	"github.com/ktrubilo9/tryout/internal/decision"
	"github.com/ktrubilo9/tryout/internal/lb"
	"github.com/ktrubilo9/tryout/internal/proxy/runtime"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestGetDecisions(t *testing.T) {
	log := decision.NewLog()
	server := &AdminGRPCServer{Runtime: &runtime.Runtime{Decisions: log}}
	cpu := 0.0
	log.Add(decision.Decision{
		Time:       time.Date(2026, 1, 2, 3, 4, 5, 6_000_000, time.UTC),
		RequestID:  "invalid \xff",
		BackendID:  "a",
		Outcome:    decision.Responded,
		StatusCode: 200,
		Latency:    1500 * time.Microsecond,
		Candidates: []lb.Candidate{
			{BackendID: "a", Probability: 1, Signals: lb.Signals{CPUPercent: &cpu}},
			{BackendID: "b", Score: 2, Signals: lb.Signals{ActiveConnections: 4}},
		},
		Excluded: []decision.Excluded{{BackendID: "c", Reason: decision.Unhealthy}},
	})

	response, err := server.GetDecisions(t.Context(), &adminpb.GetDecisionsRequest{BackendId: "a"})
	if err != nil || len(response.Decisions) != 1 {
		t.Fatalf("decisions = %v, %v", response, err)
	}
	if _, err := proto.Marshal(response); err != nil {
		t.Fatalf("response cannot be sent: %v", err)
	}
	got := response.Decisions[0]
	if got.Time != "2026-01-02T03:04:05.006Z" || got.LatencyMs != 1.5 || got.Outcome != "responded" || got.Excluded[0].Reason != "unhealthy" {
		t.Errorf("decision = %v", got)
	}
	a, b := got.Candidates[0], got.Candidates[1]
	if a.CpuPercent == nil || b.CpuPercent != nil || a.GetProbability() != 1 || b.GetScore() != 2 || b.GetActiveConnections() != 4 {
		t.Errorf("candidates = %v and %v", a, b)
	}

	if got.TrialId != "" || got.TrialSide != "" {
		t.Errorf("decision without a trial has trial fields: %v", got)
	}
	log.Add(decision.Decision{BackendID: "b", TrialID: "4f2a", TrialSide: "trial"})
	response, err = server.GetDecisions(t.Context(), &adminpb.GetDecisionsRequest{BackendId: "b"})
	if err != nil || len(response.Decisions) != 1 || response.Decisions[0].TrialId != "4f2a" || response.Decisions[0].TrialSide != "trial" {
		t.Errorf("decision of a trial = %v, %v", response, err)
	}

	for _, limit := range []int32{-1, maxDecisionLimit + 1} {
		if _, err := server.GetDecisions(t.Context(), &adminpb.GetDecisionsRequest{Limit: limit}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("limit %d: error = %v, want InvalidArgument", limit, err)
		}
	}
}
