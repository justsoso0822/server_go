package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type deployConfig struct {
	// 文件声明的变量在 Compose 子进程中优先。
	FileVars map[string]string
	// 部署环境名：local / test / production
	Env string
	// 环境配置文件路径（.env.<env>）
	EnvFile string
	// 应用名称，用于镜像名和容器名（{appName}-blue/green/gateway）
	AppName string
	// 本次部署的版本号，作为镜像 tag；local 构建未指定时自动生成时间标签
	Version string
	// 应用服务端口
	AppPort string
	// 镜像仓库地址 <host>[:port]/<namespace>，已归一化（无协议头和尾斜杠）
	Registry string
	// 镜像来源：local（本地构建）或 remote（拉取仓库镜像）
	ImageSource string
	// Traefik 网关发布到宿主机的端口，同时是健康探测和路由确认的入口
	GatewayPublishedPort string
	// Traefik 容器内 entrypoint 监听的端口
	GatewayContainerPort string
	// Traefik Dashboard 在宿主机上的端口
	DashboardPort string
	// 是否启用 Traefik Dashboard，开启后才挂载端口和路由
	DashboardEnabled bool
	// 等待新容器（或网关）通过健康检查的最长时间
	HealthTimeout time.Duration
	// 确认网关已切到新颜色的最长时间
	CutoverTimeout time.Duration
	// 网关连续命中新颜色和新版本的最少探测次数，任一次失败则重新计数
	CutoverConfirmations int
	// 旧容器拒绝新请求后，等待在途请求排空的最长时间
	DrainTimeout time.Duration
	// 部署成功后镜像清理时保留的最新版本数量
	KeepImages int
	// Traefik 网关的 compose 文件路径
	TraefikComposeFile string
	// Traefik Dashboard 的 compose overlay 文件路径，仅开启 Dashboard 时叠加
	TraefikDashboardFile string
	// 构建应用镜像使用的 Dockerfile 路径
	Dockerfile string
	// blue / green 应用 compose 文件所在目录
	ComposeDir string
	// Docker 停止容器的宽限期，覆盖排水和应用退出时间。
	StopGraceSeconds int
	// 构建时传入 Dockerfile 的 Go 模块参数。
	GoProxy, GoSumDB, GoPrivate string
	// 网关配置与现有网关不一致时，是否强制替换网关（命令行 -f）
	ForceGatewayReplacement bool
}

// 镜像命令只读取仓库与应用标识，避免依赖网关和排水配置。
func (rt runtimeContext) loadImageConfig(settings environment) (deployConfig, error) {
	env := settings.name
	envFile := rt.projectPath(".env." + env)
	vars, err := loadEnv(envFile)
	if err != nil {
		return deployConfig{}, err
	}
	registry, err := registryConfig(vars, settings)
	if err != nil {
		return deployConfig{}, err
	}
	return deployConfig{Env: env, EnvFile: envFile, FileVars: vars,
		AppName: resolveConfig(vars, "APP_NAME", defaultAppName), Registry: registry}, nil
}

func (rt runtimeContext) loadBuildConfig(settings environment) (deployConfig, error) {
	cfg, err := rt.loadImageConfig(settings)
	if err != nil {
		return cfg, err
	}
	cfg.AppPort = resolveConfig(cfg.FileVars, "APP_PORT", defaultAppPort)
	cfg.GoProxy = resolveConfig(cfg.FileVars, "GOPROXY", defaultGoProxy)
	cfg.GoSumDB = resolveConfig(cfg.FileVars, "GOSUMDB", defaultGoSumDB)
	cfg.GoPrivate = resolveConfig(cfg.FileVars, "GOPRIVATE", defaultGoPrivate)
	cfg.Dockerfile = rt.projectPath(resolveConfig(cfg.FileVars, "DOCKERFILE", defaultDockerfile))
	return cfg, nil
}

func (rt runtimeContext) loadDeployConfig(settings environment) (deployConfig, error) {
	env := settings.name
	cfg, err := rt.loadBuildConfig(settings)
	if err != nil {
		return cfg, err
	}
	vars := cfg.FileVars
	if vars["APP_ENV"] != env || vars["APP_CONFIG_FILE"] != "config."+env+".yaml" {
		return cfg, fmt.Errorf("%s 的 APP_ENV 或 APP_CONFIG_FILE 与环境 %s 不符", cfg.EnvFile, env)
	}
	cfg.ImageSource, err = imageSourceConfig(vars)
	if err != nil {
		return cfg, err
	}
	cfg.GatewayPublishedPort = resolveConfig(vars, "GATEWAY_PUBLISHED_PORT", defaultGatewayPublishedPort)
	cfg.GatewayContainerPort = resolveConfig(vars, "GATEWAY_CONTAINER_PORT", defaultGatewayContainerPort)
	cfg.DashboardPort = resolveConfig(vars, "TRAEFIK_DASHBOARD_PORT", defaultDashboardPort)
	cfg.DashboardEnabled, err = boolConfig(vars, "TRAEFIK_DASHBOARD_ENABLED", env == "local")
	if err != nil {
		return cfg, err
	}
	for _, setting := range []struct {
		key      string
		fallback int
		dest     *time.Duration
	}{
		{"DEPLOY_HEALTH_TIMEOUT_SECONDS", defaultHealthTimeoutSeconds, &cfg.HealthTimeout},
		{"DEPLOY_CUTOVER_TIMEOUT_SECONDS", defaultCutoverTimeoutSeconds, &cfg.CutoverTimeout},
		{"DEPLOY_DRAIN_TIMEOUT_SECONDS", settings.drainSeconds, &cfg.DrainTimeout},
	} {
		value, err := intConfig(vars, setting.key, setting.fallback)
		if err != nil {
			return cfg, err
		}
		cfgValue := time.Duration(value) * time.Second
		if cfgValue <= 0 || int(cfgValue/time.Second) != value {
			return cfg, fmt.Errorf("%s 超出时间范围", setting.key)
		}
		*setting.dest = cfgValue
	}
	cfg.CutoverConfirmations, err = intConfig(vars, "DEPLOY_CUTOVER_CONFIRMATIONS", defaultCutoverConfirmations)
	if err != nil {
		return cfg, err
	}
	cfg.KeepImages, err = intConfig(vars, "DEPLOY_KEEP_IMAGES", defaultKeepImages)
	if err != nil {
		return cfg, err
	}
	cfg.TraefikComposeFile = rt.projectPath(resolveConfig(vars, "TRAEFIK_COMPOSE_FILE", defaultTraefikComposeFile))
	cfg.TraefikDashboardFile = rt.projectPath(resolveConfig(vars, "TRAEFIK_DASHBOARD_COMPOSE_FILE", defaultTraefikDashboardFile))
	cfg.ComposeDir = rt.projectPath(resolveConfig(vars, "COMPOSE_DIR", defaultComposeDir))
	const stopMarginSeconds = 5
	cfg.StopGraceSeconds = max(settings.drainSeconds, int(cfg.DrainTimeout/time.Second)) + stopMarginSeconds
	return cfg, nil
}

// registryPattern 校验归一化之后的镜像仓库地址，规则与 Docker 镜像引用保持一致：
// host 允许大小写字母、数字、点和中划线，可带端口；路径（命名空间）必须是小写
// 字母数字，分隔符只允许 . _ - 且不能连续或出现在首尾。
var registryPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?(?::[0-9]+)?(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*$`)

func trimRegistryAddress(raw string) string {
	addr := strings.TrimSpace(raw)
	if host, ok := strings.CutPrefix(addr, "https://"); ok {
		addr = host
	} else {
		addr = strings.TrimPrefix(addr, "http://")
	}
	return strings.TrimRight(addr, "/")
}

// normalizeRegistry 归一化并校验 IMAGE_REGISTRY：
//   - 去掉首尾空白、http(s):// 前缀以及结尾多余的 /；
//   - 校验剩余部分是否为合法的镜像仓库地址。
//
// 归一化是宽松的（能顺手修好协议头和尾斜杠），校验是严格的。
// build / push / release / tags 全部复用同一份结果，避免出现
// “tags 能用、build 报 invalid reference format” 的行为分裂。
func normalizeRegistry(raw string) (string, error) {
	normalized := trimRegistryAddress(raw)

	if normalized == "" {
		return "", fmt.Errorf("不能为空")
	}
	if !registryPattern.MatchString(normalized) {
		return "", fmt.Errorf("格式非法，不要包含空格、协议头、空路径段或大写命名空间")
	}
	return normalized, nil
}

// registryConfig 返回所有镜像命令共用的仓库配置。
func registryConfig(vars map[string]string, env environment) (string, error) {
	raw := resolveConfig(vars, "IMAGE_REGISTRY", env.registry)
	registry, err := normalizeRegistry(raw)
	if err != nil {
		return "", fmt.Errorf(".env.%s 的 IMAGE_REGISTRY=%q 无效，%w", env.name, raw, err)
	}
	return registry, nil
}

// 获取镜像源配置，只能是 local 或 remote。
func imageSourceConfig(fileVars map[string]string) (string, error) {
	value := resolveConfig(fileVars, "IMAGE_SOURCE", defaultImageSource)
	switch value {
	case "local", "remote":
		return value, nil
	default:
		return "", fmt.Errorf("IMAGE_SOURCE=%q 无效，只能使用 local 或 remote", value)
	}
}

// 按优先级获取配置值：env 文件 > 系统环境变量 > 默认值。
func resolveConfig(fileVars map[string]string, key, defaultVal string) string {
	if val, ok := fileVars[key]; ok && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	if val := os.Getenv(key); strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	return defaultVal
}

// 未设置时使用默认值，显式配置无效时返回错误。
func intConfig(vars map[string]string, key string, fallback int) (int, error) {
	value := resolveConfig(vars, key, "")
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s=%q 无效，必须为正整数", key, value)
	}
	return parsed, nil
}

func boolConfig(vars map[string]string, key string, fallback bool) (bool, error) {
	value := resolveConfig(vars, key, "")
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err == nil {
		return parsed, nil
	}
	switch strings.ToLower(value) {
	case "yes", "on":
		return true, nil
	case "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s=%q 无效，必须为布尔值", key, value)
	}
}

// 从 env 文件中加载所有配置项，返回键值对映射。
func loadEnv(envFile string) (map[string]string, error) {
	env := make(map[string]string)
	file, err := os.Open(envFile)
	if err != nil {
		return nil, fmt.Errorf("打开环境文件 %s 失败: %w", envFile, err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			env[strings.TrimSpace(parts[0])] = cleanEnvValue(parts[1])
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取环境文件 %s 失败: %w", envFile, err)
	}
	return env, nil
}

// 清理 env 值：去除首尾引号、行内注释（未被引号包裹时）。
func cleanEnvValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		quote := value[0]
		if (quote == '\'' || quote == '"') && value[len(value)-1] == quote {
			return value[1 : len(value)-1]
		}
	}
	if idx := strings.Index(value, " #"); idx >= 0 {
		value = value[:idx]
	}
	return strings.TrimSpace(value)
}

// status 未指定环境时，只读取已有文件中的应用名。
func (rt runtimeContext) getAppName() (string, error) {
	for _, settings := range environments {
		env := settings.name
		file := rt.projectPath(".env." + env)
		vars, err := loadEnv(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if name := resolveConfig(vars, "APP_NAME", ""); name != "" {
			return name, nil
		}
	}
	return defaultAppName, nil
}
