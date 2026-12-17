package main

import (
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
func TestDockerCLISequence(t *testing.T) {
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
	saved := cliRuntime.probeClient
	gateway := &scenario{t: t, active: "blue", slots: map[string]string{"blue": "2026-12-17-14-05-31"}}
	cliRuntime.probeClient = &http.Client{Transport: gateway}
	t.Cleanup(func() { cliRuntime.probeClient = saved })
	oldRoot, args := cliRuntime.root, os.Args
	cliRuntime.root = dir
	t.Cleanup(func() { cliRuntime.root = oldRoot; os.Args = args })
	env := "APP_ENV=local\nAPP_NAME=demo\nAPP_CONFIG_FILE=config.local.yaml\nIMAGE_REGISTRY=example.invalid/demo\nIMAGE_SOURCE=local\nGATEWAY_PUBLISHED_PORT=12345\n"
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
		{"status local", "", []string{"ps --filter name=demo", "network ls", "volume ls", "ps -a", "ps -a"}},
		{"status", "", []string{"inspect --format", "inspect --format", "ps --filter name=demo", "network ls", "volume ls"}},
		{"status", "volume ls", []string{"inspect --format", "inspect --format", "ps --filter name=demo", "network ls", "volume ls"}},
		{"start-local-db", "", []string{"up -d"}},
		{"stop-local-db", "", []string{"stop mysql redis"}},
		{"stop-local-db", "stop mysql", []string{"stop mysql redis"}},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			file := filepath.Join(dir, "calls.txt")
			if err := os.WriteFile(file, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HC_TEST_FAIL", tc.failure)
			os.Args = append([]string{"deploy"}, strings.Fields(tc.cmd)...)
			before := timestampVersion(time.Now())
			failure := func() (result any) { defer func() { result = recover() }(); run(); return nil }()
			after := timestampVersion(time.Now())
			if strings.HasPrefix(tc.cmd, "status") && gateway.count("route.blue") != 1 {
				t.Fatal("状态查询未探测网关")
			}
			if (failure == nil) != (tc.failure == "") {
				t.Fatalf("运行结果 %v", failure)
			}
			if len(tc.steps) == 0 && !strings.Contains(fmt.Sprint(failure), tc.failure) {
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
			if tc.cmd == "build local" {
				_, rest, ok := strings.Cut(lines[0], "APP_VERSION=")
				if !ok {
					t.Fatal("构建参数缺少版本")
				}
				version := strings.Fields(rest)[0]
				if _, err := time.Parse(buildVersionTimeLayout, version); err != nil || version < before || version > after {
					t.Fatalf("自动版本 %q 不在构建时间 %s 至 %s 内", version, before, after)
				}
				if !strings.Contains(lines[0], "-t "+ref+version+"") {
					t.Fatalf("编译版本和镜像标签不一致 %s", lines[0])
				}
				record, err := readBuildRecord(deployConfig{AppName: "demo", Registry: "example.invalid/demo"})
				if err != nil || record.Version != version || record.ImageID != id {
					t.Fatalf("自动构建记录与构建结果不一致 %+v %v", record, err)
				}
			}
		})
	}
	t.Run("显式版本不依赖构建记录", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, buildRecordDirectory, "local.json"), []byte("损坏记录"), 0600); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "calls.txt")
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HC_TEST_FAIL", "")
		os.Args = []string{"deploy", "push", "test", "version=2026-12-17-14-05-31"}
		run()
		if data, err := os.ReadFile(file); err != nil || !strings.Contains(string(data), "push example.invalid/test/demo:2026-12-17-14-05-31") {
			t.Fatalf("显式版本推送未成功 %s %v", data, err)
		}
	})
	t.Run("镜像命令不依赖部署参数", func(t *testing.T) {
		originals := map[string][]byte{}
		for _, target := range []string{"local", "test", "production"} {
			path := filepath.Join(dir, ".env."+target)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			originals[path] = data
			// 仓库和应用名有效，部署专用参数故意错误。
			data = append(data, []byte("DEPLOY_HEALTH_TIMEOUT_SECONDS=invalid\nTRAEFIK_DASHBOARD_ENABLED=invalid\nIMAGE_SOURCE=invalid\nAPP_CONFIG_FILE=wrong.yaml\n")...)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			for path, data := range originals {
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Error(err)
				}
			}
		})
		t.Setenv("HC_TEST_FAIL", "")
		os.Args = []string{"deploy", "build", "local", "version=2026-12-17-14-05-31"}
		run()
		for _, target := range []string{"local", "test", "production"} {
			for _, explicit := range []bool{false, true} {
				os.Args = []string{"deploy", "push", target}
				if explicit {
					os.Args = append(os.Args, "version=2026-12-17-14-05-31")
				}
				run()
			}
			if _, err := loadDeployConfig(target); err == nil {
				t.Fatalf("%s 的部署配置错误未被识别", target)
			}
		}
	})
	t.Run("远程镜像部署缺少版本", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, ".env.local"), []byte(strings.ReplaceAll(env, "IMAGE_SOURCE=local", "IMAGE_SOURCE=remote")), 0600); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "calls.txt")
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		os.Args = []string{"deploy", "deploy", "local"}
		failure := func() (result any) { defer func() { result = recover() }(); run(); return nil }()
		if !strings.Contains(fmt.Sprint(failure), "local 使用远程镜像时必须指定 version") {
			t.Fatalf("预期缺少版本时拒绝部署，实际 %v", failure)
		}
		if data, err := os.ReadFile(file); err != nil || len(data) != 0 {
			t.Fatalf("缺少远程版本时不应执行 Docker 命令 %q %v", data, err)
		}
	})
}
