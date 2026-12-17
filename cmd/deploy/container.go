package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func (cfg deployment) containerNames(ctx context.Context) (string, error) {
	return cfg.output(ctx, "ps", "-a", "--format", "{{.Names}}")
}

func (cfg deployment) containerHealth(ctx context.Context, id string) (string, error) {
	return cfg.output(ctx, "inspect", "--format", "{{.State.Health.Status}}", id)
}

func (cfg deployment) slotStatus(ctx context.Context, s slot) (string, error) {
	raw, err := cfg.output(ctx, "ps", "-a", "--no-trunc", "--format", "{{.Names}} {{.ID}} {{.State}}")
	if err != nil {
		return "", err
	}
	return containerStatus(raw, appContainerName(cfg.App.Name, s.Color), s.ID), nil
}

func (cfg deployment) exec(ctx context.Context, s slot, args ...string) (string, error) {
	if s.ID == "" {
		return "", fmt.Errorf("%s 缺少容器 ID，拒绝执行命令", s.Color)
	}
	return cfg.output(ctx, append([]string{"exec", s.ID}, args...)...)
}

// 通过容器内 wget 探测本机回环，因此镜像必须提供 wget（当前 alpine 基础镜像满足）。
// 换成 distroless 等无 shell 镜像时此路径会失效，需同步改造探测方式。
func (cfg deployment) request(ctx context.Context, s slot, path string, post bool) (string, error) {
	args := []string{"wget", "-q", "-O-", "--timeout=3"}
	if post {
		args = append(args, "--post-data=")
	}
	return cfg.exec(ctx, s, append(args, "http://127.0.0.1:"+s.Port+path)...)
}

func (cfg deployment) waitForHealthy(ctx context.Context, s slot) error {
	return poll(ctx, cfg.Release.HealthTimeout, time.Second, func(ctx context.Context) error {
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
		if !h.matches(s, cfg.Env, cfg.Options.Rollback) {
			return fmt.Errorf("容器健康状态、颜色、环境或编译版本不匹配，收到 %+v", h)
		}
		if h.Environment == "" {
			fmt.Println("当前回滚镜像使用旧版健康接口，无法核实编译版本")
		}
		return nil
	})
}

func (cfg deployment) remove(ctx context.Context, s slot) error {
	if s.ID == "" {
		return fmt.Errorf("%s 缺少容器 ID，拒绝删除", s.Color)
	}
	if err := cfg.command(ctx, "stop", s.ID); err != nil {
		return err
	}
	return cfg.command(ctx, "rm", s.ID)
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
