package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDrainAndStopDefaults(t *testing.T) {
	t.Setenv("DEPLOY_DRAIN_TIMEOUT_SECONDS", "")
	for _, tc := range []struct {
		env, value   string
		drain, grace int
	}{
		{"local", "", 15, 20}, {"test", "", 15, 20}, {"production", "", 30, 35},
		{"production", "7", 7, 35}, {"production", "42", 42, 47}, {"test", "22", 22, 27},
	} {
		t.Run(tc.env+"/"+tc.value, func(t *testing.T) {
			rt := newRuntime(t.TempDir())
			env, ok := findEnvironment(tc.env)
			if !ok {
				t.Fatal(tc.env)
			}
			content := fmt.Sprintf("APP_ENV=%s\nAPP_CONFIG_FILE=config.%s.yaml\nIMAGE_SOURCE=remote\nIMAGE_REGISTRY=example.invalid/test\n", tc.env, tc.env)
			if tc.value != "" {
				content += "DEPLOY_DRAIN_TIMEOUT_SECONDS=" + tc.value + "\n"
			}
			if err := os.WriteFile(rt.projectPath(".env."+tc.env), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := rt.loadDeployConfig(env, false)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Release.DrainTimeout != time.Duration(tc.drain)*time.Second || cfg.Release.StopGraceSeconds != tc.grace {
				t.Fatalf("排水 %v，停止宽限期 %d", cfg.Release.DrainTimeout, cfg.Release.StopGraceSeconds)
			}
		})
	}
}

func TestBuildConfigPriority(t *testing.T) {
	rt := newRuntime(t.TempDir())
	t.Setenv("GOPROXY", "direct")
	t.Setenv("GOSUMDB", "sum.example.invalid")
	t.Setenv("GOPRIVATE", "")
	content := "IMAGE_REGISTRY=https://example.invalid/team/\nGOPROXY=https://proxy.invalid\nGOSUMDB=\n"
	if err := os.WriteFile(rt.projectPath(".env.local"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := rt.loadBuildConfig(localEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Build.GoProxy != "https://proxy.invalid" || cfg.Build.GoSumDB != "sum.example.invalid" || cfg.Build.GoPrivate != defaultGoPrivate || cfg.Image.Registry != "example.invalid/team" {
		t.Fatal("构建配置优先级或仓库归一化错误")
	}
}

func TestEnvBOMAndInlineComments(t *testing.T) {
	rt := newRuntime(t.TempDir())
	content := "\uFEFFIMAGE_REGISTRY=\"https://example.invalid/team\" # 仓库\r\nAPP_NAME='demo-app' # 项目名\nEXTRA=\"a # b\" # 尾注\n"
	if err := os.WriteFile(rt.projectPath(".env.local"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := rt.loadImageConfig(localEnvironment)
	if err != nil || cfg.Image.Registry != "example.invalid/team" || cfg.Image.RegistryScheme != "https" || cfg.App.Name != "demo-app" || cfg.FileVars["EXTRA"] != "a # b" {
		t.Fatalf("环境文件解析失败，%v", err)
	}
}

func TestDeploymentConfigValidation(t *testing.T) {
	for _, setting := range []string{"APP_NAME=Demo", "APP_NAME=demo/path", "APP_NAME=demo-", "APP_PORT=-1", "GATEWAY_PUBLISHED_PORT=65536", "GATEWAY_CONTAINER_PORT=0", "TRAEFIK_DASHBOARD_PORT=abc"} {
		t.Run(setting, func(t *testing.T) {
			rt := newRuntime(t.TempDir())
			content := cliEnv + "TRAEFIK_DASHBOARD_ENABLED=true\n" + setting + "\n"
			if err := os.WriteFile(rt.projectPath(".env.local"), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			key, _, _ := strings.Cut(setting, "=")
			if _, err := rt.loadDeployConfig(localEnvironment, false); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("无效配置未被正确拦截，%v", err)
			}
			if _, err := rt.loadImageConfig(localEnvironment); (err != nil) != (key == "APP_NAME") {
				t.Fatalf("镜像命令校验范围错误，%v", err)
			}
		})
	}
}

func TestRuntimeBoundaries(t *testing.T) {
	rt := newRuntime("")
	if _, err := rt.output(t.Context(), "ps"); err == nil || !strings.Contains(err.Error(), "工作目录") {
		t.Fatalf("空目录仍可运行 Docker，错误 %v", err)
	}
	if err := rt.run(t.Context(), []string{"build", "local"}); err == nil {
		t.Fatal("空目录仍可构建")
	}
	rt = newRuntime(t.TempDir())
	if err := os.WriteFile(rt.projectPath(".env.production"), []byte("APP_NAME=demo"), 0600); err != nil {
		t.Fatal(err)
	}
	if name, err := rt.getAppName(); err != nil || name != "demo" {
		t.Fatal("未跳过缺失的环境文件", name, err)
	}
	for _, args := range [][]string{nil, {"bad"}, {"status", "unknown"}, {"stop-local-db", "local"}, {"deploy", "production", "version=latest"}} {
		var usage *usageError
		if err := rt.run(t.Context(), args); !errors.As(err, &usage) {
			t.Fatalf("参数 %v 应返回用法错误，实际 %v", args, err)
		}
	}
}

func TestReleaseBuildOptions(t *testing.T) {
	for _, tc := range []struct {
		source          string
		rollback, build bool
	}{
		{"local", false, true}, {"local", true, false}, {"remote", false, false}, {"remote", true, false},
	} {
		t.Run(fmt.Sprintf("%s/rollback=%t", tc.source, tc.rollback), func(t *testing.T) {
			rt := newRuntime(t.TempDir())
			content := cliEnv + "IMAGE_SOURCE=" + tc.source + "\nDOCKERFILE=custom/Dockerfile\nGOPROXY=direct\n"
			if err := os.WriteFile(rt.projectPath(".env.local"), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := rt.loadDeployConfig(localEnvironment, tc.rollback)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Image.Source != tc.source || cfg.App.ConfigFile != "config.local.yaml" {
				t.Fatal("镜像来源或环境配置丢失")
			}
			if tc.build {
				if cfg.Build.Dockerfile != rt.projectPath("custom", "Dockerfile") || cfg.Build.GoProxy != "direct" {
					t.Fatal("本地部署未解析构建参数")
				}
			} else if cfg.Build != (buildConfig{}) {
				t.Fatal("远程发布或回滚不应加载构建参数")
			}
		})
	}
}

func TestInstanceConfigValidation(t *testing.T) {
	for _, tc := range []struct {
		setting         string
		status, cleanup bool // 该命令是否应拦截错误
	}{
		{"APP_ENV=test", true, true},
		{"APP_CONFIG_FILE=config.test.yaml", true, true},
		{"GATEWAY_PUBLISHED_PORT=0", true, true},
		{"GATEWAY_CONTAINER_PORT=0", true, false},
		{"TRAEFIK_DASHBOARD_ENABLED=bad", true, false},
		{"DEPLOY_CUTOVER_TIMEOUT_SECONDS=0", false, true},
		{"DEPLOY_CUTOVER_CONFIRMATIONS=0", false, true},
		{"DEPLOY_DRAIN_TIMEOUT_SECONDS=9223372037", false, true},
		{"DEPLOY_KEEP_IMAGES=0", false, false},
		{"DEPLOY_HEALTH_TIMEOUT_SECONDS=0", false, false},
		{"APP_PORT=bad", false, false},
		{"IMAGE_REGISTRY=bad host", false, false},
		{"IMAGE_SOURCE=bad", false, false},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			rt := newRuntime(t.TempDir())
			if err := os.WriteFile(rt.projectPath(".env.local"), []byte(cliEnv+tc.setting+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			key, _, _ := strings.Cut(tc.setting, "=")
			check := func(cmd string, err error, reject bool) {
				t.Helper()
				if (err != nil) != reject || (err != nil && !strings.Contains(err.Error(), key)) {
					t.Errorf("%s 应拦截=%t，实际 %v", cmd, reject, err)
				}
			}
			_, err := rt.loadGatewayConfig(localEnvironment)
			check("status", err, tc.status)
			_, err = rt.loadCleanupConfig(localEnvironment)
			check("cleanup", err, tc.cleanup)
			_, err = rt.loadDeployConfig(localEnvironment, false)
			check("deploy", err, true)
			_, err = rt.loadDeployConfig(localEnvironment, true)
			check("rollback", err, true)
		})
	}
}
