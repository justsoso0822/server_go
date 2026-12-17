package handler

import (
	"context"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"app/state"
	"app/tools/autodb"

	"github.com/gin-gonic/gin"
)

var startTime = time.Now()

// 镜像构建时写入，不能由容器运行时的 APP_VERSION 冒充。
var buildVersion = "dev"
var readyUntil atomic.Int64

// 探测与外部请求解耦，避免每次访问健康端点都查询所有数据库。
func MonitorReadiness(ctx context.Context) {
	// bootstrap 已检查全部依赖，首次周期探测前允许接流。
	markReady(true)
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				probe, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := autodb.CheckReady(probe)
				cancel()
				markReady(err == nil)
			}
		}
	}()
}

func markReady(ok bool) {
	if !ok {
		readyUntil.Store(0)
		return
	}
	readyUntil.Store(time.Now().Add(12 * time.Second).UnixNano())
}

func ready() bool { return time.Now().UnixNano() < readyUntil.Load() }

func HealthReady(c *gin.Context) {
	if !ready() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"ok": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func Health(c *gin.Context) {
	if !ready() || state.IsRejecting() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"color":       getenv("APP_COLOR", "unknown"),
		"version":     buildVersion,
		"environment": os.Getenv("APP_ENV"),
		"pid":         os.Getpid(),
		"uptime":      int(time.Since(startTime).Seconds()),
		"timestamp":   time.Now().Format(time.DateTime),
	})
}

func HealthDetail(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":         "ok",
		"color":          getenv("APP_COLOR", "unknown"),
		"pid":            os.Getpid(),
		"uptime":         int(time.Since(startTime).Seconds()),
		"timestamp":      time.Now().Format(time.DateTime),
		"draining":       state.IsTrafficShift(),
		"rejecting":      state.IsRejecting(),
		"activeRequests": state.GetActiveRequests(),
	})
}

func HealthLb(c *gin.Context) {
	if !ready() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
		return
	}
	if state.IsTrafficShift() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "draining"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func TrafficShift(c *gin.Context) {
	state.StartTrafficShift()
	c.JSON(http.StatusOK, gin.H{"ok": true, "state": "traffic-shift"})
}

func RejectNew(c *gin.Context) {
	state.StartRejectNew()
	c.JSON(http.StatusOK, gin.H{"ok": true, "state": "reject-new-requests"})
}

func ResumeTraffic(c *gin.Context) {
	state.Resume()
	c.JSON(http.StatusOK, gin.H{"ok": true, "state": "resume-traffic"})
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
