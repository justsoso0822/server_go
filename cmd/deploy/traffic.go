package main

import (
	"context"
	"fmt"
	"time"
)

const gatewayPollInterval = 500 * time.Millisecond

// cutoverCompletedError 标记"新版本已接流，仅旧实例清理未完成"。
// 服务已经恢复，调用方据此把发布结果与真正的切流失败区分开。
type cutoverCompletedError struct{ err error }

func (e *cutoverCompletedError) Error() string { return e.err.Error() }
func (e *cutoverCompletedError) Unwrap() error { return e.err }

// 切换前旧路由始终可用。切换确认后只做排水，不能因清理失败误删新版本。
type trafficControl interface {
	gate(context.Context, slot, bool) error
	confirmGatewayRoute(context.Context, slot) error
	retire(context.Context, slot) error
}

func switchTraffic(ctx context.Context, ops trafficControl, old, target slot) error {
	fmt.Printf("[4/5] 放行 %s，等待网关确认\n", target.Color)
	err := ops.gate(ctx, target, true)
	if err == nil {
		err = ops.confirmGatewayRoute(ctx, target)
	}
	// Ctrl+C 终止发布，但必须给恢复或已提交的排水操作独立的执行机会。
	cleanup := context.WithoutCancel(ctx)
	if err != nil {
		if e := ops.gate(cleanup, target, false); e != nil {
			return fmt.Errorf("切流失败 %w，无法关闭新路由，已保留容器，请检查: %v", err, e)
		}
		if old.Color != "" {
			if e := ops.confirmGatewayRoute(cleanup, old); e != nil {
				return fmt.Errorf("切流失败 %w，旧路由恢复未确认，保留两个容器: %v", err, e)
			}
		}
		if e := ops.retire(cleanup, target); e != nil {
			return fmt.Errorf("切流失败 %w，清理新实例失败: %v", err, e)
		}
		return fmt.Errorf("切流失败，已撤回新实例: %w", err)
	}
	fmt.Println("[5/5] 确认切换，清理旧实例")
	if old.Color != "" {
		if err := ops.retire(cleanup, old); err != nil {
			return &cutoverCompletedError{err: fmt.Errorf("%s 已接流，旧实例 %s 未完成清理: %w", target.Color, old.Color, err)}
		}
	}
	return nil
}

func (cfg deployment) gate(ctx context.Context, s slot, open bool) error {
	if s.ID == "" {
		return fmt.Errorf("%s 缺少容器 ID，拒绝切流", s.Color)
	}
	if open {
		return cfg.command(ctx, "exec", s.ID, "touch", gateFile)
	}
	return cfg.command(ctx, "exec", s.ID, "rm", "-f", gateFile)
}

func (cfg deployment) confirmGatewayRoute(ctx context.Context, s slot) error {
	count := 0
	return poll(ctx, cfg.Release.CutoverTimeout, gatewayPollInterval, func(ctx context.Context) error {
		h, err := cfg.probeGatewayRoute(ctx)
		if err != nil || !h.matches(s, cfg.Env, true) {
			count = 0
			if err != nil {
				return err
			}
			return fmt.Errorf("网关期望 %s %s，收到 %+v", s.Color, s.Version, h)
		}
		count++
		if count < cfg.Release.CutoverConfirmations {
			return fmt.Errorf("网关确认 %d/%d", count, cfg.Release.CutoverConfirmations)
		}
		return nil
	})
}

// 只重试请求失败。收到未知颜色时由调用方拒绝操作，不能降级为离线清理。
func (cfg deployment) currentRoute(ctx context.Context, timeout time.Duration) (healthResponse, error) {
	var route healthResponse
	err := poll(ctx, timeout, gatewayPollInterval, func(ctx context.Context) error {
		var err error
		route, err = cfg.probeGatewayRoute(ctx)
		return err
	})
	return route, err
}
