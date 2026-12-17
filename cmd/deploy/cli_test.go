package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 运行真实命令分发与锁逻辑。PATH 只包含临时替身，任何时候都不允许访问真实仓库。
func useDockerStub(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/docker").CombinedOutput(); err != nil {
		t.Fatalf("编译命令替身失败 %v %s", err, out)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HC_TEST_DOCKER", "record")
	if found, err := exec.LookPath("docker"); err != nil || found != bin {
		t.Fatalf("未隔离 Docker 命令 %q %v", found, err)
	}
	return bin
}

func TestDockerReadIncludesStderr(t *testing.T) {
	useDockerStub(t)
	t.Setenv("HC_TEST_FAIL", "inspect failure")
	t.Setenv("HC_TEST_STDERR", "no such container: demo")
	docker := dockerCLI{root: t.TempDir()}
	_, err := docker.read(t.Context(), dockerCall{args: []string{"inspect", "failure"}})
	if err == nil || !strings.Contains(err.Error(), "no such container: demo") {
		t.Fatalf("错误缺少 Docker stderr: %v", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("错误链未保留退出状态: %v", err)
	}
	t.Setenv("HC_TEST_STDERR", strings.Repeat("错", 4100)+"尾部")
	_, err = docker.read(t.Context(), dockerCall{args: []string{"inspect", "failure"}})
	if err == nil || !strings.Contains(err.Error(), "已截断") || strings.Contains(err.Error(), "尾部") || strings.Count(err.Error(), "错") != 4096 {
		t.Fatal("长错误信息未按字符截断")
	}
}

const cliEnv = "APP_ENV=local\nAPP_NAME=demo\nAPP_CONFIG_FILE=config.local.yaml\nIMAGE_REGISTRY=example.invalid/demo\nIMAGE_SOURCE=local\nGATEWAY_PUBLISHED_PORT=12345\n"

func cliFixture(t *testing.T) (runtimeContext, *scenario) {
	t.Helper()
	dir := t.TempDir()
	rt := newRuntime(dir)
	gateway := &scenario{t: t, active: "blue", slots: map[string]string{"blue": "2026-12-17-14-05-31"}}
	rt.probeClient = &http.Client{Transport: gateway}
	env := cliEnv
	if err := os.WriteFile(filepath.Join(dir, ".env.local"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"test", "production"} {
		content := strings.NewReplacer("APP_ENV=local", "APP_ENV="+target, "config.local.yaml", "config."+target+".yaml", "example.invalid/demo", "example.invalid/"+target).Replace(env)
		if err := os.WriteFile(filepath.Join(dir, ".env."+target), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	configDir := filepath.Join(dir, "manifest", "config")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.local.yaml"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HC_TEST_FAIL", "")
	return rt, gateway
}

func TestDockerCLISequence(t *testing.T) {
	useDockerStub(t)
	const ref = "example.invalid/demo/demo:"
	id := "sha256:" + strings.Repeat("a", 64)
	const lookup = "image ls --quiet --no-trunc " + ref + "2026-12-17-14-05-31"
	versionTag := "tag " + id + " " + ref + "2026-12-17-14-05-31"
	const push = "push " + ref + "2026-12-17-14-05-31"
	inspect := "image inspect --format {{.Id}} " + id
	for _, tc := range []struct {
		cmd, failure string
		steps        []string
	}{
		{"push local", "读取最近本地构建记录失败", nil},
		{"push test", "读取最近本地构建记录失败", nil},
		{"push production", "读取最近本地构建记录失败", nil},
		{"build test version=2026-12-17-14-05-31", "", []string{"build --build-arg APP_VERSION=2026-12-17-14-05-31"}},
		{"build local", "", []string{"build --build-arg APP_VERSION="}},
		{"build local version=2026-12-17-14-05-31", "", []string{"-t " + ref + "2026-12-17-14-05-31"}},
		{"build local version=2026-12-17-14-05-31", "build", []string{"build --build-arg APP_VERSION=2026-12-17-14-05-31"}},
		{"push local version=2026-12-17-14-05-31", "", []string{lookup, versionTag, push}},
		{"push local version=2026-12-17-14-05-31", lookup, []string{lookup}},
		{"push local version=2026-12-17-14-05-31", versionTag, []string{lookup, versionTag}},
		{"push local version=2026-12-17-14-05-31", push, []string{lookup, versionTag, push}},
		{"push test version=2026-12-17-14-05-31", "", []string{lookup, "tag " + id + " example.invalid/test/demo:2026-12-17-14-05-31", "push example.invalid/test/demo:2026-12-17-14-05-31"}},
		{"push production version=2026-12-17-14-05-31", "", []string{lookup, "tag " + id + " example.invalid/production/demo:2026-12-17-14-05-31", "push example.invalid/production/demo:2026-12-17-14-05-31"}},
		{"push local", "", []string{inspect, versionTag, push}},
		{"push test", "", []string{inspect, "tag " + id + " example.invalid/test/demo:2026-12-17-14-05-31", "push example.invalid/test/demo:2026-12-17-14-05-31"}},
		{"push production", "", []string{inspect, "tag " + id + " example.invalid/production/demo:2026-12-17-14-05-31", "push example.invalid/production/demo:2026-12-17-14-05-31"}},
		{"rollback local", "必须指定 version", nil},
		{"deploy local", "config --format", []string{"ps -a", "config --format json"}},
		{"deploy local version=2026-12-17-14-05-31", "config --format", []string{"ps -a", "config --format json"}},
		{"rollback local version=2026-12-17-14-05-31", "ps -a", []string{"ps -a"}},
		{"cleanup local keep=green", "ps -a", []string{"ps -a"}},
		{"status local", "没有对应的运行实例", []string{"ps --filter name=demo", "network ls", "volume ls", "ps -a", "ps -a"}},
		{"status", "", []string{"inspect --format", "inspect --format", "ps --filter name=demo", "network ls", "volume ls"}},
		{"status", "volume ls", []string{"inspect --format", "inspect --format", "ps --filter name=demo", "network ls", "volume ls"}},
		{"start-local-db", "", []string{"up -d"}},
		{"stop-local-db", "", []string{"stop mysql redis"}},
		{"stop-local-db", "stop mysql", []string{"stop mysql redis"}},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			rt, gateway := cliFixture(t)
			if len(tc.steps) > 0 && tc.steps[0] == inspect {
				record := buildRecord{Version: "2026-12-17-14-05-31", Source: ref + "2026-12-17-14-05-31", ImageID: id, BuiltAt: time.Now().UTC()}
				if err := rt.writeBuildRecord(record); err != nil {
					t.Fatal(err)
				}
			}
			file := rt.projectPath("calls.txt")
			if err := os.WriteFile(file, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HC_TEST_FAIL", tc.failure)

			before := timestampVersion(time.Now())
			failure := rt.run(t.Context(), strings.Fields(tc.cmd))
			after := timestampVersion(time.Now())
			wantProbes := 0
			if tc.cmd == "status local" {
				wantProbes = 1
			}
			if gateway.count("route.blue") != wantProbes {
				t.Fatal("网关探测次数错误", gateway.events)
			}
			if (failure == nil) != (tc.failure == "") {
				t.Fatalf("运行结果 %v", failure)
			}
			if tc.failure != "" && !strings.Contains(fmt.Sprint(failure), tc.failure) {
				t.Fatalf("预期拒绝原因 %q，实际 %v", tc.failure, failure)
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(data) == 0 {
				lines = nil
			}
			if len(lines) != len(tc.steps) {
				t.Fatalf("命令数量错误 %v", lines)
			}
			for i, step := range tc.steps {
				if !strings.Contains(lines[i], step) {
					t.Errorf("步骤 %d 应包含 %q，实际 %s", i, step, lines[i])
				}
			}
			if strings.HasPrefix(tc.cmd, "build ") && tc.failure == "" {
				if !strings.HasSuffix(lines[0], " .") || strings.Contains(lines[0], "--iidfile") != strings.HasPrefix(tc.cmd, "build local") {
					t.Fatalf("构建上下文或镜像 ID 参数异常 %s", lines[0])
				}
			}
			if tc.cmd == "build local" {
				checkAutomaticBuild(t, rt, lines[0], before, after, ref, id)
			}
		})
	}
}

func checkAutomaticBuild(t *testing.T, rt runtimeContext, line, before, after, ref, id string) {
	t.Helper()

	_, rest, ok := strings.Cut(line, "APP_VERSION=")
	if !ok {
		t.Fatal("构建参数缺少版本")
	}
	version := strings.Fields(rest)[0]
	if _, err := time.Parse(buildVersionTimeLayout, version); err != nil || version < before || version > after {
		t.Fatalf("自动版本 %q 不在构建时间 %s 至 %s 内", version, before, after)
	}
	if !strings.Contains(line, "-t "+ref+version) {
		t.Fatalf("编译版本和镜像标签不一致 %s", line)
	}
	record, err := rt.readBuildRecord(deployConfig{App: appConfig{Name: "demo"}, Image: imageConfig{Registry: "example.invalid/demo"}})
	if err != nil || record.Version != version || record.ImageID != id {
		t.Fatalf("自动构建记录与构建结果不一致 %+v %v", record, err)
	}
}

func TestCLIConfigIsolation(t *testing.T) {
	bin := useDockerStub(t)
	t.Run("取消已启动的凭证助手", func(t *testing.T) {
		helper := filepath.Join(filepath.Dir(bin), "docker-credential-fixture"+filepath.Ext(bin))
		if err := os.Link(bin, helper); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		marker := filepath.Join(dir, "started")
		t.Setenv("HC_TEST_HELPER_STARTED", marker)
		t.Setenv("DOCKER_CONFIG", dir)
		t.Setenv("IMAGE_REGISTRY_USERNAME", "")
		const config = `{"credsStore":"missing","credHelpers":{"registry.invalid":"fixture"},"auths":{"registry.invalid":{"username":"stale"}}}`
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := resolveRegistryCredentials(ctx, nil, "registry.invalid")
			result <- err
		}()
		if err := poll(t.Context(), 4*time.Second, 10*time.Millisecond, func(context.Context) error { _, err := os.Stat(marker); return err }); err != nil {
			t.Fatal(err)
		}
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("取消未传递到凭证助手 %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("凭证助手未及时退出")
		}
	})

	t.Run("显式版本不依赖构建记录", func(t *testing.T) {
		rt, _ := cliFixture(t)
		if err := os.MkdirAll(filepath.Dir(rt.recordPath()), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rt.recordPath(), []byte("损坏记录"), 0600); err != nil {
			t.Fatal(err)
		}
		file := rt.projectPath("calls.txt")
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := rt.run(t.Context(), []string{"push", "test", "version=2026-12-17-14-05-31"}); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(file); err != nil || !strings.Contains(string(data), "push example.invalid/test/demo:2026-12-17-14-05-31") {
			t.Fatalf("显式版本推送未成功 %s %v", data, err)
		}
	})
	t.Run("镜像和本地数据库命令不依赖部署参数", func(t *testing.T) {
		rt, _ := cliFixture(t)
		for _, target := range []string{"local", "test", "production"} {
			path := rt.projectPath(".env." + target)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			// 仓库和应用名有效，部署专用参数故意错误。
			data = append(data, []byte("DEPLOY_HEALTH_TIMEOUT_SECONDS=invalid\nTRAEFIK_DASHBOARD_ENABLED=invalid\nIMAGE_SOURCE=invalid\nAPP_CONFIG_FILE=wrong.yaml\n")...)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{{"build", "local", "version=2026-12-17-14-05-31"}, {"start-local-db"}, {"stop-local-db"}} {
			if err := rt.run(t.Context(), args); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(rt.projectPath(".env.local"), []byte(cliEnv+"APP_PORT=bad\nIMAGE_SOURCE=bad\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := rt.run(t.Context(), []string{"build", "local"}); err == nil || !strings.Contains(err.Error(), "APP_PORT") {
			t.Fatalf("构建未校验应用端口，%v", err)
		}
		for _, target := range []string{"local", "test", "production"} {
			for _, explicit := range []bool{false, true} {
				args := []string{"push", target}
				if explicit {
					args = append(args, "version=2026-12-17-14-05-31")
				}
				if err := rt.run(t.Context(), args); err != nil {
					t.Fatal(err)
				}
			}
			settings, _ := findEnvironment(target)
			if _, err := rt.loadDeployConfig(settings, false); err == nil {
				t.Fatalf("%s 的部署配置错误未被识别", target)
			}
		}
	})
	t.Run("查询和恢复不依赖镜像或新实例配置", func(t *testing.T) {
		rt, gateway := cliFixture(t)
		path := rt.projectPath(".env.local")
		content := cliEnv + "IMAGE_REGISTRY=bad host\nIMAGE_SOURCE=bad\nAPP_PORT=bad\nDEPLOY_HEALTH_TIMEOUT_SECONDS=bad\nDEPLOY_KEEP_IMAGES=bad\n"
		if err := os.WriteFile(path, []byte(content+"DEPLOY_DRAIN_TIMEOUT_SECONDS=bad\n"), 0600); err != nil {
			t.Fatal(err)
		}
		// 替身返回空容器列表，网关仍能响应，此时必须报告路由无对应实例。
		if err := rt.run(t.Context(), []string{"status", "local"}); err == nil || !strings.Contains(err.Error(), "没有对应的运行实例") || gateway.count("route.blue") != 1 {
			t.Fatalf("未正确核对网关与容器，%v", err)
		}
		if err := os.WriteFile(path, []byte(content+"GATEWAY_CONTAINER_PORT=bad\nTRAEFIK_DASHBOARD_ENABLED=bad\n"), 0600); err != nil {
			t.Fatal(err)
		}
		// 替身返回空容器列表，必须进入实例检查并安全拒绝清理。
		if err := rt.run(t.Context(), []string{"cleanup", "local", "keep=blue"}); err == nil || !strings.Contains(err.Error(), "清理要求蓝绿两个实例均存在") {
			t.Fatalf("未按实际实例状态拦截清理，%v", err)
		}
	})
	t.Run("远程镜像部署缺少版本", func(t *testing.T) {
		rt, _ := cliFixture(t)
		if err := os.WriteFile(rt.projectPath(".env.local"), []byte(strings.ReplaceAll(cliEnv, "IMAGE_SOURCE=local", "IMAGE_SOURCE=remote")), 0600); err != nil {
			t.Fatal(err)
		}
		file := rt.projectPath("calls.txt")
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		failure := rt.run(t.Context(), []string{"deploy", "local"})
		if !strings.Contains(fmt.Sprint(failure), "local 使用远程镜像时必须指定 version") {
			t.Fatalf("预期缺少版本时拒绝部署，实际 %v", failure)
		}
		if data, err := os.ReadFile(file); err != nil || len(data) != 0 {
			t.Fatalf("缺少远程版本时不应执行 Docker 命令 %q %v", data, err)
		}
	})
}
