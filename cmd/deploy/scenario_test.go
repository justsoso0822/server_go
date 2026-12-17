package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// 仅替代 Docker CLI 和网关网络边界。所有发布决策、轮询、重试、回退均执行真实代码。
type scenario struct {
	t        *testing.T
	cfg      deployment
	slots    map[string]string
	active   string
	gateway  bool
	hash     string
	priority int
	events   []string
	faults   map[string]int
	replies  map[string]string
	routes   []string
}

func simulate(t *testing.T, run func(*scenario)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s := &scenario{t: t, slots: map[string]string{"blue": "2026-12-17-14-05-31"}, active: "blue", gateway: true,
			hash: strings.Repeat("a", 64), priority: 101, faults: map[string]int{}, replies: map[string]string{}}
		s.cfg = deployment{
			runtimeContext: newRuntime(t.TempDir()),
			Options:        executionOptions{Version: "2026-12-17-14-05-32"},
			deployConfig: deployConfig{
				Env: "test", EnvFile: ".env.test",
				App:     appConfig{Name: "demo", Port: "7001", ConfigFile: "config.test.yaml"},
				Image:   imageConfig{Source: "remote", Registry: "example.invalid"},
				Gateway: gatewayConfig{PublishedPort: "12345", ComposeFile: "traefik.yaml"},
				// 避免让超时与轮询定时器在同一虚拟时刻触发。
				Release: releaseConfig{HealthTimeout: 3200 * time.Millisecond, CutoverTimeout: 3200 * time.Millisecond, CutoverConfirmations: 3, DrainTimeout: 3200 * time.Millisecond},
			},
		}
		s.cfg.executor = s
		s.cfg.probeClient = &http.Client{Transport: s, Timeout: time.Second}
		if err := os.MkdirAll(s.cfg.projectPath("manifest", "config"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.cfg.projectPath("manifest", "config", "config.test.yaml"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		run(s)
	})
}

func (s *scenario) count(key string) int {
	n := 0
	for _, event := range s.events {
		if event == key {
			n++
		}
	}
	return n
}

func (s *scenario) record(key string) error {
	s.events = append(s.events, key)
	if s.faults[key+"#"+strconv.Itoa(s.count(key))] != 0 {
		return fmt.Errorf("模拟失败 %s", key)
	}
	if s.faults[key] != 0 {
		s.faults[key]--
		return fmt.Errorf("模拟失败 %s", key)
	}
	return nil
}

func (s *scenario) reply(key, value string) (string, error) {
	if err := s.record(key); err != nil {
		return "", err
	}
	if out, ok := s.replies[key+"#"+strconv.Itoa(s.count(key))]; ok {
		return out, nil
	}
	if out, ok := s.replies[key]; ok {
		return out, nil
	}
	return value, nil
}

func jsonValue(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (s *scenario) health(color string) string {
	return jsonValue(healthResponse{Status: "ok", Color: color, Version: s.slots[color], Environment: "test"})
}

func (s *scenario) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "127.0.0.1:12345" || req.URL.Path != "/health" {
		s.t.Fatalf("意外网关请求 %s", req.URL)
	}
	data, err := s.reply("route."+s.active, s.health(s.active))
	if err != nil {
		return nil, err
	}
	status := 200
	if len(s.routes) > 0 {
		data = s.routes[0]
		s.routes = s.routes[1:]
	}
	if data == "503" {
		status = 503
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data)), Header: make(http.Header), Request: req}, nil
}

func colorOf(name string) string { return strings.TrimPrefix(strings.TrimPrefix(name, "demo-"), "id-") }

func (s *scenario) composeColor(call dockerCall) string {
	s.t.Helper()
	for _, entry := range call.env {
		if color, ok := strings.CutPrefix(entry, "APP_COLOR="); ok && validColor(color) {
			return color
		}
	}
	s.t.Fatal("应用 Compose 命令缺少有效 APP_COLOR")
	return ""
}

func (s *scenario) slotColor(id string) string {
	s.t.Helper()
	color, ok := strings.CutPrefix(id, "id-")
	if !ok || !validColor(color) {
		s.t.Fatalf("容器操作必须绑定 ID，实际 %q", id)
	}
	return color
}

func (s *scenario) read(ctx context.Context, call dockerCall) (string, error) {
	a := call.args
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	last := a[len(a)-1]
	switch a[0] {
	case "ps":
		if slices.Contains(a, "--no-trunc") {
			return s.reply("state", "demo-blue id-blue running\ndemo-green id-green running")
		}
		names := []string{}
		if s.gateway {
			names = append(names, "demo-gateway")
		}
		for color := range s.slots {
			names = append(names, "demo-"+color)
		}
		return s.reply("list", strings.Join(names, "\n"))
	case "inspect":
		c := colorOf(last)
		if slices.Contains(a, "{{.State.Health.Status}}") {
			return s.reply("status."+s.slotColor(last), "healthy")
		}
		state := map[string]any{"Running": true}
		labels := map[string]string{"com.docker.compose.project": "demo", "com.docker.compose.service": c}
		if c == "gateway" {
			if s.count("gateway.up") > 0 {
				if err := s.record("inspect-after-up.gateway"); err != nil {
					return "", err
				}
			}
			health := s.replies["status.gateway"]
			if health == "" {
				health = "healthy"
			}
			state["Health"] = map[string]string{"Status": health}
			labels["com.docker.compose.service"] = "traefik"
			labels["com.docker.compose.config-hash"] = s.hash
		} else {
			p := 100
			if c != s.active {
				p = 99
			}
			if s.count("up."+c) > 0 {
				p = s.priority
			}
			labels["traefik.http.routers.demo-"+c+".priority"] = strconv.Itoa(p)
		}
		env := []string{"APP_ENV=test", "APP_CONFIG_FILE=config.test.yaml", "APP_VERSION=" + s.slots[c], "APP_PORT=7001", "APP_COLOR=" + c}
		return s.reply("inspect."+c, jsonValue(map[string]any{
			"Id": "id-" + c, "Config": map[string]any{"Labels": labels, "Env": env}, "State": state,
		}))
	case "compose":
		if slices.Contains(a, "--hash") {
			return s.reply("hash", "traefik "+strings.Repeat("a", 64))
		}
		c := s.composeColor(call)
		svc := map[string]any{
			"container_name": "demo-" + c, "image": s.cfg.image(),
			"environment": map[string]string{"APP_NAME": "demo", "APP_ENV": "test", "APP_PORT": "7001", "APP_CONFIG_FILE": "config.test.yaml", "APP_VERSION": s.cfg.Options.Version, "APP_COLOR": c},
			"labels":      map[string]string{"traefik.http.routers.demo-" + c + ".priority": strconv.Itoa(s.priority)},
			"healthcheck": map[string]any{"test": []string{"CMD-SHELL", "test -f " + gateFile}},
			"volumes":     []any{map[string]any{"type": "bind", "source": "config.test.yaml", "target": "/app/manifest/config/config.test.yaml", "read_only": true}},
		}
		return s.reply("config."+c, jsonValue(map[string]any{"services": map[string]any{c: svc}}))
	case "exec":
		c := s.slotColor(a[1])
		if a[2] == "test" {
			return s.reply("marker."+c, "")
		}
		path := strings.TrimPrefix(last, "http://127.0.0.1:7001")
		switch path {
		case "/health/ready":
			return s.reply("ready."+c, "{}")
		case "/health/lb":
			return s.reply("lb."+c, "{}")
		case "/health":
			return s.reply("health."+c, s.health(c))
		case "/internal/control/reject-new-requests":
			if !slices.Contains(a, "--post-data=") {
				s.t.Fatal("控制操作必须使用 POST")
			}
			return s.reply("reject."+c, "{}")
		case "/health/detail":
			return s.reply("detail."+c, fmt.Sprintf(`{"color":"%s","rejecting":%t,"activeRequests":0}`, c, s.count("reject."+c) > 0))
		}
	case "images":
		return s.reply("images", "")
	}
	s.t.Fatalf("未预期的查询 %q", a)
	return "", nil
}

func (s *scenario) write(ctx context.Context, call dockerCall) error {
	a := call.args
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch a[0] {
	case "build":
		return s.record("build")
	case "rmi":
		return s.record("rmi." + extractImageTag(a[1]))
	case "compose":
		if a[len(a)-1] == "traefik" {
			if err := s.record("gateway.up"); err != nil {
				return err
			}
			s.hash = strings.Repeat("a", 64)
			s.gateway = true
			return nil
		}
		c := s.composeColor(call)
		switch {
		case slices.Contains(a, "pull"):
			return s.record("pull." + c)
		case slices.Contains(a, "up"):
			if !slices.Contains(a, "--force-recreate") || !slices.Contains(a, "never") {
				s.t.Fatal("必须重建预热实例，禁止隐式拉取")
			}
			if err := s.record("up." + c); err != nil {
				return err
			}
			if !slices.Contains(call.env, "APP_COLOR="+c) || !slices.Contains(call.env, "RELEASE_PRIORITY="+strconv.Itoa(s.priority)) {
				s.t.Fatal("启动参数与预检不一致")
			}
			delete(s.replies, "inspect."+c)
			s.slots[c] = s.cfg.Options.Version
			return nil
		}
	case "exec":
		c := s.slotColor(a[1])
		if a[2] == "touch" {
			if err := s.record("open." + c); err != nil {
				return err
			}
			s.active = c
			return nil
		}
		if a[2] == "rm" {
			if err := s.record("close." + c); err != nil {
				return err
			}
			s.active = oppositeColor(c)
			return nil
		}
	case "stop":
		return s.record("stop." + s.slotColor(a[1]))
	case "rm":
		if a[1] == "-f" {
			if err := s.record("force." + s.slotColor(a[2])); err != nil {
				return err
			}
			return s.remove(s.slotColor(a[2]))
		}
		return s.remove(s.slotColor(a[1]))
	}
	s.t.Fatalf("未预期的写操作 %q", a)
	return nil
}

func (s *scenario) remove(c string) error {
	if err := s.record("remove." + c); err != nil {
		return err
	}
	delete(s.slots, c)
	return nil
}

func (s *scenario) expect(err error, fragment, slots string) {
	s.t.Helper()
	if (fragment == "" && err != nil) || (fragment != "" && (err == nil || !strings.Contains(err.Error(), fragment))) {
		s.t.Fatalf("期望错误 %q，得到 %v，步骤 %v", fragment, err, s.events)
	}
	var names []string
	for _, c := range []string{"blue", "green"} {
		if _, ok := s.slots[c]; ok {
			names = append(names, c)
		}
	}
	if strings.Join(names, ",") != slots {
		s.t.Fatalf("期望保留 %s，实际 %v，步骤 %v", slots, names, s.events)
	}
}

func TestReleasePaths(t *testing.T) {
	for _, tc := range []struct {
		name, source    string
		first, rollback bool
	}{
		{"首次发布", "local", true, false}, {"现场构建", "local", false, false}, {"远程拉取", "remote", false, false},
		{"本地历史版本", "local", false, true}, {"远程回滚", "remote", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				t := s.t
				target := "green"
				if tc.first {
					s.gateway = false
					s.slots = map[string]string{}
					s.priority = 100
					target = "blue"
				}
				s.cfg.Options.Rollback = tc.rollback
				s.cfg.Image.Source = tc.source
				s.expect(s.cfg.release(s.t.Context()), "", target)
				if s.active != target || s.slots[target] != "2026-12-17-14-05-32" || (s.count("build") == 1) != (tc.source == "local" && !tc.rollback) || (s.count("pull."+target) == 1) != (tc.source == "remote") {
					t.Fatal(s.events)
				}
				if !tc.first {
					want := []string{"open.green", "route.green", "route.green", "route.green", "reject.blue", "detail.blue", "stop.blue", "remove.blue"}
					if len(s.events) < len(want) || !slices.Equal(s.events[len(s.events)-len(want):], want) {
						t.Fatal(s.events)
					}
				}
			})
		})
	}
}

func TestReleaseFaultMatrix(t *testing.T) {
	for _, tc := range []struct{ step, match, remain string }{
		{"list", "list", "blue"}, {"inspect.blue", "inspect.blue", "blue"}, {"hash", "hash", "blue"},
		{"inspect.gateway", "inspect.gateway", "blue"}, {"gateway.up", "gateway.up", "blue"},
		{"inspect-after-up.gateway", "inspect-after-up.gateway", "blue"}, {"config.green", "config.green", "blue"},
		{"pull.green", "pull.green", "blue"}, {"build", "build", "blue"}, {"up.green", "启动 green 失败", "blue"},
		{"ready.green", "ready.green", "blue"}, {"health.green", "health.green", "blue"},
		{"open.green", "已撤回", "blue"}, {"route.green", "已撤回", "blue"},
		{"close.green", "无法关闭", "blue,green"}, {"route.blue", "旧路由恢复未确认", "blue,green"},
		{"reject.green", "清理新实例失败", "blue,green"}, {"remove.green", "清理新实例失败", "blue,green"},
		{"reject.blue", "排水完成", "blue,green"}, {"detail.blue", "排水完成", "blue,green"},
		{"stop.blue", "stop.blue", "blue,green"}, {"remove.blue", "remove.blue", "blue,green"},
	} {
		t.Run(tc.step, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				t := s.t
				s.faults[tc.step] = -1
				switch tc.step {
				case "gateway.up", "inspect-after-up.gateway":
					s.gateway = false
				case "build":
					s.cfg.Image.Source = "local"
				case "close.green", "route.blue", "reject.green", "remove.green":
					s.faults["route.green"] = -1
				}
				s.expect(s.cfg.release(s.t.Context()), tc.match, tc.remain)
				if tc.remain == "blue" && (s.active != "blue" || s.count("stop.blue") > 0) {
					t.Fatal(s.events)
				}
				if s.count("remove.green") > 0 && s.count("open.green") > 0 && s.count("route.blue") < 3 {
					t.Fatal("未确认回切就删除目标")
				}
				if (tc.step == "reject.blue" || tc.step == "detail.blue") && s.count("stop.blue") > 0 {
					t.Fatal("探测失败时不能停机")
				}
			})
		})
	}
}

func TestRouteConfirmationResets(t *testing.T) {
	simulate(t, func(s *scenario) {
		t := s.t
		good := s.health("blue")
		s.routes = []string{good, good, "503", good, "{", good, "{}", good, `{"color":"blue","version":"bad"}`, good, `{"status":"ok","color":"blue","version":"2026-12-17-14-05-31","environment":"production"}`, good, strings.Replace(good, `"ok"`, `"unavailable"`, 1), good, good, good}
		s.cfg.Release.CutoverTimeout = 10 * time.Second
		n := len(s.routes)
		if err := s.cfg.confirmGatewayRoute(s.t.Context(), slot{Color: "blue", Version: "2026-12-17-14-05-31"}); err != nil || s.count("route.blue") != n {
			t.Fatalf("%v %v", err, s.events)
		}
	})
}

func TestCancelledBeforeRelease(t *testing.T) {
	simulate(t, func(s *scenario) {
		t := s.t
		ctx, cancel := context.WithCancel(s.t.Context())
		cancel()
		if err := s.cfg.release(ctx); !errors.Is(err, context.Canceled) || len(s.events) > 0 {
			t.Fatal(err, s.events)
		}
	})
}
