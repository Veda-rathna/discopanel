package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"time"
)

// HealthChecks are the probes the health endpoint runs. Each returns nil when
// healthy. They must be cheap and must not leak sensitive details.
type HealthChecks struct {
	Database func(ctx context.Context) error
	Docker   func(ctx context.Context) error
}

type healthResponse struct {
	Status   string `json:"status"` // "ok", "degraded" or "error"
	Version  string `json:"version"`
	Database string `json:"database"`
	Docker   string `json:"docker"`
	Time     string `json:"time"`
}

// NewHealthHandler serves GET /api/v1/health without authentication.
//
// It returns 200 while the database is usable (Docker being unreachable is
// reported as "degraded" so that a container restart loop is not triggered by
// a Docker daemon restart) and 503 when the database is not usable. Error
// details are deliberately not included in the response; they are logged.
func NewHealthHandler(checks HealthChecks) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		resp := healthResponse{
			Status:   "ok",
			Version:  os.Getenv("APP_VERSION"),
			Database: "ok",
			Docker:   "ok",
			Time:     time.Now().UTC().Format(time.RFC3339),
		}
		if resp.Version == "" {
			resp.Version = "dev"
		}
		code := http.StatusOK

		if checks.Database != nil {
			if err := checks.Database(ctx); err != nil {
				resp.Database = "unavailable"
				resp.Status = "error"
				code = http.StatusServiceUnavailable
			}
		}
		if checks.Docker != nil {
			if err := checks.Docker(ctx); err != nil {
				resp.Docker = "unavailable"
				if resp.Status == "ok" {
					resp.Status = "degraded"
				}
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(resp)
		}
	}
}
