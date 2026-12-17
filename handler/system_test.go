package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"app/state"

	"github.com/gin-gonic/gin"
)

func TestDeploymentTrafficControl(t *testing.T) {
	prev := readyUntil.Load()
	t.Cleanup(func() {
		readyUntil.Store(prev)
		state.Resume()
	})
	t.Setenv("APP_COLOR", "blue")
	markReady(true)
	state.IncActiveRequests()
	defer state.DecActiveRequests()

	call := func(h gin.HandlerFunc, code int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		h(ctx)
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != code {
			t.Fatalf("期望 HTTP %d，实际 %d，响应 %s，错误 %v", code, w.Code, w.Body, err)
		}
		return result
	}
	for _, step := range []struct {
		action              gin.HandlerFunc
		draining, rejecting bool
		health, lb          int
	}{
		{TrafficShift, true, false, 200, 503},
		{RejectNew, true, true, 503, 503},
		{ResumeTraffic, false, false, 200, 200},
	} {
		if call(step.action, 200)["ok"] != true {
			t.Fatal("控制指令未成功")
		}
		d := call(HealthDetail, 200)
		if d["color"] != "blue" || d["draining"] != step.draining || d["rejecting"] != step.rejecting || d["activeRequests"] != float64(1) {
			t.Fatal("排水状态不符", d)
		}
		if h := call(Health, step.health); (h["status"] == "ok") != (step.health == 200) {
			t.Fatal("健康状态不符", h)
		}
		if lb := call(HealthLb, step.lb); (lb["status"] == "draining") != step.draining {
			t.Fatal("负载均衡状态不符", lb)
		}
	}
}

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
