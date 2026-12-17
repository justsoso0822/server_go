package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	blue            = "blue"
	green           = "green"
	initialPriority = 100
	// 应用路由优先级上限。必须低于 traefik.dashboard.yaml 中 Dashboard 路由的优先级，
	// 否则发布次数累积后应用的 PathPrefix(`/`) 会先于 Dashboard 匹配。
	// 读取旧实例和创建新路由都必须低于此值。
	priorityLimit = 1<<31 - 1 - 1000
)

func validColor(color string) bool { return color == blue || color == green }

func (cfg deployment) abnormalSlotError(s slot) error {
	return fmt.Errorf("%s 状态为 %s。如另一实例已就绪，核实后可执行 cleanup %s keep=%s discard=%s。该操作跳过异常实例排水，可能丢失在途请求", s.Color, s.Abnormal, cfg.Env, oppositeColor(s.Color), s.Color)
}

// 旧版共用路由没有优先级标签，Priority 记为 0。
type slot struct {
	Color, Version, Port string
	Priority             int
	ID                   string
	// 非空时仅可通过显式恢复流程处理。created 在发布路径被 runningSlots 过滤（槽位可复用），
	// 在清理路径被 inspectSlots 保留（视为异常，需 discard 确认），两条路径语义不同。
	Abnormal string
}

func (cfg deployment) runningSlots(ctx context.Context) ([]slot, error) {
	slots, err := cfg.inspectSlots(ctx)
	if err != nil {
		return nil, err
	}
	// created 从未启动，发布时可直接复用其槽位。
	var result []slot
	for _, s := range slots {
		if s.Abnormal == "created" {
			continue
		}
		result = append(result, s)
	}
	// 只在双实例时拦截异常：单实例异常有意放行，让新版本先接流恢复服务，
	// 旧实例随后由 retire 拒绝清理并提示 cleanup discard，而不是把服务卡在不可用状态。
	if len(result) == 2 {
		if err := cfg.slotIssue(result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (cfg deployment) slotIssue(slots []slot) error {
	if len(slots) == 2 && slots[0].Abnormal != "" && slots[1].Abnormal != "" {
		return fmt.Errorf("蓝绿实例均处于异常状态（%s=%s，%s=%s），请先恢复其中一侧后再发布或清理", slots[0].Color, slots[0].Abnormal, slots[1].Color, slots[1].Abnormal)
	}
	for _, s := range slots {
		if s.Abnormal != "" {
			return cfg.abnormalSlotError(s)
		}
	}
	return nil
}

func (cfg deployment) inspectSlots(ctx context.Context) ([]slot, error) {
	var slots []slot
	names, err := cfg.containerNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, color := range []string{blue, green} {
		name := appContainerName(cfg.App.Name, color)
		if !hasLine(names, name) {
			continue
		}
		s, err := cfg.inspectSlot(ctx, color)
		if err != nil {
			return nil, err
		}
		if s.ID != "" {
			slots = append(slots, s)
		}
	}
	return slots, nil
}

func (cfg deployment) validateSlotIdentity(color string, labels, vars map[string]string) error {
	owned := labels["com.docker.compose.project"] == cfg.App.Name && labels["com.docker.compose.service"] == color
	matches := vars["APP_ENV"] == cfg.Env && vars["APP_COLOR"] == color && vars["APP_CONFIG_FILE"] == cfg.App.ConfigFile
	if !owned || !matches || vars["APP_PORT"] == "" || vars["APP_VERSION"] == "" {
		return fmt.Errorf("已有容器 %s 与目标环境 %s 不一致，已停止发布", appContainerName(cfg.App.Name, color), cfg.Env)
	}
	return nil
}

// inspectSlot 的三种结果需要调用方分别处理：
// 已停止返回 (零值, nil)，异常返回 (带 Abnormal, nil)，身份不符或解析失败返回 (零值, err)。
func (cfg deployment) inspectSlot(ctx context.Context, color string) (slot, error) {
	name := appContainerName(cfg.App.Name, color)
	raw, err := cfg.output(ctx, "inspect", "--format", "{{json .}}", name)
	if err != nil {
		return slot{}, err
	}
	var info struct {
		ID     string
		Config struct {
			Env    []string
			Labels map[string]string
		}
		State struct {
			Running, Restarting, Paused bool
			Status                      string
		}
	}
	if err = json.Unmarshal([]byte(raw), &info); err != nil {
		return slot{}, err
	}
	vars := map[string]string{}
	for _, line := range info.Config.Env {
		k, v, _ := strings.Cut(line, "=")
		vars[k] = v
	}
	if err := cfg.validateSlotIdentity(color, info.Config.Labels, vars); err != nil {
		return slot{}, err
	}
	if info.ID == "" {
		return slot{}, fmt.Errorf("%s 缺少容器 ID", name)
	}
	abnormal := ""
	switch {
	case info.State.Restarting || info.State.Status == "restarting":
		abnormal = "restarting"
	case info.State.Paused || info.State.Status == "paused":
		abnormal = "paused"
	case info.State.Status == "created":
		abnormal = "created"
	case !info.State.Running:
		return slot{}, nil
	}
	priority := 0
	if v := info.Config.Labels["traefik.http.routers."+name+".priority"]; v != "" {
		priority, err = strconv.Atoi(v)
		if err != nil || priority < 1 || priority >= priorityLimit {
			return slot{}, fmt.Errorf("%s 路由优先级异常", name)
		}
	}
	return slot{Color: color, Version: vars["APP_VERSION"], Port: vars["APP_PORT"], Priority: priority, ID: info.ID, Abnormal: abnormal}, nil
}
