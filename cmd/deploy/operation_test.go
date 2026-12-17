package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestGatewayAction(t *testing.T) {
	for _, tc := range []struct {
		state gatewayState
		force bool
		want  []string
		fail  bool
	}{
		{gatewayState{}, false, []string{"up", "-d", "--no-recreate", "traefik"}, false},
		{gatewayState{true, false, "same"}, false, []string{"start", "traefik"}, false},
		{gatewayState{true, true, "same"}, false, nil, false},
		{gatewayState{true, true, "same"}, true, nil, false},
		{gatewayState{true, true, "different"}, false, nil, true},
		{gatewayState{true, false, "different"}, false, nil, true},
		{gatewayState{true, true, ""}, false, nil, true},
		{gatewayState{true, true, "different"}, true, []string{"up", "-d", "--force-recreate", "traefik"}, false},
	} {
		got, err := tc.state.action("same", tc.force)
		if (err != nil) != tc.fail || !slices.Equal(got, tc.want) {
			t.Errorf("%+v 得到 %v %v", tc, got, err)
		}
	}
}

func TestParseOptions(t *testing.T) {
	for _, args := range [][]string{
		{}, {"bad", "local"}, {"start-local-db", "test"}, {"stop-local-db", "local"}, {"deploy", "bad"}, {"build", "local", "version", "2026-12-17-14-05-31"}, {"deploy", "local", "version="}, {"deploy", "local", "unknown=x"},
		{"deploy", "test", "version=2026-12-17-14-05-31", "version=2026-12-17-14-05-32"}, {"push", "test", "-f"}, {"rollback", "test", "force=true"},
		{"build", "local", "version=v1.0.0!!"}, {"deploy", "test", "-f", "-f"}, {"cleanup", "test"},
		{"cleanup", "test", "keep=blue", "discard=blue"}, {"cleanup", "local", "keep=blue", "discard=all"}, {"cleanup", "test", "keep=red"}, {"cleanup", "test", "keep=blue", "-f"}, {"deploy", "local", "offline=true"},
	} {
		if _, _, err := parseOptions(args); err == nil {
			t.Errorf("不应接受 %v", args)
		}
	}
	for _, args := range [][]string{{"status"}, {"cleanup", "test", "keep=blue", "discard=green"}, {"deploy", "production", "version=2026-12-17-14-05-30", "-f"}, {"cleanup", "local", "keep=green", "offline=true"}} {
		if _, _, err := parseOptions(args); err != nil {
			t.Errorf("应接受 %v: %v", args, err)
		}
	}
}

func TestContainerStatus(t *testing.T) {
	for raw, want := range map[string]string{
		"": "absent", "app-blue id exited": "exited", "app-blue id restarting": "restarting",
		"app-blue id running": "running", "app-blue other exited": "replaced",
		"app-green other running\napp-blue id dead": "dead", "invalid": "unknown",
	} {
		if got := containerStatus(raw, "app-blue", "id"); got != want {
			t.Errorf("%q 状态为 %s，期望 %s", raw, got, want)
		}
	}
}

func TestSelectKeep(t *testing.T) {
	slots := []slot{{Color: "green"}, {Color: "blue"}}
	for _, color := range []string{"blue", "green"} {
		keep, remove, err := selectKeep(slots, color)
		if err != nil || keep.Color != color || remove.Color == color {
			t.Fatal(keep, remove, err)
		}
	}
	if _, _, err := selectKeep(slots[:1], "green"); err == nil {
		t.Fatal("不允许清理唯一实例")
	}
}

func TestWriteProgress(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"build", "--build-arg", "GOPROXY=private"}, "docker build"},
		{[]string{"push", "private/app:version"}, "docker push"},
		{[]string{"compose", "-f", "private.yaml", "--env-file", ".env.test", "up", "-d"}, "docker compose up"},
		{[]string{"compose", "--env-file", "private", "pull"}, "docker compose pull"},
		{[]string{"exec", "id", "touch", gateFile}, "docker exec"},
	} {
		if got := dockerWriteName(tc.args); got != tc.want {
			t.Errorf("告警操作名 %q，期望 %q", got, tc.want)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		var log strings.Builder
		done := make(chan error)
		result := make(chan error, 1)
		go func() { result <- waitForWrite(done, &log, "docker push") }()
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if log.Len() != 0 {
			t.Fatal("提前告警", log.String())
		}
		time.Sleep(62 * time.Second)
		synctest.Wait()
		if strings.Count(log.String(), "docker push") != 2 || !strings.Contains(log.String(), "1m0s") || !strings.Contains(log.String(), "2m0s") {
			t.Fatal("未按分钟报告累计等待时间", log.String())
		}
		want := errors.New("写操作失败")
		done <- want
		if err := <-result; err != want {
			t.Fatal("未返回写操作原始错误", err)
		}
	})
}

func TestInterruptedOperationWaitsForWriter(t *testing.T) {
	// 子进程模拟 Docker 插件，父进程取消时写操作仍需完成。
	if dir := os.Getenv("HC_DEPLOY_TEST_WRITER"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "started"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := poll(t.Context(), 10*time.Second, 10*time.Millisecond, func(context.Context) error {
			_, err := os.Stat(filepath.Join(dir, "finish"))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	rt := newRuntime(dir)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestInterruptedOperationWaitsForWriter$")
	cmd.Env = append(os.Environ(), "HC_DEPLOY_TEST_WRITER="+dir)
	result := make(chan error, 1)
	go func() {
		result <- rt.withLock(ctx, "local", func(ctx context.Context) error { return runWrite(ctx, cmd) })
	}()
	if err := poll(t.Context(), 5*time.Second, 10*time.Millisecond, func(context.Context) error {
		_, err := os.Stat(filepath.Join(dir, "started"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := runWrite(ctx, exec.Command(bin)); !errors.Is(err, context.Canceled) {
		t.Fatal("中断后不应启动新操作")
	}
	path := filepath.Join(dir, ".deploy.local.lock")
	if f, err := lockDeployment(path); err == nil {
		f.Close()
		t.Fatal("写操作未结束就释放了锁")
	}
	if err := os.WriteFile(filepath.Join(dir, "finish"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	f, err := lockDeployment(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}
