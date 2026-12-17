package main

import (
	"context"
	"fmt"
	"time"
)

// 手工恢复不修改网关，不启动新镜像。仅允许明确选定已就绪的保留实例。
func cleanup() {
	env, opts := parseArgs()
	cfg := deployment{deployConfig: must(loadDeployConfig(env))}
	ctx, done := beginOperation(env)
	defer done()
	if err := cfg.cleanupSlots(ctx, opts["keep"], opts["offline"] == "true", opts["discard"]); err != nil {
		panic(err)
	}
}

func (cfg deployment) recoveryHint(err error, count int) error {
	if count != 2 {
		return err
	}
	return fmt.Errorf("蓝绿实例均在运行，已保留两者: %w。核实保留实例后可执行 cleanup %s keep=blue 或 keep=green，-f 仅用于网关配置变更", err, cfg.Env)
}

func selectKeep(slots []slot, color string) (slot, slot, error) {
	if len(slots) != 2 || (color != "blue" && color != "green") {
		return slot{}, slot{}, fmt.Errorf("清理要求蓝绿两个实例均存在，并指定 keep=blue 或 keep=green")
	}
	keep, other := slots[0], slots[1]
	if other.Color == color {
		keep, other = other, keep
	}
	if keep.Color != color || other.Color != oppositeColor(color) {
		return slot{}, slot{}, fmt.Errorf("槽位状态异常")
	}
	return keep, other, nil
}

func (cfg deployment) abnormalSlotError(s slot) error {
	return fmt.Errorf("%s 状态为 %s。如另一实例已就绪，核实后可执行 cleanup %s keep=%s discard=%s。该操作跳过异常实例排水，可能丢失在途请求", s.Color, s.Abnormal, cfg.Env, oppositeColor(s.Color), s.Color)
}

func (cfg deployment) cleanupSlots(ctx context.Context, color string, offline bool, discard string) error {
	slots, err := cfg.inspectSlots(ctx)
	if err != nil {
		return err
	}
	keep, other, err := selectKeep(slots, color)
	if err != nil {
		return err
	}
	if keep.Abnormal != "" {
		return fmt.Errorf("不能保留异常实例 %s (%s)", keep.Color, keep.Abnormal)
	}
	if discard != "" && discard != other.Color {
		return fmt.Errorf("discard 颜色与清理目标不一致")
	}
	if other.Abnormal != "" && discard != other.Color {
		return cfg.abnormalSlotError(other)
	}
	// 先确认指定的实例实际有能力独立接流，不能只相信网关或容器名称。
	if err := cfg.checkKeeper(ctx, keep); err != nil {
		return fmt.Errorf("指定保留的 %s 实例不可用，未执行清理: %w", color, err)
	}
	// 网关有响应时必须与用户指定的保留颜色一致。连续探测避免因瞬时错误误删。
	var route healthResponse
	err = poll(ctx, min(cfg.CutoverTimeout, 5*time.Second), 500*time.Millisecond, func(ctx context.Context) error {
		var e error
		route, e = cfg.probeGatewayRoute(ctx, cfg.GatewayPublishedPort)
		return e
	})
	if err == nil {
		if route.Color != color || route.Version != keep.Version {
			return fmt.Errorf("当前接流实例为 %s %s，与保留目标不符，已拒绝清理", route.Color, route.Version)
		}
		if err := cfg.confirmGatewayRoute(ctx, keep); err != nil {
			return err
		}
	} else {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !offline {
			return fmt.Errorf("网关不可达，无法确认流量归属。确认要保留 %s、排空并删除 %s 后，可执行 cleanup %s keep=%s offline=true: %w", color, other.Color, cfg.Env, color, err)
		}
		if keep.Priority < other.Priority {
			warning := fmt.Sprintf("警告：网关不可达，保留 %s 的优先级 %d 低于 %s 的 %d，可能删除实际接流实例", color, keep.Priority, other.Color, other.Priority)
			if discard != other.Color {
				return fmt.Errorf("%s。核实后需额外指定 discard=%s", warning, other.Color)
			}
			fmt.Println(warning)
		}
		fmt.Printf("网关不可达，根据显式指定保留 %s，准备清理 %s\n", color, other.Color)
	}
	if err := cfg.checkKeeper(ctx, keep); err != nil {
		return err
	}
	if other.Abnormal != "" {
		// 再次核对同名容器的 ID 和状态。若已恢复，必须重新走正常排水流程。
		raw, err := cfg.output(ctx, "ps", "-a", "--no-trunc", "--format", "{{.Names}} {{.ID}} {{.State}}")
		if err != nil {
			return err
		}
		if containerStatus(raw, appContainerName(cfg.AppName, other.Color), other.ID) != other.Abnormal {
			return fmt.Errorf("%s 身份或状态已变化，拒绝强制清理，请重新检查", other.Color)
		}
		fmt.Printf("警告：按明确指定强制删除 %s (%s)，未排水\n", other.Color, other.Abnormal)
		if err := cfg.command(ctx, "rm", "-f", other.ID); err != nil {
			return err
		}
	} else if err := cfg.retire(ctx, other); err != nil {
		return err
	}
	fmt.Printf("已保留 %s %s，清理 %s 完成\n", color, keep.Version, other.Color)
	return nil
}

func (cfg deployment) checkKeeper(ctx context.Context, s slot) error {
	status, err := cfg.output(ctx, "inspect", "--format", "{{.State.Health.Status}}", s.ID)
	if err != nil {
		return err
	}
	if status != "healthy" {
		return fmt.Errorf("%s 的 Docker 状态为 %s", s.Color, status)
	}
	if s.Priority > 0 {
		if _, err := cfg.exec(ctx, s, "test", "-f", gateFile); err != nil {
			return err
		}
	}
	if _, err := cfg.request(ctx, s, "/health/ready", false); err != nil {
		return err
	}
	if _, err := cfg.request(ctx, s, "/health/lb", false); err != nil {
		return err
	}
	d, err := cfg.detail(ctx, s)
	if err != nil {
		return err
	}
	if d.Rejecting || d.Draining {
		return fmt.Errorf("%s 已摘流", s.Color)
	}
	return nil
}
