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
func (cfg deployment) probeGatewayRoute(ctx context.Context, port string) (healthResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%s/health", port), nil)
	if err != nil {
		return healthResponse{}, err
	}
	resp, err := cfg.runtimeContext().probeClient.Do(req)
	if err != nil {
		return healthResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return healthResponse{}, fmt.Errorf("/health returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return healthResponse{}, err
	}
	var hr healthResponse
	if err := json.Unmarshal(body, &hr); err != nil {
		return healthResponse{}, fmt.Errorf("parse /health response: %w", err)
	}
	if hr.Color == "" {
		return healthResponse{}, fmt.Errorf("/health response missing color field")
	}
	return hr, nil
}
