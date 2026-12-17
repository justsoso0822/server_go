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
			cfg, err := rt.loadDeployConfig(env)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DrainTimeout != time.Duration(tc.drain)*time.Second || cfg.StopGraceSeconds != tc.grace {
				t.Fatalf("排水 %v，停止宽限期 %d", cfg.DrainTimeout, cfg.StopGraceSeconds)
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
	if cfg.GoProxy != "https://proxy.invalid" || cfg.GoSumDB != "sum.example.invalid" || cfg.GoPrivate != defaultGoPrivate || cfg.Registry != "example.invalid/team" {
		t.Fatal("构建配置优先级或仓库归一化错误")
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
