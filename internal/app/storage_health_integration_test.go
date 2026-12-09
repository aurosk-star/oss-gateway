//go:build integration

package app

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"oneimg/internal/platform/config"
)

func TestStorageHealthReportsScheduledLocalProbe(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	handler := application.Handler()
	const path = "/api/buckets/health"
	anonymous := performAppRequest(t, handler, http.MethodGet, path, "", nil)
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated monitor responded %d", anonymous.Code)
	}
	admin := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	deadline := time.Now().Add(30 * time.Second)
	for {
		result := performAppRequest(t, handler, http.MethodGet, path, "", admin)
		var payload struct {
			Data struct {
				IntervalSeconds int `json:"interval_seconds"`
				Buckets         []struct {
					ID          int                      `json:"id"`
					Status      string                   `json:"status"`
					SuccessRate *float64                 `json:"success_rate"`
					Checks      []struct{ Success bool } `json:"checks"`
				} `json:"buckets"`
			}
		}
		if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &payload) != nil {
			t.Fatalf("health: %d %s", result.Code, result.Body)
		}
		for _, bucket := range payload.Data.Buckets {
			if bucket.ID == 1 && bucket.Status == "healthy" && bucket.SuccessRate != nil &&
				*bucket.SuccessRate == 100 && payload.Data.IntervalSeconds == 300 && len(bucket.Checks) > 0 {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduled local probe missing: %s", result.Body)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
