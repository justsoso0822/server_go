package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

func firstStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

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

// paramsForLog 返回 panic 日志用的参数快照。
// 优先复用 Sign 中间件解析好的 _params，避免在 panic 现场重新读取请求体；
// 请求还没走到验签链就 panic 时，退回现场收集（能拿到多少算多少）。
func paramsForLog(c *gin.Context) map[string]any {
	if v, ok := c.Get("_params"); ok {
		if params, ok := v.(map[string]any); ok {
			return redactParams(params)
		}
	}
	return redactParams(collectRequestParams(c))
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
