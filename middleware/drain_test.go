package middleware

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"app/state"
	"github.com/gin-gonic/gin"
)

// 每轮让一批真实 HTTP 请求停在业务处理器中，避免依赖 sleep 猜测请求是否已进入。
func TestConcurrentDrainAndResume(t *testing.T) {
	const n = 64
	state.Resume()
	defer state.Resume()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	entered := make(chan struct{}, n)
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	var calls atomic.Int64
	r := gin.New()
	r.Use(DrainGuard())
	r.POST("/work", func(c *gin.Context) {
		calls.Add(1)
		if c.Query("hold") == "1" {
			entered <- struct{}{}
			select {
			case <-unblock:
			case <-c.Request.Context().Done():
				return
			}
		}
		c.String(http.StatusOK, "done")
	})
	server := httptest.NewServer(r)
	defer server.Close()
	defer release()
	invoke := func(path string, code int) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/work"+path, nil)
		if err != nil {
			return err
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if resp.StatusCode != code || (code == 200 && string(body) != "done") {
			return fmt.Errorf("期望 HTTP %d，实际 %d %q", code, resp.StatusCode, body)
		}
		return nil
	}
	burst := func(path string, code int) func() {
		errs := make(chan error, n)
		for range n {
			go func() { errs <- invoke(path, code) }()
		}
		return func() {
			for range n {
				if err := <-errs; err != nil {
					t.Error(err)
				}
			}
		}
	}
	wait := burst("?hold=1", 200)
	for range n {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("并发请求未全部进入")
		}
	}
	if got := state.GetActiveRequests(); got != n {
		t.Fatalf("在途计数 %d", got)
	}
	// 尚未拒绝新请求时，新请求仍应正常进入业务逻辑。
	if err := invoke("", 200); err != nil {
		t.Fatal(err)
	}
	state.StartRejectNew()
	burst("", 503)()
	if calls.Load() != n+1 || state.GetActiveRequests() != n {
		t.Fatal("拒绝的新请求进入了业务逻辑，或干扰了存量请求")
	}
	release()
	wait()
	if state.GetActiveRequests() != 0 {
		t.Fatal("排水结束后计数非零")
	}
	state.Resume()
	burst("", 200)()
	if state.GetActiveRequests() != 0 || calls.Load() != 2*n+1 {
		t.Fatal("恢复接流后请求数不符")
	}
}

func TestDrainExceptionalExits(t *testing.T) {
	state.Resume()
	for _, name := range []string{"panic", "abort", "cancel", "timeout"} {
		t.Run(name, func(t *testing.T) {
			r := gin.New()
			r.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) { c.AbortWithStatus(500) }), DrainGuard(), RequestTimeout(time.Millisecond))
			r.GET("/", func(c *gin.Context) {
				switch name {
				case "panic":
					panic("测试异常")
				case "abort":
					c.AbortWithStatus(403)
				default:
					<-c.Request.Context().Done()
					if name == "cancel" && !errors.Is(c.Request.Context().Err(), context.Canceled) {
						t.Error("请求应被取消")
					}
					c.AbortWithStatus(408)
				}
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "cancel" {
				cancel()
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
			want := map[string]int{"panic": 500, "abort": 403, "cancel": 408, "timeout": 408}
			if rec.Code != want[name] || state.GetActiveRequests() != 0 {
				t.Errorf("异常退出 HTTP %d，计数 %d", rec.Code, state.GetActiveRequests())
			}
		})
	}
}
