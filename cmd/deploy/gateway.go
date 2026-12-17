package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type gatewayState struct {
	exists, running bool
	hash            string
}

func (cfg deployment) gatewayState(ctx context.Context) (gatewayState, error) {
	name := gatewayContainerName(cfg.App.Name)
	names, err := cfg.containerNames(ctx)
	if err != nil {
		return gatewayState{}, err
	}
	if !hasLine(names, name) {
		return gatewayState{}, nil
	}
	g, _, err := cfg.inspectGateway(ctx)
	return g, err
}

// 使用同一次 inspect 核对运行状态和健康状态，避免把已停止容器的旧健康结果当作成功。
func (cfg deployment) inspectGateway(ctx context.Context) (gatewayState, string, error) {
	name := gatewayContainerName(cfg.App.Name)
	raw, err := cfg.output(ctx, "inspect", "--type", "container", "--format", "{{json .}}", name)
	if err != nil {
		return gatewayState{}, "", err
	}
	var info struct {
		Config struct{ Labels map[string]string }
		State  struct {
			Running, Paused, Restarting bool
			Health                      struct{ Status string }
		}
	}
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return gatewayState{}, "", err
	}
	labels := info.Config.Labels
	if labels["com.docker.compose.project"] != cfg.App.Name || labels["com.docker.compose.service"] != "traefik" {
		return gatewayState{}, "", fmt.Errorf("同名容器 %s 不属于本项目的 traefik 服务，拒绝替换", name)
	}
	if info.State.Paused || info.State.Restarting {
		return gatewayState{}, "", fmt.Errorf("网关 %s 已暂停或正在重启，请先恢复网关", name)
	}
	return gatewayState{true, info.State.Running, labels["com.docker.compose.config-hash"]}, info.State.Health.Status, nil
}

// 对比 Compose 合并覆盖文件、解析变量后的服务配置，忽略注释和格式变化。
func (cfg deployment) gatewayHash(ctx context.Context) (string, error) {
	raw, err := cfg.read(ctx, cfg.gatewayCompose("config", "--hash", "traefik"))
	if err != nil {
		return "", fmt.Errorf("无法读取网关配置哈希，请检查 Compose 配置及 --hash 支持: %w", err)
	}
	fields := strings.Fields(raw)
	if len(fields) != 2 || fields[0] != "traefik" || len(fields[1]) != 64 {
		return "", fmt.Errorf("网关配置哈希格式异常，已停止部署")
	}
	if _, err := hex.DecodeString(fields[1]); err != nil {
		return "", fmt.Errorf("网关配置哈希格式异常: %w", err)
	}
	return fields[1], nil
}

func (g gatewayState) action(want string, force bool) ([]string, error) {
	switch {
	case !g.exists:
		return []string{"up", "-d", "--no-recreate", "traefik"}, nil
	case g.hash != want:
		if !force {
			return nil, fmt.Errorf("网关 Traefik 有效配置变化（当前 %q，目标 %q）。请检查端口、镜像、启动参数及 Dashboard 覆盖配置。配置变化需要加 -f 重建网关，期间可能短暂中断服务", g.hash, want)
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
	op, err := g.action(want, cfg.Options.ForceGatewayReplacement)
	if err != nil {
		return gatewayPlan{}, err
	}
	return gatewayPlan{hash: want, op: op}, nil
}

func (cfg deployment) applyGateway(ctx context.Context, plan gatewayPlan) error {
	// 镜像准备期间可能有人启停或替换网关，写入前重新核对归属及所需操作。
	current, err := cfg.planGateway(ctx)
	if err != nil {
		return err
	}
	if current.hash != plan.hash || !slices.Equal(current.op, plan.op) {
		return fmt.Errorf("镜像准备期间网关配置或运行状态发生变化，请重新执行发布")
	}
	if len(plan.op) > 0 {
		if err := cfg.write(ctx, cfg.gatewayCompose(plan.op...)); err != nil {
			return err
		}
	} else {
		fmt.Println("网关配置未变化，复用运行中的网关")
	}
	name := gatewayContainerName(cfg.App.Name)
	return poll(ctx, cfg.Release.HealthTimeout, gatewayPollInterval, func(ctx context.Context) error {
		actual, status, err := cfg.inspectGateway(ctx)
		if err != nil {
			return err
		}
		if actual.hash != plan.hash {
			return fmt.Errorf("网关配置哈希在检查期间发生变化")
		}
		if !actual.running {
			return fmt.Errorf("网关 %s 未运行，请检查网关日志", name)
		}
		if status != "healthy" {
			return fmt.Errorf("网关 %s 健康状态为 %q，请检查网关日志", name, status)
		}
		return nil
	})
}
