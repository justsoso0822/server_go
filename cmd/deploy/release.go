package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

func deploy(rollback bool) {
	env, opts := parseArgs()
	if rollback && opts["version"] == "" {
		panic(&usageError{message: "回滚必须指定 version 版本号"})
	}
	cfg := newDeployment(env, opts)
	if env == "local" && opts["version"] == "" && cfg.ImageSource != "local" {
		panic(&usageError{message: "local 使用远程镜像时必须指定 version，只有本地构建会自动生成时间标签"})
	}
	cfg.Rollback = rollback
	// 启动前检查本机配置，缺少未入库文件时不应先重建网关。
	path := projectPath("manifest", "config", cfg.FileVars["APP_CONFIG_FILE"])
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		panic(fmt.Errorf("请先准备当前环境的配置文件 %s（可参考同名 .example 模板）", path))
	}
	ctx, stop := beginOperation(cfg.Env)
	defer stop()
	if err := cfg.release(ctx); err != nil {
		panic(err)
	}
	fmt.Printf("发布成功 %s %s，网关 http://localhost:%s\n", cfg.Env, cfg.Version, cfg.GatewayPublishedPort)
	if ctx.Err() == nil {
		cfg.cleanupOldImages(ctx)
	}
}

func (cfg deployment) release(ctx context.Context) error {
	slots, err := cfg.runningSlots(ctx)
	if err != nil {
		return err
	}
	// 预检查只读，禁止配置无效时先替换网关或清理残留实例。
	cfg.Priority = 100
	colors := []string{"blue"}
	if len(slots) == 1 {
		colors = []string{oppositeColor(slots[0].Color)}
	}
	if len(slots) == 2 {
		colors = []string{"blue", "green"}
	}
	for _, s := range slots {
		cfg.Priority = max(cfg.Priority, s.Priority+1)
	}
	for _, color := range colors {
		if err := cfg.validateCompose(ctx, color); err != nil {
			return err
		}
	}
	gateway, err := cfg.planGateway(ctx)
	if err != nil {
		return cfg.recoveryHint(err, len(slots))
	}
	fmt.Printf("[1/5] 准备镜像 %s，来源 %s\n", cfg.image(), cfg.ImageSource)
	if cfg.ImageSource == "remote" {
		if err := cfg.command(ctx, cfg.composeArgs(colors[0], "pull")...); err != nil {
			return err
		}
	} else if !cfg.Rollback {
		if err := cfg.buildImage(ctx); err != nil {
			return err
		}
	}
	fmt.Println("[2/5] 检查网关配置和健康状态")
	if err := cfg.applyGateway(ctx, gateway); err != nil {
		return cfg.recoveryHint(err, len(slots))
	}
	var old slot
	color := "blue"
	if len(slots) > 0 {
		old = slots[0]
		if len(slots) == 2 {
			// 上次可能中断在排水阶段。只有明确识别已退出服务的实例才允许复用槽位。
			var current healthResponse
			err := poll(ctx, cfg.CutoverTimeout, 500*time.Millisecond, func(ctx context.Context) error {
				h, err := cfg.probeGatewayRoute(ctx, cfg.GatewayPublishedPort)
				if err != nil {
					return err
				}
				if h.Color != "blue" && h.Color != "green" {
					return fmt.Errorf("网关返回了未知颜色 %q", h.Color)
				}
				current = h
				return nil
			})
			if err != nil {
				return cfg.recoveryHint(err, len(slots))
			}
			other := slots[1]
			if current.Color == other.Color {
				old, other = other, old
			}
			if err := cfg.confirmGatewayRoute(ctx, old); err != nil {
				return cfg.recoveryHint(err, len(slots))
			}
			detail, err := cfg.detail(ctx, other)
			if err != nil {
				return err
			}
			// 中断可能发生在预热阶段，或新路由已确认但旧实例尚未收到排水指令。
			if !detail.Rejecting && old.Priority <= other.Priority {
				if other.Priority == 0 {
					return fmt.Errorf("旧版双实例的活动路由不明确，保留两个容器")
				}
				if _, err := cfg.exec(ctx, other, "test", "!", "-f", gateFile); err != nil {
					return fmt.Errorf("蓝绿实例同时运行，不能确认 %s 已拒绝新请求，保留两者并停止发布: %w", other.Color, err)
				}
			}
			if err := cfg.retire(ctx, other); err != nil {
				return err
			}
		}
		color = oppositeColor(old.Color)
	}
	target := slot{Color: color, Version: cfg.Version, Port: cfg.AppPort, Priority: cfg.Priority}
	fmt.Printf("[3/5] 启动并检查 %s\n", color)
	// 禁止隐式拉取及复用旧容器的放行标记。回滚也必须使用指定的现有镜像。
	if err := cfg.command(ctx, cfg.composeArgs(color, "up", "-d", "--force-recreate", "--pull", "never")...); err != nil {
		return errors.Join(fmt.Errorf("启动 %s 失败，尚未放行流量: %w", color, err), cfg.remove(context.WithoutCancel(ctx), target))
	}
	fmt.Printf("正在预热 %s %s\n", color, cfg.Version)
	if err := cfg.waitForHealthy(ctx, target); err != nil {
		return errors.Join(err, cfg.remove(context.WithoutCancel(ctx), target))
	}
	return switchTraffic(ctx, cfg, old, target)
}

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
			return fmt.Errorf("%s 已接流，旧实例 %s 未完成清理: %w", target.Color, old.Color, err)
		}
	}
	return nil
}

func poll(ctx context.Context, timeout, interval time.Duration, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for ctx.Err() == nil {
		last = check(ctx)
		if last == nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
	return errors.Join(ctx.Err(), last)
}

func (cfg deployment) exec(ctx context.Context, s slot, args ...string) (string, error) {
	name := s.ID
	if name == "" {
		name = appContainerName(cfg.AppName, s.Color)
	}
	return cfg.output(ctx, append([]string{"exec", name}, args...)...)
}

func (cfg deployment) request(ctx context.Context, s slot, path string, post bool) (string, error) {
	args := []string{"wget", "-q", "-O-", "--timeout=3"}
	if post {
		args = append(args, "--post-data=")
	}
	return cfg.exec(ctx, s, append(args, "http://127.0.0.1:"+s.Port+path)...)
}

func (cfg deployment) waitForHealthy(ctx context.Context, s slot) error {
	return poll(ctx, cfg.HealthTimeout, time.Second, func(ctx context.Context) error {
		if _, err := cfg.request(ctx, s, "/health/ready", false); err != nil {
			return err
		}
		raw, err := cfg.request(ctx, s, "/health", false)
		if err != nil {
			return err
		}
		var h healthResponse
		if err = json.Unmarshal([]byte(raw), &h); err != nil {
			return err
		}
		if h.Color != s.Color || h.Version != s.Version || h.Environment != cfg.Env {
			// 旧版镜像没有编译版本和 environment，只允许显式回滚按原标签使用。
			if cfg.Rollback && h.Environment == "" && h.Color == s.Color && h.Version == s.Version {
				fmt.Println("当前回滚镜像使用旧版健康接口，无法核实编译版本")
				return nil
			}
			return fmt.Errorf("容器实际环境或编译版本不匹配，收到 %+v", h)
		}
		return nil
	})
}

func (cfg deployment) gate(ctx context.Context, s slot, open bool) error {
	name := appContainerName(cfg.AppName, s.Color)
	if open {
		return cfg.command(ctx, "exec", name, "touch", gateFile)
	}
	return cfg.command(ctx, "exec", name, "rm", "-f", gateFile)
}

func (cfg deployment) confirmGatewayRoute(ctx context.Context, s slot) error {
	count := 0
	return poll(ctx, cfg.CutoverTimeout, 500*time.Millisecond, func(ctx context.Context) error {
		h, err := cfg.probeGatewayRoute(ctx, cfg.GatewayPublishedPort)
		if err != nil || h.Color != s.Color || h.Version != s.Version || (h.Environment != "" && h.Environment != cfg.Env) {
			count = 0
			if err != nil {
				return err
			}
			return fmt.Errorf("网关期望 %s %s，收到 %+v", s.Color, s.Version, h)
		}
		count++
		if count < cfg.CutoverConfirmations {
			return fmt.Errorf("网关确认 %d/%d", count, cfg.CutoverConfirmations)
		}
		return nil
	})
}

type drainDetail struct {
	Draining       bool
	Color          string
	Rejecting      bool
	ActiveRequests *int64
}

func (cfg deployment) detail(ctx context.Context, s slot) (drainDetail, error) {
	var d drainDetail
	raw, err := cfg.request(ctx, s, "/health/detail", false)
	if err != nil {
		return d, err
	}
	return parseDetail(raw, s.Color)
}

func parseDetail(raw, color string) (drainDetail, error) {
	var d drainDetail
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return d, err
	}
	if d.Color != color || d.ActiveRequests == nil || *d.ActiveRequests < 0 {
		return d, fmt.Errorf("%s 排水状态不完整", color)
	}
	return d, nil
}

func (d drainDetail) drained() bool {
	return d.Rejecting && d.ActiveRequests != nil && *d.ActiveRequests == 0
}

func (cfg deployment) retire(ctx context.Context, s slot) error {
	if s.Abnormal != "" {
		return cfg.abnormalSlotError(s)
	}
	fmt.Printf("等待 %s 排空请求\n", s.Color)
	absent := false
	err := poll(ctx, cfg.DrainTimeout, time.Second, func(ctx context.Context) error {
		_, err := cfg.request(ctx, s, "/internal/control/reject-new-requests", true)
		var d drainDetail
		if err == nil {
			d, err = cfg.detail(ctx, s)
		}
		if err != nil {
			// exec 出错时使用独立的 Docker 状态查询，仅明确退出或不存在才能跳过排水。
			name := appContainerName(cfg.AppName, s.Color)
			raw, inspectErr := cfg.output(ctx, "ps", "-a", "--no-trunc", "--format", "{{.Names}} {{.ID}} {{.State}}")
			if inspectErr != nil {
				return errors.Join(err, inspectErr)
			}
			status := containerStatus(raw, name, s.ID)
			switch status {
			case "absent":
				absent = true
				return nil
			case "exited", "dead":
				return nil
			default:
				return fmt.Errorf("%s 状态 %s，探测失败: %w", name, status, err)
			}
		}
		if !d.drained() {
			return fmt.Errorf("%s 拒绝新请求=%t，在途请求=%d", s.Color, d.Rejecting, *d.ActiveRequests)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("未确认 %s 排水完成，保留容器: %w", s.Color, err)
	}
	if absent {
		return nil
	}
	return cfg.remove(ctx, s)
}

func (cfg deployment) remove(ctx context.Context, s slot) error {
	// 已检查过的实例按不可变 ID 操作，避免清理误伤随后创建的同名容器。
	if s.ID != "" {
		if err := cfg.command(ctx, "stop", s.ID); err != nil {
			return err
		}
		return cfg.command(ctx, "rm", s.ID)
	}
	return cfg.command(ctx, cfg.composeArgs(s.Color, "rm", "-s", "-f", s.Color)...)
}

// 空列表只有在 docker ps -a 成功时才表示容器不存在。替换或异常状态一律保留。
func containerStatus(raw, name, id string) string {
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return "unknown"
		}
		if fields[0] == name {
			if id != "" && fields[1] != id {
				return "replaced"
			}
			return fields[2]
		}
	}
	return "absent"
}
