//go:build integration

package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 整个场景使用随机项目、临时配置、独立网关和无宿主机端口的数据库。
func dockerTest(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Logf("%s", e.Stderr)
		}
		t.Fatalf("docker %s 失败 %v", args[0], err)
	}
	return strings.TrimSpace(string(out))
}

func testPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
}

func requireLocalDocker(t *testing.T) {
	t.Helper()
	if os.Getenv("DOCKER_HOST") != "" {
		t.Fatal("请在本地 Docker 上运行，测试不接受 DOCKER_HOST")
	}
	endpoint := dockerTest(t, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if !strings.HasPrefix(endpoint, "unix://") && !strings.HasPrefix(endpoint, "npipe://") {
		t.Fatal("集成测试只允许本地 Docker")
	}
}

func fixtureDeployment(t *testing.T) deployment {
	t.Helper()
	requireLocalDocker(t)
	if dockerTest(t, "info", "--format", "{{.OSType}}") != "linux" {
		t.Fatal("需要 Linux 容器")
	}
	root, err := projectRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := "hc-flow-" + strings.ToLower(rand.Text()[:10])
	port := testPort(t)
	compose := filepath.Join(dir, "manifest", "docker", "compose")
	write := func(file, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// 临时网关仅发现本测试的标签。现有 Traefik 不会通过 traefik.enable 发现这些容器。
	for _, file := range []string{"blue.yaml", "green.yaml", "app.yaml", "traefik.yaml"} {
		src, err := os.ReadFile(filepath.Join(root, defaultComposeDir, file))
		if err != nil {
			t.Fatal(err)
		}
		s := strings.ReplaceAll(string(src), "traefik.enable=true", "hc.flow="+name)
		if file == "traefik.yaml" {
			s = strings.ReplaceAll(s, "TRAEFIK_PROVIDERS_DOCKER_EXPOSEDBYDEFAULT: 'false'", "TRAEFIK_PROVIDERS_DOCKER_EXPOSEDBYDEFAULT: 'true'")
			s = strings.ReplaceAll(s, "Label(`traefik.enable`,`true`)", "Label(`hc.flow`,`"+name+"`)")
			s = strings.ReplaceAll(s, "- '${GATEWAY_PUBLISHED_PORT", "- '127.0.0.1:${GATEWAY_PUBLISHED_PORT")
			if !strings.Contains(s, "Label(`hc.flow`,`"+name+"`)") || !strings.Contains(s, "127.0.0.1:${GATEWAY_PUBLISHED_PORT") {
				t.Fatal("隔离网关配置失效")
			}
		} else if file == "app.yaml" {
			s = strings.Replace(s, "environment:", "environment:\n            HC_TRAFFIC_FIXTURE: '1'", 1)
		}
		if strings.Contains(s, "traefik.enable=true") || ((file == "app.yaml" || file == "traefik.yaml") && !strings.Contains(s, "hc.flow="+name)) {
			t.Fatal("测试标签不符合隔离要求")
		}
		write(filepath.Join(compose, file), s)
	}
	password := rand.Text()
	fixtureConfig := filepath.Join(dir, "manifest", "config", "config.test.yaml")
	write(fixtureConfig, fmt.Sprintf(`server:
  address: ":7001"
app:
  keys: ["fixture-key"]
database:
  default:
    dsn: "root:%s@tcp(%s-db:3306)/traffic?timeout=2s"
redis:
  default:
    address: "%s-cache:6379"
logger:
  level: "error"
  outputPaths: ["stdout"]
`, password, name, name))
	// 临时目录仅测试进程可进入，容器中的非 root 用户须可读挂载文件。
	if err := os.Chmod(fixtureConfig, 0644); err != nil {
		t.Fatal(err)
	}
	// 和实际回滚一样解析临时环境文件，显式固定隔离所需的路径、端口和镜像仓库。
	write(filepath.Join(dir, ".env.test"), fmt.Sprintf(`APP_ENV=test
APP_CONFIG_FILE=config.test.yaml
APP_NAME=%s
APP_PORT=7001
COMPOSE_DIR=manifest/docker/compose
IMAGE_REGISTRY=local.invalid
IMAGE_SOURCE=local
GATEWAY_PUBLISHED_PORT=%s
GATEWAY_CONTAINER_PORT=7001
TRAEFIK_COMPOSE_FILE=manifest/docker/compose/traefik.yaml
TRAEFIK_DASHBOARD_ENABLED=false
DEPLOY_HEALTH_TIMEOUT_SECONDS=40
DEPLOY_DRAIN_TIMEOUT_SECONDS=15
DEPLOY_CUTOVER_TIMEOUT_SECONDS=25
DEPLOY_CUTOVER_CONFIRMATIONS=9
DEPLOY_KEEP_IMAGES=10
`, name, port))
	settings, ok := findEnvironment("test")
	if !ok {
		t.Fatal("缺少测试环境定义")
	}
	cfg := deployment{runtimeContext: newRuntime(dir), Options: executionOptions{Rollback: true, Version: "2026-12-17-14-05-31"}}
	cfg.deployConfig, err = cfg.loadDeployConfig(settings, cfg.Options.Rollback)
	if err != nil {
		t.Fatal(err)
	}

	// 清理只使用本次生成的名称和标签，不按通配符或现有 Compose 项目批量删除。
	t.Cleanup(func() {
		clean := func(args ...string) {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			out, err := exec.CommandContext(cleanupCtx, "docker", args...).CombinedOutput()
			if err != nil && !strings.Contains(string(out), "No such") && !strings.Contains(string(out), "not found") {
				t.Errorf("清理 %s 失败 %v %s", name, err, out)
			}
		}
		for _, suffix := range []string{"blue", "green", "gateway", "db", "cache"} {
			clean("rm", "-f", "-v", name+"-"+suffix)
		}
		clean("network", "rm", name+"-network")
		for _, v := range []string{"2026-12-17-14-05-31", "2026-12-17-14-05-32"} {
			clean("image", "rm", formatImageName(name, cfg.Image.Registry, v))
		}
	})
	ctx := t.Context()
	if err := cfg.ensureGateway(ctx); err != nil {
		t.Fatal(err)
	}
	network := name + "-network"
	dockerTest(t, "run", "-d", "--network", network, "--name", name+"-db", "-e", "MYSQL_DATABASE=traffic", "-e", "MYSQL_ROOT_PASSWORD="+password, "mysql:8.4")
	dockerTest(t, "run", "-d", "--network", network, "--name", name+"-cache", "redis:7-alpine")
	buildDir := filepath.Join(dir, "build")
	write(filepath.Join(buildDir, "Dockerfile"), "FROM alpine:3.20\nWORKDIR /app\nCOPY --chmod=755 server /app/main\nUSER 10001:10001\nENTRYPOINT [\"/app/main\"]\n")
	for _, v := range []string{"2026-12-17-14-05-31", "2026-12-17-14-05-32"} {
		binary := filepath.Join(buildDir, "server")
		build := exec.CommandContext(ctx, "go", "build", "-ldflags", "-X app/handler.buildVersion="+v, "-o", binary, "./cmd/deploy/testdata/traffic")
		build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
		build.Dir = root
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("编译测试应用 %v %s", err, out)
		}
		image := formatImageName(name, cfg.Image.Registry, v)
		dockerTest(t, "build", "-q", "-t", image, buildDir)
	}
	if err := poll(ctx, 50*time.Second, time.Second, func(ctx context.Context) error {
		return exec.CommandContext(ctx, "docker", "exec", name+"-db", "mysqladmin", "ping", "-h127.0.0.1", "--silent").Run()
	}); err != nil {
		t.Fatal("临时 MySQL 启动超时", err)
	}
	return cfg
}

func (cfg deployment) ensureGateway(ctx context.Context) error {
	plan, err := cfg.planGateway(ctx)
	if err != nil {
		return err
	}
	return cfg.applyGateway(ctx, plan)
}
