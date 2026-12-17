package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestHealthReadinessAndBuildVersion(t *testing.T) {
	prev, ver := readyUntil.Load(), buildVersion
	t.Cleanup(func() { readyUntil.Store(prev); buildVersion = ver })
	t.Setenv("APP_VERSION", "wrong")
	buildVersion = "v1"
	for _, ok := range []bool{false, true} {
		markReady(ok)
		for name, h := range map[string]gin.HandlerFunc{"ready": HealthReady, "lb": HealthLb, "health": Health} {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			h(ctx)
			want := http.StatusServiceUnavailable
			if ok {
				want = http.StatusOK
			}
			if w.Code != want {
				t.Errorf("%s 就绪=%t，收到 %d", name, ok, w.Code)
			}
			if ok && name == "health" {
				var result struct {
					Version   string `json:"version"`
					PID       int    `json:"pid"`
					Uptime    *int   `json:"uptime"`
					Timestamp string `json:"timestamp"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Version != "v1" || result.PID != os.Getpid() || result.Uptime == nil || *result.Uptime < 0 {
					t.Fatal(w.Body.String())
				}
				if _, err := time.Parse(time.DateTime, result.Timestamp); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
