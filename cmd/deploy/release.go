package main

import (
	"context"
	"errors"
	"fmt"
	"os"
)

func (cfg deployment) recoveryHint(err error, count int) error {
	if count != 2 {
		return err
	}
	return fmt.Errorf("蓝绿实例均在运行，已保留两者: %w。核实保留实例后可执行 cleanup %s keep=blue 或 keep=green，-f 仅用于网关配置变更", err, cfg.Env)
}

func (cfg deployment) gatewayFailureHint(err error, count int) error {
	if count != 2 {
		return err
	}
	return fmt.Errorf("%w。蓝绿应用实例均未修改，请先处理网关问题后重试", err)
}

// 双实例恢复前无法确定当前流量归属，必须先验证两种可能的目标。
// 返回两个候选是为了在删除任何容器之前完成全部预检：recoverSlots 会清理一侧，
// 若等到那时才校验配置，失败就已经造成了不可逆的实例变更。
func (cfg deployment) releaseTargets(slots []slot) []slot {
	target := slot{Color: blue, Version: cfg.Options.Version, Port: cfg.App.Port, Priority: initialPriority}
	for _, s := range slots {
		target.Priority = max(target.Priority, s.Priority+1)
	}
	if len(slots) == 1 {
		target.Color = oppositeColor(slots[0].Color)
	}
	if len(slots) < 2 {
		return []slot{target}
	}
	other := target
	target.Color, other.Color = blue, green
	return []slot{target, other}
}

func (cfg deployment) release(ctx context.Context) error {
	path := cfg.projectPath("manifest", "config", cfg.App.ConfigFile)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("请先准备当前环境的配置文件 %s（可参考同名 .example 模板）", path)
	}
	slots, err := cfg.runningSlots(ctx)
	if err != nil {
		return err
	}
	targets := cfg.releaseTargets(slots)
	if targets[0].Priority >= priorityLimit {
		return fmt.Errorf("新路由优先级已达到上限，停止发布")
	}
	for _, target := range targets {
		if err := cfg.validateCompose(ctx, target); err != nil {
			return err
		}
	}
	gateway, err := cfg.planGateway(ctx)
	if err != nil {
		return cfg.gatewayFailureHint(err, len(slots))
	}
	fmt.Printf("[1/5] 准备镜像 %s，来源 %s\n", cfg.image(), cfg.Image.Source)
	if cfg.Image.Source == "remote" {
		if err := cfg.write(ctx, cfg.appCompose(targets[0], "pull")); err != nil {
			return err
		}
	} else if !cfg.Options.Rollback {
		if err := cfg.buildImage(ctx); err != nil {
			return err
		}
	}
	fmt.Println("[2/5] 检查网关配置和健康状态")
	if err := cfg.applyGateway(ctx, gateway); err != nil {
		return cfg.gatewayFailureHint(err, len(slots))
	}

	var old slot
	target := targets[0]
	switch len(slots) {
	case 1:
		old = slots[0]
	case 2:
		fmt.Println("检测到蓝绿双实例，先确认接流侧并排水清理另一侧，再复用槽位")
		old, err = cfg.recoverSlots(ctx, slots)
		if err != nil {
			return err
		}
		if target.Color == old.Color {
			target = targets[1]
		}
	}
	fmt.Printf("[3/5] 启动并检查 %s\n", target.Color)
	up := cfg.appCompose(target, "up", "-d", "--force-recreate", "--pull", "never")
	if err := cfg.write(ctx, up); err != nil {
		return fmt.Errorf("启动 %s 失败，尚未放行流量，未按名称清理容器: %w", target.Color, err)
	}
	// 只在成功创建并核对身份后才允许操作新实例。后续探测、放行、撤回和删除均绑定同一 ID。
	actual, err := cfg.inspectSlot(context.WithoutCancel(ctx), target.Color)
	if err != nil {
		return fmt.Errorf("无法确认新实例 %s，保留容器: %w", target.Color, err)
	}
	if actual.ID == "" || actual.Abnormal != "" || actual.Version != target.Version || actual.Port != target.Port || actual.Priority != target.Priority {
		return fmt.Errorf("新实例 %s 的身份、状态或路由优先级不符，保留容器", target.Color)
	}
	fmt.Printf("正在预热 %s %s\n", actual.Color, actual.Version)
	if err := cfg.waitForHealthy(ctx, actual); err != nil {
		return errors.Join(err, cfg.remove(context.WithoutCancel(ctx), actual))
	}
	return switchTraffic(ctx, cfg, old, actual)
}

// 上次可能中断在排水阶段，确认活动路由且清理另一侧后才能复用槽位。
func (cfg deployment) recoverSlots(ctx context.Context, slots []slot) (slot, error) {
	current, err := cfg.currentRoute(ctx, cfg.Release.CutoverTimeout)
	if err != nil {
		return slot{}, cfg.recoveryHint(err, len(slots))
	}
	old, other, err := selectKeep(slots, current.Color)
	if err != nil {
		return slot{}, cfg.recoveryHint(fmt.Errorf("网关返回了未知颜色 %q", current.Color), len(slots))
	}
	if err := cfg.checkKeeper(ctx, old); err != nil {
		return slot{}, cfg.recoveryHint(fmt.Errorf("接流实例 %s 不可用: %w", old.Color, err), len(slots))
	}
	if err := cfg.confirmGatewayRoute(ctx, old); err != nil {
		return slot{}, cfg.recoveryHint(err, len(slots))
	}
	detail, err := cfg.detail(ctx, other)
	if err != nil {
		return slot{}, cfg.recoveryHint(err, len(slots))
	}
	// 中断可能发生在预热阶段，或新路由已确认但旧实例尚未收到排水指令。
	if !detail.Rejecting && old.Priority <= other.Priority {
		if other.Priority == 0 {
			return slot{}, cfg.recoveryHint(fmt.Errorf("旧版双实例的活动路由不明确，保留两个容器"), len(slots))
		}
		if _, err := cfg.exec(ctx, other, "test", "!", "-f", gateFile); err != nil {
			return slot{}, fmt.Errorf("蓝绿实例同时运行，不能确认 %s 已拒绝新请求，保留两者并停止发布: %w", other.Color, err)
		}
	}
	// 网关确认和残留实例检查期间，接流侧可能已摘流或失去就绪状态。
	if err := cfg.checkKeeper(ctx, old); err != nil {
		return slot{}, cfg.recoveryHint(fmt.Errorf("排水前复检 %s 失败: %w", old.Color, err), len(slots))
	}
	// 已决定清理另一侧，与 switchTraffic 一致：中断不能半途留下未排水的容器。
	if err := cfg.retire(context.WithoutCancel(ctx), other); err != nil {
		return slot{}, fmt.Errorf("双实例恢复期间清理 %s 失败，请检查两侧容器状态后再继续: %w", other.Color, err)
	}
	return old, nil
}
