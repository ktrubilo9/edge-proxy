package handler_test

import (
	"net/http"
	"testing"

	"github.com/ktrubilo9/tryout/internal/admin/handler"
	"github.com/ktrubilo9/tryout/internal/api/adminpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestDecisionsHTTPContract(t *testing.T) {
	list := handler.HandleDecisionsList
	runAdminHTTPCases(t, []adminHTTPCase{
		{
			name: "list", handler: list, method: http.MethodGet, path: "/api/decisions?host=app.local&backend=a&limit=5",
			rpc: "GetDecisions", rpcRequest: &adminpb.GetDecisionsRequest{Host: "app.local", BackendId: "a", Limit: 5},
			rpcResponse: &adminpb.GetDecisionsResponse{Decisions: []*adminpb.Decision{{
				BackendId: "a", Attempt: 1, Outcome: "responded",
				Candidates: []*adminpb.DecisionCandidate{{BackendId: "a", ActiveConnections: proto.Uint64(0)}},
			}}},
			wantStatus: http.StatusOK,
			wantJSON:   `[{"backend_id":"a","attempt":1,"outcome":"responded","candidates":[{"backend_id":"a","active_connections":0}]}]`,
		},
		{
			name: "empty list", handler: list, method: http.MethodGet, path: "/api/decisions",
			rpc: "GetDecisions", rpcRequest: &adminpb.GetDecisionsRequest{}, rpcResponse: &adminpb.GetDecisionsResponse{},
			wantStatus: http.StatusOK, wantJSON: `[]`,
		},
		{
			name: "limit is not a number", handler: list, method: http.MethodGet, path: "/api/decisions?limit=many",
			wantStatus: http.StatusBadRequest, wantText: "Invalid limit: expected a positive number",
		},
		{
			name: "limit too high", handler: list, method: http.MethodGet, path: "/api/decisions?limit=5000",
			rpc: "GetDecisions", rpcRequest: &adminpb.GetDecisionsRequest{Limit: 5000},
			rpcError:   status.Error(codes.InvalidArgument, "limit must be between 1 and 200"),
			wantStatus: http.StatusBadRequest, wantText: "Failed to get decisions: limit must be between 1 and 200",
		},
	})
}
