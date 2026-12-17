package main

import (
	"fmt"
	"strings"
	"time"
)

// deployConfig 保存从同一环境文件解析的配置，各命令只填充所需字段。
// 加载链（后者包含前者的全部字段）：
//
//	loadBaseConfig      应用名
//	loadImageConfig     + 镜像仓库（tags、push）
//	loadBuildConfig     + 应用端口、构建参数（build）
//	loadInstanceConfig  base + 环境校验、网关发布端口
//	loadGatewayConfig   instance + 网关容器端口、Compose、Dashboard（status、deploy）
//	loadCleanupConfig   instance + 切流与排水参数（cleanup）
//	loadDeployConfig    gateway + 应用端口、Compose 目录、镜像来源、完整发布参数（deploy、rollback）
type deployConfig struct {
	Env     string
	EnvFile string
	// 保留原始键值供配置解析、仓库认证和 Compose 子进程使用。
	FileVars map[string]string

	App     appConfig
	Image   imageConfig
	Build   buildConfig
	Gateway gatewayConfig
	Release releaseConfig
}

type appConfig struct {
	Name       string
	Port       string
	ConfigFile string // 绑定当前环境的应用配置文件名
	ComposeDir string // 蓝绿实例的 Compose 目录
}

type imageConfig struct {
	Registry       string // 不含协议和尾斜杠的镜像仓库地址
	RegistryScheme string // 仅用于查询仓库 API
	Source         string // local 或 remote
}

type buildConfig struct {
	Dockerfile                  string
	GoProxy, GoSumDB, GoPrivate string
}

type gatewayConfig struct {
	PublishedPort    string // 宿主机探测入口
	ContainerPort    string // Traefik 容器内监听端口
	ComposeFile      string
	DashboardEnabled bool
	DashboardPort    string
	DashboardFile    string
}

type releaseConfig struct {
	HealthTimeout        time.Duration
	CutoverTimeout       time.Duration
	CutoverConfirmations int // 连续命中目标颜色和版本的次数
	DrainTimeout         time.Duration
	StopGraceSeconds     int // 覆盖排水和应用退出时间
	KeepImages           int
}

// 所有命令从同一份文件解析应用名，后续只加载命令实际使用的配置。
func (rt runtimeContext) loadBaseConfig(settings environment) (deployConfig, error) {
	cfg := deployConfig{Env: settings.name, EnvFile: rt.projectPath(".env." + settings.name)}
	vars, err := loadEnv(cfg.EnvFile)
	if err != nil {
		return cfg, err
	}
	cfg.FileVars = vars
	cfg.App.Name, err = appNameConfig(vars)
	return cfg, err
}

// tags 和 push 只需要应用名和仓库，不依赖发布时的镜像来源。
func (rt runtimeContext) loadImageConfig(settings environment) (deployConfig, error) {
	cfg, err := rt.loadBaseConfig(settings)
	if err != nil {
		return cfg, err
	}
	cfg.Image, err = cfg.registryConfig(settings.registry)
	return cfg, err
}

func (cfg deployConfig) registryConfig(fallback string) (imageConfig, error) {
	raw := resolveConfig(cfg.FileVars, "IMAGE_REGISTRY", fallback)
	registry, err := normalizeRegistry(raw)
	if err != nil {
		return imageConfig{}, fmt.Errorf("%s 的 IMAGE_REGISTRY=%q 无效，%w", cfg.EnvFile, raw, err)
	}
	scheme := "https"
	if strings.HasPrefix(raw, "http://") {
		scheme = "http"
	}
	return imageConfig{Registry: registry, RegistryScheme: scheme}, nil
}

func (rt runtimeContext) loadBuildConfig(settings environment) (deployConfig, error) {
	cfg, err := rt.loadImageConfig(settings)
	if err != nil {
		return cfg, err
	}
	cfg.App.Port, err = portConfig(cfg.FileVars, "APP_PORT", defaultAppPort)
	if err != nil {
		return cfg, err
	}
	cfg.Build = rt.buildConfig(cfg.FileVars)
	return cfg, nil
}

func (rt runtimeContext) buildConfig(vars map[string]string) buildConfig {
	return buildConfig{
		Dockerfile: rt.projectPath(resolveConfig(vars, "DOCKERFILE", defaultDockerfile)),
		GoProxy:    resolveConfig(vars, "GOPROXY", defaultGoProxy),
		GoSumDB:    resolveConfig(vars, "GOSUMDB", defaultGoSumDB),
		GoPrivate:  resolveConfig(vars, "GOPRIVATE", defaultGoPrivate),
	}
}

// 识别现有实例时从容器读取端口，环境与配置文件名必须由目标文件明确指定。
func (rt runtimeContext) loadInstanceConfig(settings environment) (deployConfig, error) {
	cfg, err := rt.loadBaseConfig(settings)
	if err != nil {
		return cfg, err
	}
	vars := cfg.FileVars
	if vars["APP_ENV"] != cfg.Env || vars["APP_CONFIG_FILE"] != "config."+cfg.Env+".yaml" {
		return cfg, fmt.Errorf("%s 的 APP_ENV 或 APP_CONFIG_FILE 与环境 %s 不符", cfg.EnvFile, cfg.Env)
	}
	cfg.App.ConfigFile = vars["APP_CONFIG_FILE"]
	cfg.Gateway.PublishedPort, err = portConfig(vars, "GATEWAY_PUBLISHED_PORT", defaultGatewayPublishedPort)
	return cfg, err
}

// status 和发布都需要渲染网关模板来比对配置哈希。
func (rt runtimeContext) loadGatewayConfig(settings environment) (deployConfig, error) {
	cfg, err := rt.loadInstanceConfig(settings)
	if err != nil {
		return cfg, err
	}
	vars := cfg.FileVars
	g := &cfg.Gateway
	g.ContainerPort, err = portConfig(vars, "GATEWAY_CONTAINER_PORT", defaultGatewayContainerPort)
	if err != nil {
		return cfg, err
	}
	g.ComposeFile = rt.projectPath(resolveConfig(vars, "TRAEFIK_COMPOSE_FILE", defaultTraefikComposeFile))
	g.DashboardFile = rt.projectPath(resolveConfig(vars, "TRAEFIK_DASHBOARD_COMPOSE_FILE", defaultTraefikDashboardFile))
	g.DashboardEnabled, err = boolConfig(vars, "TRAEFIK_DASHBOARD_ENABLED", cfg.Env == "local")
	if err != nil {
		return cfg, err
	}
	if g.DashboardEnabled {
		g.DashboardPort, err = portConfig(vars, "TRAEFIK_DASHBOARD_PORT", defaultDashboardPort)
	}
	return cfg, err
}

// cleanup 只探测现有网关，不渲染模板、不启动容器、不清理镜像。
func (rt runtimeContext) loadCleanupConfig(settings environment) (deployConfig, error) {
	cfg, err := rt.loadInstanceConfig(settings)
	if err != nil {
		return cfg, err
	}
	cfg.Release, err = trafficConfig(cfg.FileVars, settings.drainSeconds)
	return cfg, err
}

func trafficConfig(vars map[string]string, drainSeconds int) (releaseConfig, error) {
	var r releaseConfig
	var err error
	r.CutoverTimeout, err = durationConfig(vars, "DEPLOY_CUTOVER_TIMEOUT_SECONDS", defaultCutoverTimeoutSeconds)
	if err != nil {
		return r, err
	}
	r.CutoverConfirmations, err = intConfig(vars, "DEPLOY_CUTOVER_CONFIRMATIONS", defaultCutoverConfirmations)
	if err != nil {
		return r, err
	}
	r.DrainTimeout, err = durationConfig(vars, "DEPLOY_DRAIN_TIMEOUT_SECONDS", drainSeconds)
	return r, err
}

func (rt runtimeContext) loadDeployConfig(settings environment, rollback bool) (deployConfig, error) {
	cfg, err := rt.loadGatewayConfig(settings)
	if err != nil {
		return cfg, err
	}
	vars := cfg.FileVars
	cfg.App.Port, err = portConfig(vars, "APP_PORT", defaultAppPort)
	if err != nil {
		return cfg, err
	}
	cfg.App.ComposeDir = rt.projectPath(resolveConfig(vars, "COMPOSE_DIR", defaultComposeDir))
	cfg.Image, err = cfg.registryConfig(settings.registry)
	if err != nil {
		return cfg, err
	}
	cfg.Image.Source, err = imageSourceConfig(vars)
	if err != nil {
		return cfg, err
	}
	if !rollback && cfg.Image.Source == "local" {
		cfg.Build = rt.buildConfig(vars)
	}
	cfg.Release, err = releasePolicy(vars, settings.drainSeconds)
	return cfg, err
}

func releasePolicy(vars map[string]string, drainSeconds int) (releaseConfig, error) {
	r, err := trafficConfig(vars, drainSeconds)
	if err != nil {
		return r, err
	}
	r.HealthTimeout, err = durationConfig(vars, "DEPLOY_HEALTH_TIMEOUT_SECONDS", defaultHealthTimeoutSeconds)
	if err != nil {
		return r, err
	}
	const stopMarginSeconds = 5
	r.StopGraceSeconds = max(drainSeconds, int(r.DrainTimeout/time.Second)) + stopMarginSeconds
	r.KeepImages, err = intConfig(vars, "DEPLOY_KEEP_IMAGES", defaultKeepImages)
	return r, err
}
