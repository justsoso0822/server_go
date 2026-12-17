package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// 解析 /health 接口返回的 JSON。
type healthResponse struct {
	Status      string `json:"status"`
	Environment string `json:"environment"`
	Color       string `json:"color"`
	Version     string `json:"version"`
}

func (h healthResponse) healthy() bool {
	return h.Status == "ok" || (h.Environment == "" && h.Status == "")
}

// 旧版接口缺少环境字段，只有显式回滚或核对已有路由时允许兼容。
func (h healthResponse) matches(s slot, env string, allowLegacy bool) bool {
	envMatches := h.Environment == env || (allowLegacy && h.Environment == "")
	return h.healthy() && envMatches && h.Color == s.Color && h.Version == s.Version
}

// 通过网关探测当前实际路由到的应用颜色和版本。
// 使用实例注入的 HTTP 客户端，超时和取消信号均能终止探测。
func (cfg deployment) probeGatewayRoute(ctx context.Context) (healthResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%s/health", cfg.Gateway.PublishedPort), nil)
	if err != nil {
		return healthResponse{}, err
	}
	resp, err := cfg.probeClient.Do(req)
	if err != nil {
		return healthResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return healthResponse{}, fmt.Errorf("/health 返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return healthResponse{}, err
	}
	var hr healthResponse
	if err := json.Unmarshal(body, &hr); err != nil {
		return healthResponse{}, fmt.Errorf("解析 /health 响应失败: %w", err)
	}
	if hr.Color == "" {
		return healthResponse{}, fmt.Errorf("/health 响应缺少颜色字段")
	}
	// 保留可识别的路由，避免清理时将异常的成功响应当作网关离线。
	if resp.StatusCode != http.StatusOK {
		hr.Status = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return hr, nil
}
