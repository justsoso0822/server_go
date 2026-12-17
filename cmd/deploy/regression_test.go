package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// 捕获进程标准输出与标准错误。必须在 run 结束后关闭写端再读取，
// 避免在 synctest 气泡内留下阻塞在管道上的读取。
func captureOutput(t *testing.T, run func()) (string, string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origOut, origErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	run()
	os.Stdout, os.Stderr = origOut, origErr
	outW.Close()
	errW.Close()
	stdout, _ := io.ReadAll(outR)
	stderr, _ := io.ReadAll(errR)
	outR.Close()
	errR.Close()
	return string(stdout), string(stderr)
}

// 探测在超时到期的同一时刻返回成功时，成功结果不能被同时到期的超时否决。
// 否则 waitForHealthy 会误判并删除已经健康的新容器。
func TestPollKeepsSuccessAtDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if err := poll(t.Context(), time.Second, 10*time.Millisecond, func(context.Context) error {
			// 探测耗时超过超时，但最终成功返回。ctx 在此期间已经到期。
			time.Sleep(2 * time.Second)
			return nil
		}); err != nil {
			t.Fatalf("探测成功被超时否决: %v", err)
		}
		// 超时后仍未成功必须报错，且保留最后一次探测原因。
		last := errors.New("探测失败")
		err := poll(t.Context(), time.Second, 10*time.Millisecond, func(context.Context) error { return last })
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, last) {
			t.Fatalf("超时错误链不完整: %v", err)
		}
	})
}

// 缺少 = 的行必须报错并给出行号，不能静默回落到默认值。
func TestLoadEnvRejectsLineWithoutEquals(t *testing.T) {
	rt := newRuntime(t.TempDir())
	file := rt.projectPath(".env.local")
	if err := os.WriteFile(file, []byte("APP_NAME=demo\n# 注释\n\nAPP_ENV local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	vars, err := loadEnv(file)
	if err == nil || vars != nil || !strings.Contains(err.Error(), "第 4 行") || !strings.Contains(err.Error(), "APP_ENV local") {
		t.Fatalf("缺少 = 的行未被拦截: %v %v", vars, err)
	}
	// export 前缀与空值仍然合法。
	if err := os.WriteFile(file, []byte("export APP_NAME=demo\nAPP_ENV=\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if vars, err := loadEnv(file); err != nil || vars["APP_NAME"] != "demo" || vars["APP_ENV"] != "" {
		t.Fatalf("合法行解析失败: %v %v", vars, err)
	}
	// status 未指定环境时会依次读取各环境文件，格式错误必须暴露而不是跳过。
	rt = newRuntime(t.TempDir())
	if err := os.WriteFile(rt.projectPath(".env.test"), []byte("APP_NAME demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if name, err := rt.getAppName(); err == nil || name != "" || !strings.Contains(err.Error(), "第 1 行") {
		t.Fatalf("格式错误的环境文件被跳过: %q %v", name, err)
	}
}

// 新版本已接流、旧实例待手工清理时，必须与真正的发布失败区分开。
func TestDeployReportsCompletedCutover(t *testing.T) {
	t.Run("旧实例异常", func(t *testing.T) {
		simulate(t, func(s *scenario) {
			t := s.t
			ctx := t.Context()
			raw, err := s.cfg.output(ctx, "inspect", "--format", "{{json .}}", "demo-blue")
			if err != nil {
				t.Fatal(err)
			}
			s.replies["inspect.blue"] = strings.Replace(raw, `"Running":true`, `"Running":true,"Restarting":true`, 1)
			var deployErr error
			stdout, stderr := captureOutput(t, func() { deployErr = s.cfg.deploy(ctx) })
			var completed *cutoverCompletedError
			if !errors.As(deployErr, &completed) || completed.Unwrap() == nil {
				t.Fatalf("已接流的结果未与发布失败区分: %v", deployErr)
			}
			if !strings.Contains(stdout, "新版本已接流") || !strings.Contains(stdout, "2026-12-17-14-05-32") {
				t.Fatalf("标准输出未确认新版本已接流: %q", stdout)
			}
			if !strings.Contains(stderr, "未完成清理") || !strings.Contains(stderr, "discard=blue") {
				t.Fatalf("标准错误缺少待清理原因: %q", stderr)
			}
			// 服务已经恢复，但退出码语义保持不变，仍需人工处理旧实例。
			if s.active != "green" || deployErr == nil {
				t.Fatalf("新版本未接流或错误被吞掉: %v %v", s.active, deployErr)
			}
		})
	})
	t.Run("正常发布", func(t *testing.T) {
		simulate(t, func(s *scenario) {
			t := s.t
			var deployErr error
			stdout, _ := captureOutput(t, func() { deployErr = s.cfg.deploy(t.Context()) })
			var completed *cutoverCompletedError
			if deployErr != nil || errors.As(deployErr, &completed) || !strings.Contains(stdout, "发布成功") {
				t.Fatalf("正常发布被标记为待清理: %v %q", deployErr, stdout)
			}
		})
	})
}

// status 的实例异常与部署拦截必须影响返回值，巡检脚本不能只看输出。
func TestStatusIssuesAffectResult(t *testing.T) {
	const route = `{"status":"ok","color":"blue","version":"2026-12-17-14-05-31","environment":"test"}`
	for _, tc := range []struct {
		name, abnormal, gatewayHash, response, want string
	}{
		{"状态正常", "", "a", route, ""},
		{"绿色接流", "", "a", strings.Replace(route, "blue", "green", 1), ""},
		{"实例异常", "restarting", "a", route, "restarting"},
		{"部署将被拦截", "", "b", route, "下次部署将被拦截"},
		{"未知颜色", "", "a", strings.Replace(route, "blue", "red", 1), "未知颜色"},
		{"环境不符", "", "a", strings.Replace(route, "test", "production", 1), "production"},
		{"版本不符", "", "a", strings.Replace(route, "05-31", "05-32", 1), "05-32"},
		{"版本缺失", "", "a", `{"status":"ok","color":"blue","environment":"test"}`, "不符"},
		{"异常响应", "", "a", strings.Replace(route, "ok", "unavailable", 1), "异常状态"},
		{"兼容旧版", "", "a", `{"color":"blue","version":"2026-12-17-14-05-31"}`, ""},
		{"旧版也须核对版本", "", "a", `{"color":"blue","version":"wrong"}`, "不符"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := deployment{
				runtimeContext: newRuntime(t.TempDir()),
				deployConfig: deployConfig{
					Env: "test", EnvFile: ".env.test",
					App:     appConfig{Name: "demo", Port: "7001", ConfigFile: "config.test.yaml"},
					Image:   imageConfig{Source: "remote", Registry: "example.invalid"},
					Gateway: gatewayConfig{PublishedPort: "12345", ComposeFile: "traefik.yaml"},
				},
			}
			cfg.executor = &statusDocker{abnormal: tc.abnormal, gatewayHash: strings.Repeat(tc.gatewayHash, 64), wantHash: strings.Repeat("a", 64)}
			cfg.probeClient = &http.Client{Transport: fixedRoute{tc.response}}
			err := cfg.showStatus(t.Context())
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("status 结果 %v，期望包含 %q", err, tc.want)
			}
		})
	}
}

type fixedRoute struct{ body string }

func (r fixedRoute) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(r.body)), Header: make(http.Header), Request: req}, nil
}

// 只覆盖 showStatus 需要的只读查询，不参与任何发布决策。
type statusDocker struct {
	abnormal, gatewayHash, wantHash string
}

func (d *statusDocker) write(context.Context, dockerCall) error {
	return fmt.Errorf("status 不应执行写操作")
}

func (d *statusDocker) read(ctx context.Context, call dockerCall) (string, error) {
	a := call.args
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch a[0] {
	case "ps":
		if a[len(a)-1] == "{{.Names}}" {
			return "demo-blue\ndemo-green\ndemo-gateway", nil
		}
		return "NAMES demo-blue", nil
	case "network", "volume":
		return "", nil
	case "inspect":
		name := a[len(a)-1]
		if name == "demo-gateway" {
			return jsonValue(map[string]any{
				"Config": map[string]any{"Labels": map[string]string{
					"com.docker.compose.project":     "demo",
					"com.docker.compose.service":     "traefik",
					"com.docker.compose.config-hash": d.gatewayHash,
				}},
				"State": map[string]any{"Running": true, "Health": map[string]string{"Status": "healthy"}},
			}), nil
		}
		color := strings.TrimPrefix(name, "demo-")
		state := map[string]any{"Running": true}
		if d.abnormal != "" {
			state["Status"] = d.abnormal
		}
		return jsonValue(map[string]any{
			"Id": "id-" + color,
			"Config": map[string]any{
				"Labels": map[string]string{
					"com.docker.compose.project":                       "demo",
					"com.docker.compose.service":                       color,
					"traefik.http.routers.demo-" + color + ".priority": "100",
				},
				"Env": []string{"APP_ENV=test", "APP_COLOR=" + color, "APP_CONFIG_FILE=config.test.yaml", "APP_PORT=7001", "APP_VERSION=2026-12-17-14-05-31"},
			},
			"State": state,
		}), nil
	case "compose":
		return "traefik " + d.wantHash, nil
	}
	return "", fmt.Errorf("未预期的查询 %q", a)
}

// 镜像 ID 文件必须放在 MkdirTemp 原子创建的独占目录内，消除先删后建的抢占窗口。
func TestBuildIIDFileUsesExclusiveDirectory(t *testing.T) {
	local, _ := isolatedBuildRecord(t)
	docker := &iidProbeDocker{buildRecordDocker: buildRecordDocker{id: "sha256:" + strings.Repeat("b", 64)}}
	local.executor = docker
	local.Options.Version = "2026-12-17-14-05-32"
	if err := local.buildImage(t.Context()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(docker.path)
	if docker.statErr != nil {
		t.Fatalf("交给 Docker 前未创建独占目录: %v", docker.statErr)
	}
	if filepath.Base(docker.path) != "image.iid" || !strings.HasPrefix(filepath.Base(dir), "iid-") || filepath.Dir(dir) != local.projectPath(buildRecordDirectory) {
		t.Fatalf("镜像 ID 文件位置异常: %s", docker.path)
	}
	// 构建结束后独占目录必须随记录一起清理，只保留构建记录本身。
	entries, err := os.ReadDir(local.projectPath(buildRecordDirectory))
	if err != nil || len(entries) != 1 || entries[0].Name() != "local.json" {
		t.Fatalf("独占目录未清理: %v %v", entries, err)
	}
}

type iidProbeDocker struct {
	buildRecordDocker
	path    string
	statErr error
}

func (d *iidProbeDocker) write(ctx context.Context, call dockerCall) error {
	if i := slices.Index(call.args, "--iidfile"); i >= 0 && i+1 < len(call.args) {
		d.path = call.args[i+1]
		_, d.statErr = os.Stat(filepath.Dir(d.path))
	}
	return d.buildRecordDocker.write(ctx, call)
}

// 参数校验与赋值分离后，各命令接受的参数集合不能变化。
func TestAcceptedOptionBoundaries(t *testing.T) {
	const version = "version=2026-12-17-14-05-30"
	for _, tc := range []struct {
		args  []string
		force string
		ok    bool
	}{
		{[]string{"deploy", "local", "-f"}, "true", true},
		{[]string{"rollback", "test", version, "-f"}, "true", true},
		{[]string{"deploy", "local", "force=true"}, "", false},
		{[]string{"build", "local", "-f"}, "", false},
		{[]string{"push", "local", "-f"}, "", false},
		{[]string{"status", "local", "-f"}, "", false},
		{[]string{"tags", "test", version}, "", false},
		{[]string{"cleanup", "local", "keep=blue", "offline=true"}, "", true},
		{[]string{"cleanup", "local", "keep=blue", "offline=false"}, "", false},
		{[]string{"cleanup", "local", "keep=blue", version}, "", false},
		{[]string{"cleanup", "local", "keep=blue", "discard=blue"}, "", false},
		{[]string{"cleanup", "local", "keep=blue", "keep=green"}, "", false},
		{[]string{"cleanup", "local", "discard=green"}, "", false},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			_, opts, err := parseOptions(tc.args)
			if (err == nil) != tc.ok || err == nil && opts["force"] != tc.force {
				t.Fatalf("参数 %v 解析为 %v %v，期望接受=%t force=%q", tc.args, opts, err, tc.ok, tc.force)
			}
		})
	}
}

// 凭证缺失保持静默，损坏或助手异常必须提示排查方向，但仍降级为匿名查询。
func TestCredentialFallbackWarnings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("IMAGE_REGISTRY_USERNAME", "")
	t.Setenv("IMAGE_REGISTRY_PASSWORD", "")
	const host = "registry.invalid"
	var got registryCredentials
	var err error
	_, stderr := captureOutput(t, func() { got, err = resolveRegistryCredentials(t.Context(), nil, host) })
	if err != nil || got != (registryCredentials{}) || stderr != "" {
		t.Fatalf("凭证文件缺失应静默降级: %v %v %q", got, err, stderr)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	_, stderr = captureOutput(t, func() { got, err = resolveRegistryCredentials(t.Context(), nil, host) })
	if err != nil || got != (registryCredentials{}) || !strings.Contains(stderr, "不是合法 JSON") || !strings.Contains(stderr, "config.json") {
		t.Fatalf("凭证文件损坏应提示并降级: %v %v %q", got, err, stderr)
	}
}
