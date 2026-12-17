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
	Environment string `json:"environment"`
	Color       string `json:"color"`
	Version     string `json:"version"`
}

// 通过网关探测当前实际路由到的应用颜色和版本。
// 使用实例注入的 HTTP 客户端，超时和取消信号均能终止探测。
func (cfg deployment) probeGatewayRoute(ctx context.Context) (healthResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%s/health", cfg.GatewayPublishedPort), nil)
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
	return hr, nil
}
