package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func (cfg deployment) status(ctx context.Context, env environment) error {
	var err error
	if env.name == "" {
		cfg.App.Name, err = cfg.getAppName()
		if err != nil {
			return err
		}
		env = cfg.runningEnvironment(ctx)
	}
	if env.name != "" {
		cfg.deployConfig, err = cfg.loadGatewayConfig(env)
		if err != nil {
			return err
		}
	}
	return cfg.showStatus(ctx)
}

// 未指定环境时只使用正在运行的容器中能匹配本地配置的 APP_ENV。
func (cfg deployment) runningEnvironment(ctx context.Context) environment {
	for _, color := range []string{blue, green} {
		name := appContainerName(cfg.App.Name, color)
		raw, err := cfg.output(ctx, "inspect", "--format", "{{if .State.Running}}{{range .Config.Env}}{{println .}}{{end}}{{end}}", name)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(raw, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "APP_ENV="); ok {
				if env, known := findEnvironment(v); known && fileExists(cfg.projectPath(".env."+v)) {
					return env
				}
			}
		}
	}
	return environment{}
}

func (cfg deployment) showStatus(ctx context.Context) error {
	var issues []error
	if cfg.Env == "" {
		fmt.Printf("应用 %s，无法识别运行环境，跳过网关探测。请指定 status local、test 或 production\n", cfg.App.Name)
	} else {
		fmt.Printf("应用 %s，网关端口 %s\n", cfg.App.Name, cfg.Gateway.PublishedPort)
	}
	filter := "name=" + cfg.App.Name
	for _, args := range [][]string{
		{"ps", "--filter", filter, "--format", "table {{.Names}}\\t{{.Image}}\\t{{.Status}}\\t{{.Ports}}"},
		{"network", "ls", "--filter", filter},
		{"volume", "ls", "--filter", filter},
	} {
		out, err := cfg.output(ctx, args...)
		if err != nil {
			return err
		}
		fmt.Println(out)
	}
	if cfg.Env == "" {
		return nil
	}
	slots, slotErr := cfg.inspectSlots(ctx)
	if slotErr != nil {
		issues = append(issues, fmt.Errorf("实例检查失败, %w", slotErr))
	} else {
		for _, s := range slots {
			fmt.Printf("%s 版本 %s，路由优先级 %d\n", s.Color, s.Version, s.Priority)
		}
		if err := cfg.slotIssue(slots); err != nil {
			issues = append(issues, err)
		}
	}
	g, err := cfg.gatewayState(ctx)
	if err != nil {
		issues = append(issues, fmt.Errorf("无法检查网关, %w", err))
	} else if !g.exists {
		fmt.Println("网关尚未创建")
	} else if want, err := cfg.gatewayHash(ctx); err != nil {
		issues = append(issues, err)
	} else if _, err := g.action(want, false); err != nil {
		issues = append(issues, fmt.Errorf("下次部署将被拦截: %w", err))
	} else if !g.running {
		fmt.Println("网关配置一致，但当前未运行，下次部署将启动网关")
	} else {
		fmt.Println("网关配置一致")
	}
	route, err := cfg.probeGatewayRoute(ctx)
	if err != nil {
		return errors.Join(append(issues, fmt.Errorf("网关探测失败, %w", err))...)
	}
	fmt.Printf("当前网关路由 %s，版本 %s\n", route.Color, route.Version)
	if slotErr == nil {
		if err := cfg.checkStatusRoute(route, slots); err != nil {
			issues = append(issues, err)
		}
	}
	return errors.Join(issues...)
}

func (cfg deployment) checkStatusRoute(route healthResponse, slots []slot) error {
	if !route.healthy() {
		return fmt.Errorf("网关 /health 返回异常状态 %q", route.Status)
	}
	if !validColor(route.Color) {
		return fmt.Errorf("网关返回未知颜色 %q", route.Color)
	}
	for _, s := range slots {
		if s.Color != route.Color {
			continue
		}
		if !route.matches(s, cfg.Env, true) {
			return fmt.Errorf("网关路由与 %s 实例不符，期望环境 %q、版本 %q，收到环境 %q、版本 %q", s.Color, cfg.Env, s.Version, route.Environment, route.Version)
		}
		if route.Environment == "" {
			fmt.Println("警告：旧版 /health 未返回环境，已核对容器环境、路由颜色和版本")
		}
		return nil
	}
	return fmt.Errorf("网关路由 %s 没有对应的运行实例", route.Color)
}
