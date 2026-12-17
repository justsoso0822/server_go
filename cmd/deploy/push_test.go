package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

type pushDocker struct {
	images map[string]string
	fail   map[string]error
	calls  []string
}

func (d *pushDocker) write(ctx context.Context, call dockerCall) error {
	args := call.args
	line := strings.Join(args, " ")
	d.calls = append(d.calls, line)
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.fail[line]
}

func (d *pushDocker) read(ctx context.Context, call dockerCall) (string, error) {
	args := call.args
	if err := d.write(ctx, call); err != nil {
		return "", err
	}
	return d.images[args[len(args)-1]], nil
}

func TestPushImage(t *testing.T) {
	const source = "example.invalid/local/demo:2026-12-17-14-05-31"
	const target = "example.invalid/test/demo:2026-12-17-14-05-31"
	targetDeployment := func(docker *pushDocker) deployment {
		return deployment{
			runtimeContext: runtimeContext{executor: docker},
			Options:        executionOptions{Version: "2026-12-17-14-05-31"},
			deployConfig:   deployConfig{Env: "test", App: appConfig{Name: "demo"}, Image: imageConfig{Registry: "example.invalid/test"}},
		}
	}
	id := "sha256:" + strings.Repeat("a", 64)
	lookup := func(ref string) string { return "image ls --quiet --no-trunc " + ref }
	writes := []string{"tag " + id + " " + target, "push " + target}
	fault := errors.New("模拟 Docker 失败")
	for _, tc := range []struct {
		name    string
		source  string
		images  map[string]string
		fail    map[string]error
		want    []string
		errText string
	}{
		{"本地已验证镜像优先于目标旧标签", source, map[string]string{source: id, target: "sha256:" + strings.Repeat("b", 64)}, nil, append([]string{lookup(source)}, writes...), ""},
		{"本地源缺失兼容目标环境构建", source, map[string]string{target: id}, nil, append([]string{lookup(source), lookup(target)}, writes...), ""},
		{"相同仓库只查询一次", target, map[string]string{target: id}, nil, append([]string{lookup(target)}, writes...), ""},
		{"两个镜像均不存在", source, nil, nil, []string{lookup(source), lookup(target)}, "未找到版本 2026-12-17-14-05-31 的本地镜像"},
		{"相同仓库镜像不存在", target, nil, nil, []string{lookup(target)}, "未找到版本 2026-12-17-14-05-31 的本地镜像"},
		{"Docker故障禁止回退旧目标", source, map[string]string{target: id}, map[string]error{lookup(source): fault}, []string{lookup(source)}, "查询本地镜像"},
		{"目标镜像查询失败", source, nil, map[string]error{lookup(target): fault}, []string{lookup(source), lookup(target)}, "查询本地镜像"},
		{"短ID拒绝写操作", source, map[string]string{source: "abcdef123456"}, nil, []string{lookup(source)}, "异常 ID"},
		{"非十六进制ID拒绝写操作", source, map[string]string{source: "sha256:" + strings.Repeat("z", 64)}, nil, []string{lookup(source)}, "异常 ID"},
		{"多个ID拒绝写操作", source, map[string]string{source: id + "\n" + id}, nil, []string{lookup(source)}, "异常 ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &pushDocker{images: tc.images, fail: tc.fail}
			cfg := targetDeployment(docker)
			err := cfg.pushImage(t.Context(), tc.source)
			if (err == nil) != (tc.errText == "") || (err != nil && !strings.Contains(err.Error(), tc.errText)) {
				t.Fatalf("推送错误 %v，期望 %q", err, tc.errText)
			}
			if !slices.Equal(docker.calls, tc.want) {
				t.Fatalf("命令序列 %q，期望 %q", docker.calls, tc.want)
			}
		})
	}
	for i, step := range writes {
		t.Run("写操作失败立即停止/"+step, func(t *testing.T) {
			docker := &pushDocker{images: map[string]string{source: id}, fail: map[string]error{step: fault}}
			cfg := targetDeployment(docker)
			if err := cfg.pushImage(t.Context(), source); !errors.Is(err, fault) {
				t.Fatalf("错误未保留 %v", err)
			}
			want := append([]string{lookup(source)}, writes[:i+1]...)
			if !slices.Equal(docker.calls, want) {
				t.Fatalf("失败后仍执行后续操作 %q", docker.calls)
			}
		})
	}
	t.Run("中断后禁止写操作", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		docker := &pushDocker{images: map[string]string{source: id}}
		cfg := deployment{runtimeContext: runtimeContext{executor: docker}}
		if err := cfg.pushImage(ctx, source); !errors.Is(err, context.Canceled) {
			t.Fatalf("中断错误 %v", err)
		}
		if !slices.Equal(docker.calls, []string{lookup(source)}) {
			t.Fatalf("中断后执行写操作 %q", docker.calls)
		}
	})
}
