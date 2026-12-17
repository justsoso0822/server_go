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
	cfg.Options.Version, err = resolveVersion(cmd, env, cfg.Image.Source, opts["version"])
	if err != nil {
		return &usageError{message: err.Error()}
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

// 输出命令行帮助信息。
func printUsage() {
	fmt.Println(usageText)
}

const usageText = `用法：go run ./cmd/deploy <command> [env] [options]

命令：
  build <env> [version=xxx]         构建镜像
  push <env> [version=xxx]          默认推送最近一次 local 成功构建的镜像
  deploy <env> [version=xxx] [-f]   蓝绿部署，按 IMAGE_SOURCE 选择镜像来源
  rollback <env> version=xxx [-f]   重新部署指定的历史镜像，不进行构建
  cleanup <env> keep=blue|green [offline=true] [discard=green|blue]  双实例恢复
  status [env]                      查看容器状态
  tags <env>                        列出远程镜像仓库的版本标签
  start-local-db                    启动本地数据库
  stop-local-db                     停止本地数据库

环境：
  local       本地环境
  test        测试环境
  production  生产环境

选项：
  version=xxx  仅接受有效时间标签 YYYY-MM-DD-HH-mm-ss，例如 2026-12-17-14-05-30
               build local 可省略版本，deploy local 仅在 IMAGE_SOURCE=local 时可省略
               省略时按北京时间生成构建标签
               push 省略时沿用最近一次 local 成功构建的版本和镜像 ID
               rollback 及 test/production 的 build/deploy 必须显式指定版本
  keep=颜色    清理时必须指定保留 blue 或 green
  offline=true 网关不可达时，核实保留目标后允许离线清理
  discard=颜色  确认丢弃异常实例，或离线清理优先级等于或高于保留目标的实例。运行中仍须排水
  -f           deploy、rollback 允许重建配置变化或缺少配置哈希的网关，配置相同不重建

配置项（.env.<env> 优先于进程环境变量，密码请通过进程环境或 Docker 登录提供）：
  APP_NAME                         应用名、镜像名和容器名前缀
  APP_ENV / APP_CONFIG_FILE        发布时须在文件内指定环境及 config.<env>.yaml
  APP_CORS_ORIGINS                 跨域白名单
  COMPOSE_DIR / DOCKERFILE         蓝绿 Compose 目录及 Dockerfile 路径
  GOPROXY / GOSUMDB / GOPRIVATE    Go 模块构建参数
  TRAEFIK_COMPOSE_FILE             网关 Compose 文件
  TRAEFIK_DASHBOARD_COMPOSE_FILE   Dashboard 覆盖文件
  TRAEFIK_DASHBOARD_ENABLED        是否开启 Dashboard，默认仅 local 开启
  TRAEFIK_DASHBOARD_PORT           Dashboard 宿主机端口
  TRAEFIK_ACCESSLOG_FORMAT         网关访问日志格式，模板缺省 json，本地配置 common
  LOCAL_DB_COMPOSE_FILE            本地数据库 Compose 文件
  LOCAL_MYSQL_PORT / LOCAL_REDIS_PORT  本地数据库端口，默认 330 和 637
  IMAGE_REGISTRY                   镜像仓库，格式 <host>[:port]/<namespace>，未配置时按环境使用默认仓库
                                   tags 默认使用 HTTPS，显式 http:// 仅支持匿名查询
  IMAGE_SOURCE                     deploy 时 local 构建、remote 拉取，缺省 remote
                                   rollback 时 local 复用本机镜像、remote 拉取
  GATEWAY_PUBLISHED_PORT           网关发布到宿主机的端口
  GATEWAY_CONTAINER_PORT           Traefik 容器内入口端口
  APP_PORT                         应用容器内 HTTP 端口
  DEPLOY_HEALTH_TIMEOUT_SECONDS    网关和新实例各自的健康检查超时（秒）
  DEPLOY_CUTOVER_TIMEOUT_SECONDS   切流确认超时（秒）
  DEPLOY_CUTOVER_CONFIRMATIONS     连续命中目标颜色与版本的次数
  DEPLOY_DRAIN_TIMEOUT_SECONDS     旧实例排水超时，生产默认 30 秒，其他环境 15 秒
  DEPLOY_KEEP_IMAGES               保留最近的本地时间标签数，另跳过本次发布版本
  IMAGE_REGISTRY_USERNAME          查询远程标签的仓库用户名，缺省读 docker login 凭证
  IMAGE_REGISTRY_PASSWORD          查询远程标签的仓库密码

示例：
  go run main.go                                 # 本地开发，默认使用 config.yaml
  go run ./cmd/deploy start-local-db             # 启动本地数据库
  go run ./cmd/deploy stop-local-db              # 停止本地数据库，保留容器和数据卷
  go run ./cmd/deploy build local                # 自动使用北京时间作为版本构建本地镜像
  go run ./cmd/deploy build test version=2026-12-17-14-05-30  # 构建测试镜像并指定版本
  go run ./cmd/deploy push local version=2026-12-17-14-05-30 # 推送已构建的时间版本
  go run ./cmd/deploy deploy local               # 当前本地配置为 IMAGE_SOURCE=local，自动生成版本并构建
  go run ./cmd/deploy deploy local version=2026-12-17-14-05-30 # 部署本地环境的指定版本
  go run ./cmd/deploy push test                  # 推送最近一次 local 成功构建的镜像到测试仓库
  go run ./cmd/deploy push production            # 推送最近一次 local 成功构建的镜像到生产仓库
  go run ./cmd/deploy push test version=2026-12-17-14-05-30   # 显式选择已有本地版本
  go run ./cmd/deploy deploy test version=2026-12-17-14-05-30 # 部署到测试环境
  go run ./cmd/deploy rollback test version=2026-12-17-14-00-00 # 回退到指定镜像
  go run ./cmd/deploy rollback test version=2026-12-17-14-00-00 -f # 回退且允许重建配置变化的网关
  go run ./cmd/deploy deploy local -f            # 允许在配置变化时替换网关
  go run ./cmd/deploy cleanup test keep=blue     # 已核实蓝色接流时，排空并清理绿色
  go run ./cmd/deploy status local               # 查看本地容器状态
  go run ./cmd/deploy tags test                  # 查看测试仓库返回的标签`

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
		switch {
		case arg == "-f" && release:
			k, v = "force", "true"
		case k == "version" && (release || cmd == "build" || cmd == "push") && validVersion(v):
		case cmd == "cleanup" && arg == "offline=true":
		case (k == "keep" || k == "discard") && cmd == "cleanup" && validColor(v):
		default:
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
