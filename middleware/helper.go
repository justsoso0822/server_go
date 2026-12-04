package middleware

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// sensitiveParams 是日志里必须打码的参数名：凭证一旦落盘就可以被直接冒用。
var sensitiveParams = map[string]struct{}{
	"login_key": {},
	"password":  {},
	"passwd":    {},
	"token":     {},
	"secret":    {},
	"sign":      {},
}

// GetParams 返回请求参数快照：优先复用 Sign 存入 context 的 _params，
// 未走验签链的路由才现场收集。handler 通过它取值，保证与验签看到同一份数据。
func GetParams(c *gin.Context) map[string]any {
	if v, ok := c.Get("_params"); ok {
		if params, ok := v.(map[string]any); ok {
			return params
		}
	}
	return collectRequestParams(c)
}

// GetParamAny 原样返回参数值；缺失时返回 nil。
func GetParamAny(c *gin.Context, key string) any {
	return GetParams(c)[key]
}

// GetParamString 从参数快照取字符串；缺失或类型不符时返回 def。
func GetParamString(c *gin.Context, key, def string) string {
	if v, ok := GetParams(c)[key].(string); ok {
		return v
	}
	return def
}

// GetParamInt 从参数快照取 int；缺失或解析失败时返回 def。
func GetParamInt(c *gin.Context, key string, def int) int {
	v, ok := GetParams(c)[key].(string)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// GetParamInt64 从参数快照取 int64；缺失或解析失败时返回 def。
func GetParamInt64(c *gin.Context, key string, def int64) int64 {
	v, ok := GetParams(c)[key].(string)
	if !ok {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

// GetPathParamString 从 Gin 路由参数取字符串；缺失时返回 def。
// 路径参数不属于 query/form 的验签快照，因此单独从 c.Param 读取。
func GetPathParamString(c *gin.Context, key, def string) string {
	if v := c.Param(key); v != "" {
		return v
	}
	return def
}

// GetPathParamInt 从 Gin 路由参数取 int；缺失或解析失败时返回 def。
// 路径参数不属于 query/form 的验签快照，因此单独从 c.Param 读取。
func GetPathParamInt(c *gin.Context, key string, def int) int {
	v := GetPathParamString(c, key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// GetPathParamInt64 从 Gin 路由参数取 int64；缺失或解析失败时返回 def。
// 路径参数不属于 query/form 的验签快照，因此单独从 c.Param 读取。
func GetPathParamInt64(c *gin.Context, key string, def int64) int64 {
	v := GetPathParamString(c, key, "")
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

// collectRequestParams 只取每个 key 的第一个值：客户端签名协议是「一个 key 一个值」，
// 不支持 a=1&a=2 这种同名参数，服务端也不做合并，避免与含逗号的 JSON 值产生歧义。
func collectRequestParams(c *gin.Context) map[string]any {
	params := map[string]any{}
	for k, v := range c.Request.URL.Query() {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	if c.Request.Method == "POST" {
		_ = c.Request.ParseForm()
		for k, v := range c.Request.PostForm {
			if len(v) > 0 {
				params[k] = v[0]
			}
		}
	}
	return params
}

// getParamsForLog 复制日志用的参数快照，凭证类字段（sensitiveParams）打码。
func getParamsForLog(c *gin.Context) map[string]any {
	params := GetParams(c)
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
