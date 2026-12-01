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

		// 复用 Sign 中间件解析好的参数快照，取值规则与验签保持一致。
		params := getParams(c)
		var uid int64
		if v := getParamString(params, "uid"); v != "" {
			uid, _ = strconv.ParseInt(v, 10, 64)
		}
		ctx := autodb.WithLogUID(c.Request.Context(), uid)
		c.Request = c.Request.WithContext(ctx)

		result := service.VerifyLoginKey(ctx, service.AuthInput{
			UID:      uid,
			LoginKey: getParamString(params, "login_key"),
			Platform: getParamString(params, "platform"),
			Version:  getParamString(params, "version"),
		})
		if result.Code != 0 {
			c.AbortWithStatusJSON(http.StatusOK, gin.H{"code": result.Code, "msg": result.Msg})
			return
		}

		c.Next()
	}
}
