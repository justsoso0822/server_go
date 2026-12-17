package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestInternalOnlyLoopback(t *testing.T) {
	r := gin.New()
	r.POST("/control", InternalOnly(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct {
		remote, header string
		allowed        bool
	}{
		{"127.0.0.1:3000", "", true}, {"[::1]:3000", "", true}, {"[::ffff:127.0.0.1]:3000", "", true},
		{"172.18.0.1:8080", "", false}, {"10.0.1.1:1234", "", false}, {"192.168.0.1:1", "", false},
		{"169.254.1.1:80", "", false}, {"[fd00::1]:80", "", false}, {"[fe80::1]:80", "", false},
		{"192.0.2.1:80", "", false}, {"bad", "", false}, {"127.0.0.1:1234", "Forwarded", false},
		{"127.0.0.1:1234", "X-Forwarded-For", false}, {"127.0.0.1:1234", "X-Real-IP", false},
	} {
		req := httptest.NewRequest(http.MethodPost, "/control", nil)
		req.RemoteAddr = tc.remote
		if tc.header != "" {
			req.Header.Set(tc.header, "127.0.0.1")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		want := http.StatusNotFound
		if tc.allowed {
			want = http.StatusNoContent
		}
		if w.Code != want {
			t.Errorf("%s %s 状态 %d，期望 %d", tc.remote, tc.header, w.Code, want)
		}
	}
}
