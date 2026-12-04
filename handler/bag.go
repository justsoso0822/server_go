package handler

import (
	"app/middleware"
	"app/service"

	"github.com/gin-gonic/gin"
)

func GetBag(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	chapter := middleware.GetPathParamInt(c, "chapter", 0)

	if uid == 0 {
		fail(c, errParam)
		return
	}

	out, err := service.GetUserBag(ctx, uid, chapter)
	if err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, out)
}

func GetBagTp(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	chapter := middleware.GetPathParamInt(c, "chapter", 0)

	if uid == 0 {
		fail(c, errParam)
		return
	}

	out, err := service.GetUserBagTp(ctx, uid, chapter)
	if err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, out)
}

func GetGrid(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	chapter := middleware.GetPathParamInt(c, "chapter", 0)

	if uid == 0 {
		fail(c, errParam)
		return
	}

	out, err := service.GetGrid(ctx, uid, chapter)
	if err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, out)
}
