package main

import (
	"context"
	"fmt"
	"time"
)

// 离线判定只需确认网关是否有响应，不做完整的切流确认，因此单独限制探测时长。
const offlineRouteProbeTimeout = 5 * time.Second

func selectKeep(slots []slot, color string) (slot, slot, error) {
	if len(slots) != 2 || !validColor(color) {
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

// 手工恢复不修改网关，不启动新镜像。仅允许明确选定已就绪的保留实例。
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
	// 参数解析已保证 discard 不等于 keep，因此非空时必指向 other。
	if discard != "" && discard != other.Color {
		return fmt.Errorf("discard 颜色与清理目标不一致")
	}
	if other.Abnormal != "" && discard == "" {
		return cfg.abnormalSlotError(other)
	}
	// 先确认指定的实例实际有能力独立接流，不能只相信网关或容器名称。
	if err := cfg.checkKeeper(ctx, keep); err != nil {
		return fmt.Errorf("指定保留的 %s 实例不可用，未执行清理: %w", color, err)
	}
	// 网关有响应时必须与用户指定的保留颜色一致。连续探测避免因瞬时错误误删。
	route, err := cfg.currentRoute(ctx, min(cfg.Release.CutoverTimeout, offlineRouteProbeTimeout))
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
		if keep.Priority <= other.Priority {
			warning := fmt.Sprintf("警告：网关不可达，无法确认保留 %s 的优先级 %d 高于 %s 的 %d，可能删除实际接流实例", color, keep.Priority, other.Color, other.Priority)
			if discard == "" {
				return fmt.Errorf("%s。核实后需额外指定 discard=%s", warning, other.Color)
			}
			fmt.Println(warning)
		}
		fmt.Printf("网关不可达，根据显式指定保留 %s，准备清理 %s\n", color, other.Color)
	}
	// 网关确认可能耗时数秒，删除前再次确认保留实例仍能接流。
	if err := cfg.checkKeeper(ctx, keep); err != nil {
		return fmt.Errorf("删除前复检 %s 失败，未执行清理: %w", color, err)
	}
	if other.Abnormal != "" {
		// 再次核对同名容器的 ID 和状态。若已恢复，必须重新走正常排水流程。
		status, err := cfg.slotStatus(ctx, other)
		if err != nil {
			return err
		}
		if status != other.Abnormal {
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
	status, err := cfg.containerHealth(ctx, s.ID)
	if err != nil {
		return err
	}
	if status != "healthy" {
		return fmt.Errorf("%s 的 Docker 状态为 %s", s.Color, status)
	}
	if s.Priority > 0 {
		if _, err := cfg.exec(ctx, s, "test", "-f", gateFile); err != nil {
			return fmt.Errorf("放行标记缺失: %w", err)
		}
	}
	if _, err := cfg.request(ctx, s, "/health/ready", false); err != nil {
		return fmt.Errorf("就绪检查失败: %w", err)
	}
	if _, err := cfg.request(ctx, s, "/health/lb", false); err != nil {
		return fmt.Errorf("接流检查失败: %w", err)
	}
	d, err := cfg.detail(ctx, s)
	if err != nil {
		return fmt.Errorf("排水状态查询失败: %w", err)
	}
	if d.Rejecting || d.Draining {
		return fmt.Errorf("%s 已摘流", s.Color)
	}
	return nil
}
