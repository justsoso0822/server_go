//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"app/tools/sign"
)

type trafficStats struct {
	next        atomic.Int64
	blue, green atomic.Int64
	mu          sync.Mutex
	failures    int
	firstError  error
	latency     []time.Duration
}

func signedURL(base, path string, id int64) string {
	payload := "id=" + strconv.FormatInt(id, 10)
	return base + "/simulation/" + path + "?" + payload + "&sign=" + sign.SHA256Hex(payload, "fixture-key")
}

func (s *trafficStats) send(client *http.Client, base string, id int64) error {
	method, path := "GET", "read"
	if id%4 == 0 {
		method, path = "POST", "write"
	}
	req, err := http.NewRequest(method, signedURL(base, path, id), nil)
	if err != nil {
		return err
	}
	// 混合新连接和复用连接。请求不重试，保留切流时的原始错误。
	req.Close = id%13 == 0
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return err
	}
	var result struct {
		ID, Player     int64
		Color, Version string
	}
	if resp.StatusCode != 200 || json.Unmarshal(data, &result) != nil || result.ID != id || result.Player != 1+(id/4)%4 {
		return fmt.Errorf("请求 %d HTTP %d 响应 %q", id, resp.StatusCode, data)
	}
	switch result.Color + "/" + result.Version {
	case "blue/2026-12-17-14-05-31":
		s.blue.Add(1)
	case "green/2026-12-17-14-05-32":
		s.green.Add(1)
	default:
		return fmt.Errorf("不符合预期的实例 %+v", result)
	}
	return nil
}

func (s *trafficStats) start(client *http.Client, base string, workers int) func() {
	stop := make(chan struct{})
	var group sync.WaitGroup
	for i := 0; i < workers; i++ {
		group.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				id := s.next.Add(1)
				started := time.Now()
				err := s.send(client, base, id)
				elapsed := time.Since(started)
				s.mu.Lock()
				if err != nil {
					s.failures++
					if s.firstError == nil {
						s.firstError = err
					}
				}
				s.latency = append(s.latency, elapsed)
				s.mu.Unlock()
				time.Sleep(time.Duration(24+(id+int64(i)*7)%35) * time.Millisecond)
			}
		})
	}
	return sync.OnceFunc(func() { close(stop); group.Wait() })
}

func (s *trafficStats) verify(t *testing.T, cfg deployment, elapsed time.Duration) {
	t.Helper()
	n := s.next.Load()
	if n == 0 {
		t.Fatal("没有产生业务请求")
	}
	slices.Sort(s.latency)
	percentile := func(p int) time.Duration { return s.latency[(len(s.latency)-1)*p/100].Round(time.Microsecond) }
	t.Logf("请求 %d，蓝 %d，绿 %d，失败 %d，%.1f 请求/秒，P50 %s，P95 %s，P99 %s，最大 %s", n, s.blue.Load(), s.green.Load(), s.failures, float64(n)/elapsed.Seconds(), percentile(50), percentile(95), percentile(99), s.latency[len(s.latency)-1])
	if s.failures != 0 || s.blue.Load()+s.green.Load() != n || min(s.blue.Load(), s.green.Load()) < 10 {
		t.Errorf("业务请求异常，首个错误 %v", s.firstError)
	}
	// Redis 所有请求各出现一次，MySQL 主键覆盖 4、8、12 等全部写请求。
	values := strings.Fields(dockerTest(t, "exec", cfg.App.Name+"-cache", "redis-cli", "--raw", "HVALS", "seen"))
	if int64(len(values)) != n || slices.ContainsFunc(values, func(v string) bool { return v != "1" }) {
		t.Errorf("Redis 请求去重校验失败，唯一 ID %d，期望 %d", len(values), n)
	}
	sql := fmt.Sprintf("SELECT COUNT(*),SUM(id<4 OR id>%d OR MOD(id,4)<>0 OR player<>1+MOD(id DIV 4,4)) FROM receipts", n)
	result := dockerTest(t, "exec", cfg.App.Name+"-db", "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -N -B traffic -e "$1"`, "query", sql)
	if result != fmt.Sprintf("%d\t0", n/4) {
		t.Errorf("MySQL 实际结果 %q，期望 %d 笔写入且无错误记录", result, n/4)
	}
	t.Logf("Redis 唯一请求 %d，MySQL 写入及异常记录 %s", len(values), result)
}

func waitTraffic(t *testing.T, counter *atomic.Int64, minimum int64) {
	t.Helper()
	if err := poll(t.Context(), 8*time.Second, 20*time.Millisecond, func(context.Context) error {
		if counter.Load() < minimum {
			return fmt.Errorf("只收到 %d/%d 个成功响应", counter.Load(), minimum)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestLiveDeployment(t *testing.T) {
	workers := 24
	if raw := os.Getenv("HC_DEPLOY_TEST_CLIENTS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 128 {
			t.Fatal("并发客户端须在 1 至 128 之间")
		}
		workers = n
	}
	cfg := fixtureDeployment(t)
	ctx := t.Context()
	base := "http://127.0.0.1:" + cfg.Gateway.PublishedPort
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}, Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	gatewayID := func() string {
		return dockerTest(t, "inspect", "--format", "{{.Id}} {{.State.StartedAt}}", gatewayContainerName(cfg.App.Name))
	}
	initial := gatewayID()
	release := func(version string) {
		t.Helper()
		cfg.Options.Version = version
		if err := cfg.release(ctx); err != nil {
			t.Fatal(err)
		}
		if gatewayID() != initial {
			t.Fatal("网关被重建或重启")
		}
	}
	release("2026-12-17-14-05-31")
	if err := cfg.run(ctx, []string{"status"}); err != nil {
		t.Fatal(err)
	}
	resp, err := client.Get(base + "/health/detail")
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Color          string `json:"color"`
		ActiveRequests *int64 `json:"activeRequests"`
	}
	detailErr := json.NewDecoder(resp.Body).Decode(&detail)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || detailErr != nil || detail.Color != "blue" || detail.ActiveRequests == nil {
		t.Fatalf("网关健康详情响应异常 HTTP %d，详情 %+v，解析错误 %v", resp.StatusCode, detail, detailErr)
	}

	t.Logf("隔离项目 %s，并发客户端 %d，读写比例 3:1", cfg.App.Name, workers)
	var stats trafficStats
	start := time.Now()
	finish := stats.start(client, base, workers)
	defer finish()
	waitTraffic(t, &stats.blue, int64(workers))
	// 先验证失败的部署不会误删原有实例。
	cfg.Options.Version = "missing"
	if err := cfg.release(ctx); err == nil || !strings.Contains(err.Error(), "启动 green 失败") {
		t.Fatalf("缺失镜像时得到 %v", err)
	}
	waitTraffic(t, &stats.blue, stats.blue.Load()+int64(workers))
	// 通过已刷新的响应头确认慢请求真正到达蓝色容器。
	holdClient := &http.Client{Transport: client.Transport, Timeout: 60 * time.Second}
	hold, err := holdClient.Get(signedURL(base, "hold", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Body.Close()
	if hold.StatusCode != 200 || hold.Header.Get("X-Slot") != "blue" {
		t.Fatal("慢请求没有在蓝色实例挂起")
	}
	cfg.Options.ForceGatewayReplacement = true
	release("2026-12-17-14-05-32")
	body, err := io.ReadAll(hold.Body)
	if err != nil || string(body) != "completed" {
		t.Fatalf("旧实例的在途响应被截断 %q %v", body, err)
	}
	waitTraffic(t, &stats.green, int64(workers))
	release("2026-12-17-14-05-31")
	waitTraffic(t, &stats.blue, stats.blue.Load()+int64(workers))

	// 等新版已接到业务请求再取消；确认此时已经触发真实回切。
	cfg.Options.Version = "2026-12-17-14-05-32"
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	before := stats.green.Load()
	observed := make(chan bool, 1)
	go func() {
		err := poll(cancelCtx, 35*time.Second, 10*time.Millisecond, func(context.Context) error {
			if stats.green.Load() <= before {
				return errors.New("等待新版收到请求")
			}
			return nil
		})
		observed <- err == nil
		cancel()
	}()
	err = cfg.release(cancelCtx)
	cancel()
	if !<-observed || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "已撤回新实例") {
		t.Fatalf("未按预期回滚 %v", err)
	}
	waitTraffic(t, &stats.blue, stats.blue.Load()+int64(workers))
	finish()
	stats.verify(t, cfg, time.Since(start))
	slots, err := cfg.runningSlots(ctx)
	if err != nil || len(slots) != 1 || slots[0].Color != "blue" || slots[0].Version != "2026-12-17-14-05-31" || gatewayID() != initial {
		t.Fatalf("回滚后容器不符 %+v %v", slots, err)
	}
	// 预期不可用的故障测试与无损切流统计分开，避免将主动制造的 503 当作业务失败。
	for i, suffix := range []string{"cache", "db"} {
		t.Run("依赖故障恢复-"+suffix, func(t *testing.T) {
			name := cfg.App.Name + "-" + suffix
			dockerTest(t, "pause", name)
			paused := true
			defer func() {
				if paused {
					dockerTest(t, "unpause", name)
				}
			}()
			if err := poll(t.Context(), 24*time.Second, 500*time.Millisecond, func(ctx context.Context) error {
				out, _ := exec.CommandContext(ctx, "docker", "exec", cfg.App.Name+"-blue", "wget", "-S", "-O-", "-T", "2", "http://127.0.0.1:7001/health/ready").CombinedOutput()
				if !strings.Contains(string(out), "HTTP/1.1 503") {
					return fmt.Errorf("未收到 503，实际 %s", out)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			// 容器探针失败后，等待 Docker 和 Traefik 完成摘流，单独检查用户实际访问的网关。
			if err := poll(t.Context(), 18*time.Second, 400*time.Millisecond, func(ctx context.Context) error {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
				if err != nil {
					return err
				}
				resp, err := client.Do(req)
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					return fmt.Errorf("网关状态 %d", resp.StatusCode)
				}
				t.Logf("%s 故障后网关 /health 返回 %d", suffix, resp.StatusCode)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			dockerTest(t, "unpause", name)
			paused = false
			if err := cfg.confirmGatewayRoute(t.Context(), slots[0]); err != nil {
				t.Fatal(err)
			}
			if err := cfg.checkKeeper(t.Context(), slots[0]); err != nil {
				t.Fatal(err)
			}
			// 恢复后再从网关发一批独立请求，确认业务读写都能返回。
			var recovered trafficStats
			first := (stats.next.Load()/4+1)*4 + int64(i)*8
			for id := first; id < first+8; id++ {
				if err := recovered.send(client, base, id); err != nil {
					t.Fatalf("依赖恢复后业务请求失败 %v", err)
				}
			}
			if recovered.blue.Load() != 8 {
				t.Fatal("依赖恢复后路由异常")
			}
		})
	}

	// 用不带路由标签的临时绿槽位模拟上次部署中断，旧蓝槽位必须始终可用。
	for _, state := range []string{"created", "paused", "restarting"} {
		t.Run("异常容器恢复-"+state, func(t *testing.T) {
			name := cfg.App.Name + "-green"
			args := []string{"create", "--name", name, "--label", "com.docker.compose.project=" + cfg.App.Name,
				"--label", "com.docker.compose.service=green", "-e", "APP_COLOR=green", "-e", "APP_ENV=test",
				"-e", "APP_PORT=7001", "-e", "APP_CONFIG_FILE=config.test.yaml", "-e", "APP_VERSION=2026-12-17-14-05-32"}
			if state == "restarting" {
				args = append(args, "--restart=always", "--entrypoint", "sh", formatImageName(cfg.App.Name, cfg.Image.Registry, "2026-12-17-14-05-32"), "-c", "exit 1")
			} else {
				args = append(args, "--entrypoint", "sleep", formatImageName(cfg.App.Name, cfg.Image.Registry, "2026-12-17-14-05-32"), "300")
			}
			id := dockerTest(t, args...)
			defer func() {
				if t.Failed() {
					dockerTest(t, "rm", "-f", "-v", id)
				}
			}()
			if state != "created" {
				dockerTest(t, "start", id)
			}
			if state == "paused" {
				dockerTest(t, "pause", id)
			}
			// 刚进入重启循环时会频繁短暂变为 running。等到退避间隔足以覆盖两次清理检查。
			if err := poll(t.Context(), 45*time.Second, 300*time.Millisecond, func(ctx context.Context) error {
				got := dockerTest(t, "inspect", "--format", "{{.State.Status}} {{.RestartCount}}", id)
				var status string
				var restarts int
				if _, err := fmt.Sscan(got, &status, &restarts); err != nil {
					return err
				}
				if status != state || (state == "restarting" && restarts < 8) {
					return fmt.Errorf("状态 %s，已重启 %d 次", status, restarts)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := cfg.run(t.Context(), []string{"cleanup", "test", "keep=blue"}); err == nil || !strings.Contains(err.Error(), "discard=green") {
				t.Fatalf("缺少二次确认 %v", err)
			}
			if err := cfg.run(t.Context(), []string{"cleanup", "test", "keep=blue", "discard=green"}); err != nil {
				t.Fatal(err)
			}
			if dockerTest(t, "ps", "-a", "--filter", "id="+id, "--format", "{{.ID}}") != "" || gatewayID() != initial {
				t.Fatal("恢复结果错误")
			}
			if err := cfg.checkKeeper(t.Context(), slots[0]); err != nil {
				t.Fatal(err)
			}
		})
	}
}
