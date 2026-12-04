package handler

import (
	"app/middleware"
	"app/service"
	"app/tools/autodb"

	"github.com/gin-gonic/gin"
)

func UserLogin(c *gin.Context) {
	ctx := c.Request.Context()
	uid := middleware.GetParamInt64(c, "uid", 0)
	loginKey := middleware.GetParamString(c, "login_key", "")
	openid := middleware.GetParamString(c, "openid", "")
	platform := middleware.GetParamString(c, "platform", "")
	version := middleware.GetParamString(c, "version", "")

	if uid == 0 || loginKey == "" || openid == "" || platform == "" || version == "" {
		fail(c, errParam)
		return
	}
	ctx = autodb.WithLogIdentity(ctx, uid, openid)
	c.Request = c.Request.WithContext(ctx)

	out, err := service.UserLogin(ctx, uid, loginKey, openid, platform, version)
	if err != nil {
		fail(c, err.Error())
		return
	}
	ok(c, out)
}
