package handler

import (
	"time"

	"app/middleware"
	"app/service"

	"github.com/gin-gonic/gin"
)

func GameTime(c *gin.Context) {
	ok(c, gin.H{"now": time.Now().UnixMilli()})
}

func GameOnline(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	seconds := middleware.GetParamInt64(c, "seconds", 0)

	if uid == 0 || seconds < 0 {
		fail(c, errParam)
		return
	}

	if err := service.GameOnline(ctx, uid, seconds); err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, gin.H{"now": time.Now().UnixMilli()})
}
