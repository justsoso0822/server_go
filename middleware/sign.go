package middleware

import (
	"crypto/hmac"
	"net/http"

	"app/config"
	"app/tools/sign"

	"github.com/gin-gonic/gin"
)

// 校验请求的 HMAC-SHA256 签名。
func Sign(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		params := collectRequestParams(c)
		// 存入 context 供下游中间件（ReplayGuard）复用，避免重复解析。
		c.Set("_params", params)
		_sign := GetParamString(c, "sign", "")
		c.Set("_sign", _sign)
		if _sign == "" {
			c.AbortWithStatusJSON(http.StatusOK, gin.H{"code": -1, "msg": "非法调用1"})
			return
		}

		delete(params, "sign")
		payload := sign.BuildParams(params)

		for _, secret := range cfg.App.Keys {
			if secret != "" && hmac.Equal([]byte(sign.SHA256Hex(payload, secret)), []byte(_sign)) {
				c.Next()
				return
			}
		}
		c.AbortWithStatusJSON(http.StatusOK, gin.H{"code": -1, "msg": "非法调用2"})
	}
}
