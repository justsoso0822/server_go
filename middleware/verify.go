package middleware

import (
	"net/http"
	"strconv"
	"strings"

	"app/service"
	"app/tools/autodb"

	"github.com/gin-gonic/gin"
)

// Verify 校验 login_key，登录接口本身跳过。
func Verify() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.HasSuffix(c.FullPath(), "/user/login") {
			c.Next()
			return
		}

		var uid int64
		if v := GetParamString(c, "uid", ""); v != "" {
			uid, _ = strconv.ParseInt(v, 10, 64)
		}
		ctx := autodb.WithLogUID(c.Request.Context(), uid)
		c.Request = c.Request.WithContext(ctx)

		result := service.VerifyLoginKey(ctx, service.AuthInput{
			UID:      uid,
			LoginKey: GetParamString(c, "login_key", ""),
			Platform: GetParamString(c, "platform", ""),
			Version:  GetParamString(c, "version", ""),
		})
		if result.Code != 0 {
			c.AbortWithStatusJSON(http.StatusOK, gin.H{"code": result.Code, "msg": result.Msg})
			return
		}

		c.Next()
	}
}
