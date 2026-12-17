package main

import (
	"time"
)

// 默认部署参数及构建工具配置。
const (
	// defaultAppName 应用名，同时是容器名前缀（server-go-blue / server-go-green）。
	defaultAppName = "server-go"

	// defaultGatewayPublishedPort Traefik 网关发布到宿主机的端口（published port），也是健康探测入口。
	defaultGatewayPublishedPort = "7001"

	// defaultGatewayContainerPort Traefik 容器内的 entrypoint 端口（container port）。
	defaultGatewayContainerPort = "7001"

	// defaultAppPort 应用容器内 HTTP 端口，需与 Traefik 后端端口一致。
	defaultAppPort = "7001"

	// defaultDashboardPort Traefik Dashboard 在宿主机上的端口。
	defaultDashboardPort = "18080"

	// defaultHealthTimeoutSeconds 等待新容器通过健康检查的最长秒数。
	defaultHealthTimeoutSeconds = 60

	// defaultCutoverTimeoutSeconds 确认网关已切到新颜色的最长秒数。
	defaultCutoverTimeoutSeconds = 30

	// defaultCutoverConfirmations 网关连续命中新颜色的最少探测次数。
	defaultCutoverConfirmations = 9

	// defaultDrainTimeoutSeconds 等待旧容器排空在途请求的最长秒数。
	defaultDrainTimeoutSeconds = 15

	// defaultKeepImages 镜像清理时保留的最新版本数量。
	defaultKeepImages = 10

	// defaultImageSource 镜像来源：local（现场构建）或 remote（拉取仓库镜像）。
	defaultImageSource = "remote"

	// defaultTraefikComposeFile Traefik 网关的 compose 文件路径。
	defaultTraefikComposeFile = "manifest/docker/compose/traefik.yaml"

	// defaultTraefikDashboardFile Dashboard 的 compose overlay 文件路径。
	defaultTraefikDashboardFile = "manifest/docker/compose/traefik.dashboard.yaml"

	// defaultDockerfile 构建应用镜像使用的 Dockerfile 路径。
	defaultDockerfile = "manifest/docker/Dockerfile"

	// defaultLocalDBComposeFile 本地 MySQL/Redis 的 compose 文件路径。
	defaultLocalDBComposeFile = "manifest/docker/compose/local.yaml"

	// defaultComposeDir blue/green 槽位 compose 文件所在目录。
	defaultComposeDir = "manifest/docker/compose"

	// defaultGoProxy 构建镜像时传给 go mod download 的模块代理。
	defaultGoProxy = "https://proxy.golang.org,direct"

	// defaultGoSumDB 构建镜像时校验模块校验和所用的数据库。
	defaultGoSumDB = "sum.golang.org"

	// defaultGoPrivate 构建镜像时跳过代理与校验的私有模块前缀。
	defaultGoPrivate = ""

	// defaultGetOutputTimeout 执行外部命令（docker 等）的默认超时，防止部署挂死。
	// 仅约束只读命令，Docker 写操作需等待结束再释放锁。
	defaultGetOutputTimeout = 60 * time.Second
)

var registryByEnv = map[string]string{
	"local":      "ccr.ccs.tencentyun.com/justsoso-local",
	"test":       "ccr.ccs.tencentyun.com/justsoso-test",
	"production": "ccr.ccs.tencentyun.com/justsoso-production",
}
