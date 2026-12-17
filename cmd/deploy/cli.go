package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// 参数只解析一次。只读命令无需部署锁。
func (rt runtimeContext) run(ctx context.Context, args []string) error {
	settings, opts, err := parseOptions(args)
	if err != nil {
		return &usageError{message: err.Error()}
	}
	if !filepath.IsAbs(rt.root) {
		return fmt.Errorf("项目根目录必须为绝对路径")
	}
	env := settings.name
	cmd := args[0]
	cfg := deployment{
		runtimeContext: rt,
		Options:        executionOptions{Rollback: cmd == "rollback", ForceGatewayReplacement: opts["force"] == "true"},
	}
	switch cmd {
	case "status":
		return cfg.status(ctx, settings)
	case "start-local-db", "stop-local-db":
		return rt.withLock(ctx, env, func(ctx context.Context) error { return rt.localDB(ctx, cmd == "start-local-db") })
	case "tags", "push":
		cfg.deployConfig, err = rt.loadImageConfig(settings)
	case "build":
		cfg.deployConfig, err = rt.loadBuildConfig(settings)
	case "cleanup":
		cfg.deployConfig, err = rt.loadCleanupConfig(settings)
	case "deploy", "rollback":
		cfg.deployConfig, err = rt.loadDeployConfig(settings, cfg.Options.Rollback)
	}
	if err != nil {
		return err
	}
	if cmd == "tags" {
		return cfg.listTags(ctx)
	}
	// cleanup 只处理现有实例，不需要版本。
	switch cmd {
	case "build", "push", "deploy", "rollback":
		cfg.Options.Version, err = resolveVersion(cmd, env, cfg.Image.Source, opts["version"])
		if err != nil {
			return &usageError{message: err.Error()}
		}
	}
	return rt.withLock(ctx, env, func(ctx context.Context) error {
		switch cmd {
		case "build":
			return cfg.build(ctx)
		case "push":
			return cfg.push(ctx)
		case "cleanup":
			return cfg.cleanupSlots(ctx, opts["keep"], opts["offline"] == "true", opts["discard"])
		case "deploy", "rollback":
			return cfg.deploy(ctx)
		default:
			return fmt.Errorf("未知命令 %s", cmd)
		}
	})
}

// acceptedOption 判断参数是否被当前命令接受，与赋值分离，避免空 case 依赖循环末尾写入。
// -f 已由调用方归一化为 force=true；显式写 force=true 不接受。
func acceptedOption(cmd string, release bool, arg, k, v string) bool {
	switch {
	case arg == "-f" && release && k == "force":
		return true
	case k == "version" && (release || cmd == "build" || cmd == "push"):
		return validVersion(v)
	case cmd == "cleanup" && arg == "offline=true":
		return true
	case cmd == "cleanup" && (k == "keep" || k == "discard"):
		return validColor(v)
	default:
		return false
	}
}

func parseOptions(args []string) (environment, map[string]string, error) {
	opts := map[string]string{}
	if len(args) == 0 {
		return environment{}, nil, fmt.Errorf("缺少命令")
	}
	cmd := args[0]
	switch cmd {
	case "start-local-db", "stop-local-db":
		if len(args) != 1 {
			return environment{}, nil, fmt.Errorf("%s 不接受额外参数", cmd)
		}
		return localEnvironment, opts, nil
	case "build", "push", "deploy", "rollback", "cleanup", "status", "tags":
	default:
		return environment{}, nil, fmt.Errorf("未知命令 %q", cmd)
	}
	if len(args) < 2 {
		if cmd == "status" {
			return environment{}, opts, nil
		}
		return environment{}, nil, fmt.Errorf("%s 缺少环境参数", cmd)
	}
	env := strings.TrimSpace(args[1])
	settings, ok := findEnvironment(env)
	if !ok {
		return environment{}, nil, fmt.Errorf("未知环境 %q", env)
	}
	release := cmd == "deploy" || cmd == "rollback"
	for _, arg := range args[2:] {
		k, v, _ := strings.Cut(arg, "=")
		if arg == "-f" && release {
			k, v = "force", "true"
		}
		if !acceptedOption(cmd, release, arg, k, v) {
			return environment{}, nil, fmt.Errorf("%s 参数无效 %q，请使用 version=YYYY-MM-DD-HH-mm-ss 时间标签 或对应命令支持的参数", cmd, arg)
		}
		if _, exists := opts[k]; exists {
			return environment{}, nil, fmt.Errorf("重复参数 %s", k)
		}
		opts[k] = v
	}
	if cmd == "cleanup" && opts["keep"] == "" {
		return environment{}, nil, fmt.Errorf("清理必须明确指定 keep=blue 或 keep=green")
	}
	if opts["discard"] != "" && opts["discard"] == opts["keep"] {
		return environment{}, nil, fmt.Errorf("discard 不能和 keep 指向同一颜色")
	}
	return settings, opts, nil
}
