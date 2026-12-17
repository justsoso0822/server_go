package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDeploymentLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deploy.lock")
	first, err := lockDeployment(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := lockDeployment(path); err == nil {
		second.Close()
		t.Fatal("允许了并发部署")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := lockDeployment(path)
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}

func TestDrainRequiresExplicitZero(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{"", false},
		{"{}", false},
		{`{"color":"blue","rejecting":true}`, false},
		{`{"color":"blue","rejecting":true,"activeRequests":null}`, false},
		{`{"color":"blue","rejecting":true,"activeRequests":-1}`, false},
		{`{"color":"green","rejecting":true,"activeRequests":0}`, false},
		{`{"color":"blue","rejecting":true,"activeRequests":1}`, false},
		{`{"color":"blue","rejecting":false,"activeRequests":0}`, false},
		{`{"color":"blue","rejecting":true,"activeRequests":0}`, true},
	} {
		d, err := parseDetail(tc.raw, "blue")
		if (err == nil && d.drained()) != tc.ok {
			t.Errorf("排水判断错误 %s", tc.raw)
		}
	}
}

type fakeTraffic struct {
	steps    []string
	failures string
	cancel   context.CancelFunc
}

func (f *fakeTraffic) step(ctx context.Context, name string) error {
	f.steps = append(f.steps, name)
	if name == "确认green" && f.cancel != nil {
		f.cancel()
	}
	if strings.Contains(f.failures, name) {
		return errors.New(name)
	}
	return ctx.Err()
}
func (f *fakeTraffic) gate(ctx context.Context, s slot, open bool) error {
	if open {
		return f.step(ctx, "开启"+s.Color)
	}
	return f.step(ctx, "关闭"+s.Color)
}
func (f *fakeTraffic) confirmGatewayRoute(ctx context.Context, s slot) error {
	return f.step(ctx, "确认"+s.Color)
}
func (f *fakeTraffic) retire(ctx context.Context, s slot) error { return f.step(ctx, "排水"+s.Color) }

func TestSwitchTraffic(t *testing.T) {
	for _, tc := range []struct{ name, failures, steps string }{
		{"成功", "", "开启green 确认green 排水blue"},
		{"放行失败", "开启green", "开启green 关闭green 确认blue 排水green"},
		{"中断", "", "开启green 确认green 关闭green 确认blue 排水green"},
		{"确认失败", "确认green", "开启green 确认green 关闭green 确认blue 排水green"},
		{"恢复失败", "确认green 确认blue", "开启green 确认green 关闭green 确认blue"},
		{"关闭失败", "确认green 关闭green", "开启green 确认green 关闭green"},
		{"排水失败", "排水blue", "开启green 确认green 排水blue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := &fakeTraffic{failures: tc.failures}
			if tc.name == "中断" {
				f.cancel = cancel
			}
			err := switchTraffic(ctx, f, slot{Color: "blue"}, slot{Color: "green"})
			if (err == nil) != (tc.name == "成功") || strings.Join(f.steps, " ") != tc.steps {
				t.Fatalf("实际步骤 %v，错误 %v", f.steps, err)
			}
		})
	}
}

func TestPollRetriesUntilConfirmed(t *testing.T) {
	attempts := 0
	err := poll(t.Context(), time.Second, time.Millisecond, func(context.Context) error {
		attempts++
		if attempts < 3 {
			return errors.New("读取状态失败")
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatal(attempts, err)
	}
	err = poll(t.Context(), 20*time.Millisecond, time.Millisecond, func(context.Context) error { return errors.New("读取状态失败") })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestComposeOverrides(t *testing.T) {
	cfg := deployment{deployConfig: deployConfig{Env: "production", Version: "2026-12-17-14-05-31", AppName: "app", Registry: "example.net/test", FileVars: map[string]string{"APP_CONFIG_FILE": "config.production.yaml"}}}
	env := cfg.composeEnv([]string{"APP_ENV=test", "app_image=wrong", "APP_CONFIG_FILE=config.test.yaml", "APP_VERSION=latest", "PATH=ok", "COMPOSE_REMOVE_ORPHANS=1"})
	for _, want := range []string{"APP_ENV=production", "APP_CONFIG_FILE=config.production.yaml", "APP_IMAGE=example.net/test/app:2026-12-17-14-05-31", "APP_VERSION=2026-12-17-14-05-31", "PATH=ok"} {
		found := 0
		key, _, _ := strings.Cut(want, "=")
		for _, line := range env {
			if strings.HasPrefix(strings.ToUpper(line), key+"=") {
				found++
				if line != want {
					t.Errorf("冲突值 %s", line)
				}
			}
		}
		if found != 1 {
			t.Errorf("%s 出现 %d 次", want, found)
		}
	}
}

// 仅渲染 Compose 配置，无需 Docker 守护进程，不接触现有容器。
func TestComposeRender(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("未安装 Docker")
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("未安装 Compose")
	}
	initProjectRoot()
	for _, k := range []string{"APP_ENV", "APP_IMAGE", "APP_NAME", "APP_VERSION", "APP_CONFIG_FILE", "COMPOSE_PROJECT_NAME", "RELEASE_PRIORITY"} {
		t.Setenv(k, "conflict")
	}
	for _, env := range []string{"local", "test", "production"} {
		cfg := newDeployment(env, map[string]string{"version": "2026-12-17-14-05-32"})
		cfg.Priority = 120
		grace := "APP_STOP_GRACE_SECONDS=20"
		if env == "production" {
			grace = "APP_STOP_GRACE_SECONDS=35"
		}
		if !slices.Contains(cfg.composeEnv(nil), grace) {
			t.Errorf("%s 退出超时错误", env)
		}
		for _, color := range []string{"blue", "green"} {
			t.Run(fmt.Sprintf("%s/%s", env, color), func(t *testing.T) {
				if err := cfg.validateCompose(t.Context(), color); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestGatewayComposeRender(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("未安装 Docker")
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("未安装 Compose")
	}
	initProjectRoot()
	for _, env := range []string{"local", "test", "production"} {
		t.Run(env, func(t *testing.T) {
			cfg := newDeployment(env, map[string]string{"version": "2026-12-17-14-05-30"})
			var baseline map[string]string
			for _, enabled := range []bool{false, true} {
				cfg.DashboardEnabled = enabled
				raw, err := cfg.output(t.Context(), cfg.gatewayArgs("config", "--format", "json")...)
				if err != nil {
					t.Fatal(err)
				}
				var model struct {
					Services map[string]struct {
						Environment map[string]string
						Command     []string
						Ports       []struct {
							Target    int
							Published string
						}
					}
				}
				if err := json.Unmarshal([]byte(raw), &model); err != nil {
					t.Fatal(err)
				}
				svc := model.Services["traefik"]
				if len(svc.Command) != 0 || svc.Environment["TRAEFIK_PING"] != "true" ||
					svc.Environment["TRAEFIK_PROVIDERS_DOCKER_NETWORK"] != cfg.AppName+"-network" ||
					svc.Environment["TRAEFIK_ENTRYPOINTS_WEB_ADDRESS"] != ":"+cfg.GatewayContainerPort {
					t.Fatalf("网关基础参数丢失 %+v", svc)
				}
				if !enabled {
					baseline = svc.Environment
					if len(svc.Ports) != 1 || svc.Environment["TRAEFIK_API"] != "false" || svc.Environment["TRAEFIK_API_DASHBOARD"] != "false" {
						t.Fatalf("未启用 Dashboard 时仍暴露接口 %+v", svc)
					}
					continue
				}
				for key, value := range baseline {
					if key == "TRAEFIK_API" || key == "TRAEFIK_API_DASHBOARD" {
						value = "true"
					}
					if svc.Environment[key] != value {
						t.Errorf("Dashboard 覆盖导致 %s 改变", key)
					}
				}
				if len(svc.Ports) != 2 || svc.Environment["TRAEFIK_ENTRYPOINTS_TRAEFIK_ADDRESS"] != ":8080" {
					t.Fatalf("Dashboard 差异参数缺失 %+v", svc)
				}
			}
		})
	}
}

func TestDrainProbeFailureKeepsContainer(t *testing.T) {
	// Docker 命令不可用时，应在排水阶段超时，禁止继续执行移除。
	t.Setenv("PATH", t.TempDir())
	cfg := deployment{deployConfig: deployConfig{AppName: "test-drain", DrainTimeout: 20 * time.Millisecond}}
	err := cfg.retire(t.Context(), slot{Color: "blue", Port: "7001"})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "保留容器") {
		t.Fatal(err)
	}
}

func TestVersionMustBePinned(t *testing.T) {
	for _, version := range []string{"", "latest", "bad:version", "2026-12-17-14-05-31\nAPP_ENV=test"} {
		t.Run(version, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("错误地接受了版本 %q", version)
				}
			}()
			getVersion(map[string]string{"version": version}, "production")
		})
	}
}
