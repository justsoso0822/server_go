package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHealthDetailPublicAccess(t *testing.T) {
	r := gin.New()
	registerHealth(r)
	registerControl(r)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(method, "/health/detail", nil)
			req.RemoteAddr = "172.18.0.2:12345"
			req.Header.Set("X-Forwarded-For", "203.0.113.1")
			req.Header.Set("X-Forwarded-Proto", "http")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("网关转发详情请求返回 %d，响应 %s", w.Code, w.Body.String())
			}
			var result map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"status", "color", "pid", "uptime", "timestamp", "draining", "rejecting", "activeRequests"} {
				if _, ok := result[field]; !ok {
					t.Errorf("健康详情缺少 %s", field)
				}
			}
			var pid int
			if err := json.Unmarshal(result["pid"], &pid); err != nil || pid != os.Getpid() {
				t.Fatalf("进程号 %s 与当前进程不符", result["pid"])
			}
		})
	}
	for _, action := range []string{"traffic-shift", "reject-new-requests", "resume-traffic"} {
		req := httptest.NewRequest(http.MethodPost, "/internal/control/"+action, nil)
		req.RemoteAddr = "172.18.0.2:12345"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("控制接口 %s 对外返回 %d，期望拒绝访问", action, w.Code)
		}
	}
}
