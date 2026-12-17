package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func status() {
	env, _ := parseArgs()
	var cfg deployment
	if env == "" {
		cfg.AppName = must(getAppName())
		// 省略环境时根据运行容器选端口，避免在本地错误地探测生产默认端口。
		for _, color := range []string{"blue", "green"} {
			name := appContainerName(cfg.AppName, color)
			raw, err := cfg.output(context.Background(), "inspect", "--format", "{{if .State.Running}}{{range .Config.Env}}{{println .}}{{end}}{{end}}", name)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(raw, "\n") {
				if v, ok := strings.CutPrefix(strings.TrimSpace(line), "APP_ENV="); ok {
					if _, known := registryByEnv[v]; known && fileExists(projectPath(".env."+v)) {
						cfg.deployConfig = must(loadDeployConfig(v))
					}
				}
			}
			if cfg.Env != "" {
				break
			}
		}
	} else {
		cfg.deployConfig = must(loadDeployConfig(env))
	}
	if err := cfg.showStatus(context.Background()); err != nil {
		panic(err)
	}
}

func (cfg deployment) showStatus(ctx context.Context) error {
	var issues []error
	if cfg.Env == "" {
		fmt.Printf("应用 %s，无法识别运行环境，跳过网关探测。请指定 status local、test 或 production\n", cfg.AppName)
	} else {
		fmt.Printf("应用 %s，网关端口 %s\n", cfg.AppName, cfg.GatewayPublishedPort)
	}
	filter := "name=" + cfg.AppName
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
	if slots, err := cfg.inspectSlots(ctx); err != nil {
		issues = append(issues, fmt.Errorf("实例检查失败, %w", err))
	} else {
		for _, s := range slots {
			fmt.Printf("%s 版本 %s，路由优先级 %d\n", s.Color, s.Version, s.Priority)
			if s.Abnormal != "" {
				fmt.Println(cfg.abnormalSlotError(s))
			}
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
		fmt.Println("下次部署将被拦截", err)
	} else {
		fmt.Println("网关配置一致")
	}
	route, err := cfg.probeGatewayRoute(ctx, cfg.GatewayPublishedPort)
	if err != nil {
		return errors.Join(append(issues, fmt.Errorf("网关探测失败, %w", err))...)
	}
	fmt.Printf("当前网关路由 %s，版本 %s\n", route.Color, route.Version)
	return errors.Join(issues...)
}
