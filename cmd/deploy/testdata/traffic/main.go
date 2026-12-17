// 仅供隔离集成测试使用。生产程序不注册这些路由。
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"app/bootstrap"
	"app/config"
	"app/handler"
	"app/middleware"
	"app/router"
	"app/state"
	"app/tools/autodb"
	"github.com/gin-gonic/gin"
)

func main() {
	if os.Getenv("APP_ENV") != "test" || os.Getenv("HC_TRAFFIC_FIXTURE") != "1" {
		panic("只能在临时测试容器中启动")
	}
	// 先核实依赖地址，防止单独运行测试程序时在已有环境建表或写入。
	name := os.Getenv("APP_NAME")
	cfg, err := config.Load()
	if err != nil || !strings.HasPrefix(name, "hc-flow-") ||
		!strings.Contains(cfg.Database["default"].DSN, "@tcp("+name+"-db:3306)/traffic?") ||
		cfg.Redis["default"].Address != name+"-cache:6379" {
		panic("测试容器只能连接本次创建的 MySQL 与 Redis")
	}
	app, err := bootstrap.New()
	if err != nil {
		panic(err)
	}
	defer app.Close()
	ctx := context.Background()
	db, err := autodb.DB(ctx)
	if err != nil {
		panic(err)
	}
	for _, q := range []string{
		"CREATE TABLE IF NOT EXISTS receipts (id BIGINT PRIMARY KEY, player INT NOT NULL)",
		"CREATE TABLE IF NOT EXISTS players (id INT PRIMARY KEY, balance INT NOT NULL)",
		"INSERT IGNORE INTO players VALUES (1,100),(2,200),(3,300),(4,400)",
	} {
		if err := db.Exec(q).Error; err != nil {
			panic(err)
		}
	}
	handler.MonitorReadiness(ctx)
	r := router.Setup(app)
	group := r.Group("/simulation", middleware.DrainGuard(), middleware.Sign(app.Config))
	group.GET("/read", work)
	group.POST("/write", work)
	// 刻意模拟不响应业务超时的慢请求。先通知客户端已进入旧实例，摘流后仍占用一个排水周期。
	group.GET("/hold", func(c *gin.Context) {
		c.Header("X-Slot", os.Getenv("APP_COLOR"))
		c.Status(200)
		c.Writer.Flush()
		deadline := time.Now().Add(50 * time.Second)
		for !state.IsRejecting() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !state.IsRejecting() {
			return
		}
		time.Sleep(1250 * time.Millisecond)
		fmt.Fprint(c.Writer, "completed")
	})
	if err := http.ListenAndServe(app.Config.Server.Address, r); err != nil {
		panic(err)
	}
}

func work(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseInt(c.Query("id"), 10, 64)
	if err != nil || id < 1 {
		c.AbortWithStatus(400)
		return
	}
	player := 1 + (id/4)%4
	db, err := autodb.DB(ctx)
	if err != nil {
		c.AbortWithStatus(503)
		return
	}
	rc, err := autodb.Redis(ctx)
	if err != nil {
		c.AbortWithStatus(503)
		return
	}
	n, err := rc.HIncrBy(ctx, "seen", c.Query("id"), 1).Result()
	if err != nil || n != 1 {
		c.AbortWithStatus(409)
		return
	}
	if c.Request.Method == http.MethodPost {
		if err := db.Exec("INSERT INTO receipts(id,player) VALUES (?,?)", id, player).Error; err != nil {
			c.AbortWithStatus(500)
			return
		}
	} else {
		var balance int64
		if err := db.Raw("SELECT balance FROM players WHERE id=?", player).Scan(&balance).Error; err != nil || balance != player*100 {
			c.AbortWithStatus(500)
			return
		}
	}
	c.JSON(200, gin.H{"id": id, "player": player, "color": os.Getenv("APP_COLOR"), "version": os.Getenv("APP_VERSION")})
}
