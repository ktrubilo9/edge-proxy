package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/ktrubilo9/tryout/internal/proxy/runtime"
)

func MetricsHandler(rt *runtime.Runtime) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		slog.Debug("Metrics endpoint accessed",
			"remote_addr", r.RemoteAddr,
			"user_agent", r.UserAgent(),
		)

		response := map[string]interface{}{
			"system":     rt.Metrics.ToSystemMetricsResponse(),
			"backends":   rt.Metrics.ToAllBackendsResponse(),
			"rate_limit": rt.Metrics.ToSecurityMetricsResponse(),
			"http":       rt.Metrics.ToHTTPMetricsResponse(),
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			slog.Warn("Failed to encode metrics response",
				"error", err,
				"remote_addr", r.RemoteAddr,
			)
		}
	}
}
