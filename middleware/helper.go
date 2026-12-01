package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

func collectRequestParams(c *gin.Context) map[string]any {
	params := map[string]any{}
	for k, v := range c.Request.URL.Query() {
		params[k] = strings.Join(v, ",")
	}
	if c.Request.Method == "POST" {
		_ = c.Request.ParseForm()
		for k, v := range c.Request.PostForm {
			params[k] = strings.Join(v, ",")
		}
	}
	return params
}

func requestSign(params map[string]any) string {
	if s, ok := params["sign"].(string); ok {
		return s
	}
	return ""
}

// paramString 从参数快照里取字符串值，类型不符时返回空串。
func paramString(params map[string]any, key string) string {
	if v, ok := params[key].(string); ok {
		return v
	}
	return ""
}

// sensitiveParams 是日志里必须打码的参数名：凭证一旦落盘就可以被直接冒用。
var sensitiveParams = map[string]struct{}{
	"login_key": {},
	"password":  {},
	"passwd":    {},
	"token":     {},
	"secret":    {},
	"sign":      {},
}

// requestParams 返回验签链解析好的参数快照，没有时现场收集。
// 优先复用 Sign 中间件存进 context 的 _params，避免重复解析请求体。
func requestParams(c *gin.Context) map[string]any {
	if v, ok := c.Get("_params"); ok {
		if params, ok := v.(map[string]any); ok {
			return params
		}
	}
	return collectRequestParams(c)
}

// paramsForLog 返回日志用的参数快照，凭证类字段已打码。
func paramsForLog(c *gin.Context) map[string]any {
	return redactParams(requestParams(c))
}

func redactParams(params map[string]any) map[string]any {
	out := make(map[string]any, len(params))
	for k, v := range params {
		if _, hit := sensitiveParams[strings.ToLower(k)]; hit {
			out[k] = "***"
			continue
		}
		out[k] = v
	}
	return out
}
