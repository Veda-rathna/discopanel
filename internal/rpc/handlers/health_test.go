package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthHandler(t *testing.T) {
	ok := func(context.Context) error { return nil }
	fail := func(context.Context) error { return errors.New("secret internal detail /var/run/docker.sock") }

	cases := []struct {
		name     string
		checks   HealthChecks
		code     int
		contains string
	}{
		{"all ok", HealthChecks{Database: ok, Docker: ok}, 200, `"status":"ok"`},
		{"docker down is degraded, not fatal", HealthChecks{Database: ok, Docker: fail}, 200, `"status":"degraded"`},
		{"database down is an error", HealthChecks{Database: fail, Docker: ok}, 503, `"status":"error"`},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		NewHealthHandler(c.checks)(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.contains) {
			t.Errorf("%s: code=%d body=%s", c.name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "docker.sock") {
			t.Errorf("%s: error details leaked", c.name)
		}
	}

	rec := httptest.NewRecorder()
	NewHealthHandler(HealthChecks{})(rec, httptest.NewRequest(http.MethodPost, "/api/v1/health", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}
