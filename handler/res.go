package handler

import (
	"app/define"
	"app/middleware"
	"app/service"

	"github.com/gin-gonic/gin"
)

func AddTili(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	if uid == 0 {
		fail(c, errParam)
		return
	}
	out, err := service.UpdateRes(ctx, uid, []define.ResItem{{Type: 4, Count: 50}}, "测试增加体力")
	if err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, gin.H{"res": out["res"], "changes": out["changes"]})
}

func AddGold(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	if uid == 0 {
		fail(c, errParam)
		return
	}
	out, err := service.UpdateRes(ctx, uid, []define.ResItem{{Type: 2, Count: 50}}, "测试增加金币")
	if err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, gin.H{"res": out["res"], "changes": out["changes"]})
}

func AddDiamond(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	if uid == 0 {
		fail(c, errParam)
		return
	}
	out, err := service.UpdateRes(ctx, uid, []define.ResItem{{Type: 1, Count: 50}}, "测试增加钻石")
	if err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, gin.H{"res": out["res"], "changes": out["changes"]})
}
