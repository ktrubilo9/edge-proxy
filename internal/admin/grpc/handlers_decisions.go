package grpc

import (
	"context"

	"github.com/ktrubilo9/tryout/internal/api/adminpb"
	"github.com/ktrubilo9/tryout/internal/decision"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	defaultDecisionLimit = 50
	// maxDecisionLimit keeps responses below the 4 MiB gRPC message limit, even
	// with many backends per decision.
	maxDecisionLimit = 200
)

func (s *AdminGRPCServer) GetDecisions(_ context.Context, req *adminpb.GetDecisionsRequest) (*adminpb.GetDecisionsResponse, error) {
	limit := int(req.Limit)
	if limit == 0 {
		limit = defaultDecisionLimit
	}
	if limit < 0 || limit > maxDecisionLimit {
		return nil, status.Errorf(codes.InvalidArgument, "limit must be between 1 and %d", maxDecisionLimit)
	}

	recent := s.Runtime.Decisions.Recent(decision.Filter{Host: req.Host, BackendID: req.BackendId}, limit)
	response := &adminpb.GetDecisionsResponse{Decisions: make([]*adminpb.Decision, 0, len(recent))}
	for _, d := range recent {
		response.Decisions = append(response.Decisions, decisionToPB(d))
	}
	return response, nil
}

func decisionToPB(d *decision.Decision) *adminpb.Decision {
	result := &adminpb.Decision{
		Time:       formatTime(d.Time),
		RequestId:  d.RequestID,
		Method:     d.Method,
		Host:       d.Host,
		Route:      d.Route,
		Strategy:   d.Strategy,
		Attempt:    int32(d.Attempt),
		BackendId:  d.BackendID,
		Outcome:    string(d.Outcome),
		StatusCode: int32(d.StatusCode),
		LatencyMs:  milliseconds(d.Latency),
		TrialId:    d.TrialID,
		TrialSide:  d.TrialSide,
	}
	for _, c := range d.Candidates {
		result.Candidates = append(result.Candidates, &adminpb.DecisionCandidate{
			BackendId:         c.BackendID,
			Score:             &c.Score,
			Probability:       &c.Probability,
			ActiveConnections: &c.Signals.ActiveConnections,
			LatencyMs:         c.Signals.LatencyMs,
			ErrorRate:         c.Signals.ErrorRate,
			CpuPercent:        c.Signals.CPUPercent,
			MemoryPercent:     c.Signals.MemoryPercent,
		})
	}
	for _, e := range d.Excluded {
		result.Excluded = append(result.Excluded, &adminpb.ExcludedBackend{BackendId: e.BackendID, Reason: string(e.Reason)})
	}
	return result
}
