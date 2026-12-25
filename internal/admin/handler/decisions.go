package handler

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/ktrubilo9/tryout/internal/api/adminpb"
)

func HandleDecisionsList(proxyClient adminpb.ProxyAdminClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		logRequest(r)

		query := r.URL.Query()
		req := &adminpb.GetDecisionsRequest{Host: query.Get("host"), BackendId: query.Get("backend")}
		if raw := query.Get("limit"); raw != "" {
			limit, err := strconv.ParseInt(raw, 10, 32)
			if err != nil || limit < 1 {
				http.Error(w, "Invalid limit: expected a positive number", http.StatusBadRequest)
				return
			}
			req.Limit = int32(limit)
		}

		resp, err := proxyClient.GetDecisions(ctx, req)
		if err != nil {
			respondAdminRPCError(w, "Failed to get decisions", err)
			return
		}
		items := resp.Decisions
		if items == nil {
			items = []*adminpb.Decision{}
		}
		respondJSON(w, items)
	}
}
