package main

import (
	"fmt"
	"os"
	"strings"
)

// 解析子命令并分发到对应处理函数。
func run() {
	if len(os.Args) < 2 {
		panic(&usageError{message: "Error: command required"})
	}

	initProjectRoot()

	cmd := os.Args[1]
	switch cmd {
	case "build":
		build()
	case "push":
		push()
	case "deploy", "rollback":
		deploy(cmd == "rollback")
	case "cleanup":
		cleanup()
	case "status":
		status()
	case "tags":
		listTags()
	case "start-local-db":
		ensureNoExtraArgs(cmd)
		startLocalDB()
	case "stop-local-db":
		ensureNoExtraArgs(cmd)
		stopLocalDB()
	default:
		panic(&usageError{message: fmt.Sprintf("Unknown command: %s", cmd)})
	}
}

// 输出命令行帮助信息。
func printUsage() {
	fmt.Println(`Usage: go run ./cmd/deploy <command> <env> [options]

Commands:
  build <env> [version=xxx]         构建镜像
  push <env> [version=xxx]          默认推送最近一次 local 成功构建的镜像
  deploy <env> [version=xxx] [-f]   部署（蓝绿切换，构建失败会保留旧实例）
  rollback <env> version=xxx        重新部署指定的历史镜像，不进行构建
  cleanup <env> keep=blue|green [offline=true] [discard=green|blue]  双实例恢复
  status [env]                      查看容器状态
  tags <env>                        列出远程镜像仓库的版本标签
  start-local-db                    启动本地数据库
  stop-local-db                     停止本地数据库

Environment:
  local       本地环境
  test        测试环境
  production  生产环境

Options:
  version=xxx  仅接受有效时间标签 YYYY-MM-DD-HH-mm-ss，例如 2026-12-17-14-05-30
               本地构建省略时自动生成北京时间标签
               push 省略时沿用最近一次 local 成功构建的版本和镜像 ID
               rollback 及 test/production 的 build/deploy 必须显式指定版本
  discard=颜色  确认丢弃指定异常实例，或确认离线清理更高优先级实例。运行中仍须排水
  -f           允许配置变化时重建网关，配置相同不重建

Common config from .env.<env>:
  IMAGE_REGISTRY                   镜像仓库，格式 <host>[:port]/<namespace>，未配置时按环境使用默认仓库
  IMAGE_SOURCE                     local 或 remote
  GATEWAY_PUBLISHED_PORT           网关发布到宿主机的端口
  GATEWAY_CONTAINER_PORT           Traefik 容器内入口端口
  APP_PORT                         应用容器内 HTTP 端口
  DEPLOY_HEALTH_TIMEOUT_SECONDS    新实例健康检查超时
  DEPLOY_CUTOVER_TIMEOUT_SECONDS   切流确认超时
  DEPLOY_CUTOVER_CONFIRMATIONS     连续命中新颜色次数
  DEPLOY_DRAIN_TIMEOUT_SECONDS     旧实例排水超时
  DEPLOY_KEEP_IMAGES               本地保留镜像数量
  IMAGE_REGISTRY_USERNAME          查询远程 tag 的仓库用户名，缺省读 docker login 凭证
  IMAGE_REGISTRY_PASSWORD          查询远程 tag 的仓库密码

Examples:
  go run main.go                                 # 本地开发，自动使用 config.yaml
  go run ./cmd/deploy start-local-db             # 启动本地数据库
  go run ./cmd/deploy build local                # 自动使用北京时间作为版本构建本地镜像
  go run ./cmd/deploy build test version=2026-12-17-14-05-30  # 构建测试镜像并指定版本
  go run ./cmd/deploy push local version=2026-12-17-14-05-30 # 推送已构建的时间版本
  go run ./cmd/deploy deploy local               # 自动生成时间版本，构建并部署本地镜像
  go run ./cmd/deploy deploy local version=2026-12-17-14-05-30 # 构建并部署本地待验证镜像
  go run ./cmd/deploy push test                  # 推送最近一次 local 成功构建的镜像到测试仓库
  go run ./cmd/deploy push production            # 推送最近一次 local 成功构建的镜像到生产仓库
  go run ./cmd/deploy push test version=2026-12-17-14-05-30   # 显式选择已有本地版本
  go run ./cmd/deploy deploy test version=2026-12-17-14-05-30 # 部署到测试环境
  go run ./cmd/deploy rollback test version=2026-12-17-14-00-00 # 回退到指定镜像
  go run ./cmd/deploy deploy local -f            # 允许在配置变化时替换网关
  go run ./cmd/deploy status local               # 查看本地容器状态
  go run ./cmd/deploy tags test                  # 查看测试仓库的全部版本标签`)
}

// 解析命令行参数，返回环境名和选项键值对（version=xxx, -f 等）。
func parseArgs() (string, map[string]string) {
	env, opts, err := parseOptions(os.Args[1:])
	if err != nil {
		panic(&usageError{message: err.Error()})
	}
	return env, opts
}

func parseOptions(args []string) (string, map[string]string, error) {
	opts := map[string]string{}
	if len(args) == 0 {
		return "", nil, fmt.Errorf("缺少命令")
	}
	cmd := args[0]
	if len(args) < 2 {
		if cmd == "status" {
			return "", opts, nil
		}
		return "", nil, fmt.Errorf("%s 缺少环境参数", cmd)
	}
	env := strings.TrimSpace(args[1])
	if _, ok := registryByEnv[env]; !ok {
		return "", nil, fmt.Errorf("未知环境 %q", env)
	}
	release := cmd == "deploy" || cmd == "rollback"
	for _, arg := range args[2:] {
		k, v, _ := strings.Cut(arg, "=")
		switch {
		case arg == "-f" && release:
			k, v = "force", "true"
		case k == "version" && (release || cmd == "build" || cmd == "push") && validVersion(v):
		case cmd == "cleanup" && arg == "offline=true":
		case (k == "keep" || k == "discard") && cmd == "cleanup" && (v == "blue" || v == "green"):
		default:
			return "", nil, fmt.Errorf("%s 参数无效 %q，请使用 version=YYYY-MM-DD-HH-mm-ss 时间标签 或对应命令支持的参数", cmd, arg)
		}
		if _, exists := opts[k]; exists {
			return "", nil, fmt.Errorf("重复参数 %s", k)
		}
		opts[k] = v
	}
	if cmd == "cleanup" && opts["keep"] == "" {
		return "", nil, fmt.Errorf("清理必须明确指定 keep=blue 或 keep=green")
	}
	if opts["discard"] != "" && opts["discard"] == opts["keep"] {
		return "", nil, fmt.Errorf("discard 不能和 keep 指向同一颜色")
	}
	return env, opts, nil
}

// 校验 start-local-db / stop-local-db 这类不接受 env 参数的命令，
// 避免用户错误输入被静默忽略导致误操作。
func ensureNoExtraArgs(cmd string) {
	if len(os.Args) > 2 {
		panic(&usageError{message: fmt.Sprintf("'%s' does not accept any arguments, got: %s", cmd, strings.Join(os.Args[2:], " "))})
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func newDeployment(env string, options map[string]string) deployment {
	cfg := must(loadDeployConfig(env))
	cfg.Version = getVersion(options, env)
	cfg.ForceGatewayReplacement = options["force"] == "true"
	return deployment{deployConfig: cfg, runtime: &cliRuntime}
}
