package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// 读取正在运行的实例。旧版共用路由没有优先级，按默认规则长度处理。
type slot struct {
	Color, Version, Port string
	Priority             int
	ID                   string
	Abnormal             string // 非空时仅可通过显式恢复流程处理
}

func (cfg deployment) runningSlots(ctx context.Context) ([]slot, error) {
	slots, err := cfg.inspectSlots(ctx)
	if err != nil {
		return nil, err
	}
	result := slots[:0]
	for _, s := range slots {
		// created 从未启动，发布时可直接复用其槽位。
		if s.Abnormal == "created" {
			continue
		}
		result = append(result, s)
	}
	// 仅剩一个异常实例时仍可发布到另一侧，不能为了腾出槽位先删除唯一实例。
	if len(result) == 2 {
		for _, s := range result {
			if s.Abnormal != "" {
				return nil, cfg.abnormalSlotError(s)
			}
		}
	}
	return result, nil
}

func (cfg deployment) inspectSlots(ctx context.Context) ([]slot, error) {
	var slots []slot
	names, err := cfg.output(ctx, "ps", "-a", "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	for _, color := range []string{"blue", "green"} {
		name := appContainerName(cfg.AppName, color)
		if !hasLine(names, name) {
			continue
		}
		raw, err := cfg.output(ctx, "inspect", "--format", "{{json .}}", name)
		if err != nil {
			return nil, err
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
			return nil, err
		}
		vars := map[string]string{}
		for _, line := range info.Config.Env {
			k, v, _ := strings.Cut(line, "=")
			vars[k] = v
		}
		if info.Config.Labels["com.docker.compose.project"] != cfg.AppName || info.Config.Labels["com.docker.compose.service"] != color || vars["APP_PORT"] == "" || vars["APP_ENV"] != cfg.Env || vars["APP_COLOR"] != color || vars["APP_VERSION"] == "" ||
			vars["APP_CONFIG_FILE"] != cfg.FileVars["APP_CONFIG_FILE"] {
			return nil, fmt.Errorf("已有容器 %s 与目标环境 %s 不一致，已停止发布", name, cfg.Env)
		}
		if info.ID == "" {
			return nil, fmt.Errorf("%s 缺少容器 ID", name)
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
			continue
		}
		priority := 0
		if v := info.Config.Labels["traefik.http.routers."+name+".priority"]; v != "" {
			priority, err = strconv.Atoi(v)
			if err != nil || priority < 1 || priority >= 2147482647 {
				return nil, fmt.Errorf("%s 路由优先级异常", name)
			}
		}
		slots = append(slots, slot{Color: color, Version: vars["APP_VERSION"], Port: vars["APP_PORT"], Priority: priority, ID: info.ID, Abnormal: abnormal})
	}
	return slots, nil
}
