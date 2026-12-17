package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func (cfg deployConfig) gatewayArgs(op ...string) []string {
	args := []string{"compose", "-f", cfg.TraefikComposeFile}
	if cfg.DashboardEnabled {
		args = append(args, "-f", cfg.TraefikDashboardFile)
	}
	return append(append(args, "--env-file", cfg.EnvFile), op...)
}

type gatewayState struct {
	exists, running bool
	hash            string
}

func (cfg deployment) gatewayState(ctx context.Context) (gatewayState, error) {
	name := gatewayContainerName(cfg.AppName)
	names, err := cfg.output(ctx, "ps", "-a", "--format", "{{.Names}}")
	if err != nil || !hasLine(names, name) {
		return gatewayState{}, err
	}
	raw, err := cfg.output(ctx, "inspect", "--type", "container", "--format", "{{json .}}", name)
	if err != nil {
		return gatewayState{}, err
	}
	var info struct {
		Config struct{ Labels map[string]string }
		State  struct{ Running bool }
	}
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return gatewayState{}, err
	}
	labels := info.Config.Labels
	if labels["com.docker.compose.project"] != cfg.AppName || labels["com.docker.compose.service"] != "traefik" {
		return gatewayState{}, fmt.Errorf("同名容器 %s 不属于本项目的 traefik 服务，拒绝替换", name)
	}
	return gatewayState{true, info.State.Running, labels["com.docker.compose.config-hash"]}, nil
}

// 对比 Compose 合并覆盖文件、解析变量后的服务配置，忽略注释和格式变化。
func (cfg deployment) gatewayHash(ctx context.Context) (string, error) {
	raw, err := cfg.output(ctx, cfg.gatewayArgs("config", "--hash", "traefik")...)
	if err != nil {
		return "", fmt.Errorf("无法读取网关配置哈希，请检查 Compose 配置及 --hash 支持: %w", err)
	}
	fields := strings.Fields(raw)
	if len(fields) != 2 || fields[0] != "traefik" || len(fields[1]) != 64 {
		return "", fmt.Errorf("网关配置哈希格式异常，已停止部署")
	}
	if _, err := hex.DecodeString(fields[1]); err != nil {
		return "", err
	}
	return fields[1], nil
}

func (g gatewayState) action(want string, force bool) ([]string, error) {
	switch {
	case !g.exists:
		return []string{"up", "-d", "--no-recreate", "traefik"}, nil
	case g.hash != want:
		if !force {
			return nil, fmt.Errorf("Traefik 有效配置变化（当前 %q，目标 %q）。请检查端口、镜像、启动参数及 Dashboard 覆盖配置。配置变化需要加 -f 重建网关，期间可能短暂中断服务", g.hash, want)
		}
		return []string{"up", "-d", "--force-recreate", "traefik"}, nil
	case !g.running:
		return []string{"start", "traefik"}, nil
	default:
		return nil, nil
	}
}

type gatewayPlan struct {
	hash string
	op   []string
}

// 镜像准备前先完成只读检查，缺少 -f 时不得开始构建或拉取。
func (cfg deployment) planGateway(ctx context.Context) (gatewayPlan, error) {
	want, err := cfg.gatewayHash(ctx)
	if err != nil {
		return gatewayPlan{}, err
	}
	g, err := cfg.gatewayState(ctx)
	if err != nil {
		return gatewayPlan{}, err
	}
	op, err := g.action(want, cfg.ForceGatewayReplacement)
	if err != nil {
		return gatewayPlan{}, err
	}
	return gatewayPlan{hash: want, op: op}, nil
}

func (cfg deployment) ensureGateway(ctx context.Context) error {
	plan, err := cfg.planGateway(ctx)
	if err != nil {
		return err
	}
	return cfg.applyGateway(ctx, plan)
}

func (cfg deployment) applyGateway(ctx context.Context, plan gatewayPlan) error {
	// 构建可能耗时较长，配置中途变化时须重新预检。
	want, err := cfg.gatewayHash(ctx)
	if err != nil {
		return err
	}
	if want != plan.hash {
		return fmt.Errorf("镜像准备期间网关配置发生变化，请重新执行发布")
	}
	if len(plan.op) > 0 {
		if err := cfg.command(ctx, cfg.gatewayArgs(plan.op...)...); err != nil {
			return err
		}
		actual, err := cfg.gatewayState(ctx)
		if err != nil {
			return err
		}
		if !actual.exists || actual.hash != want {
			return fmt.Errorf("网关启动后的配置与目标不符，已停止发布")
		}
	} else {
		fmt.Println("网关配置未变化，复用运行中的网关")
	}
	name := gatewayContainerName(cfg.AppName)
	return poll(ctx, cfg.HealthTimeout, 500*time.Millisecond, func(ctx context.Context) error {
		status, err := cfg.output(ctx, "inspect", "--format", "{{.State.Health.Status}}", name)
		if err != nil {
			return err
		}
		if status != "healthy" {
			return fmt.Errorf("网关 %s 状态为 %s，未重启运行中的网关，请检查网关日志", name, status)
		}
		return nil
	})
}
