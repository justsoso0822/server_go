package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDualSlotInterruption(t *testing.T) {
	for _, tc := range []struct{ name, match, slots string }{
		{"绿色接流", "", "blue"},
		{"未知颜色", "cleanup", "blue,green"},
		{"路由不稳定", "cleanup", "blue,green"},
		{"读取残留状态失败", "detail.green", "blue,green"},
		{"旧版路由不明确", "旧版双实例", "blue,green"},
		{"预热标记仍在", "保留两者", "blue,green"},
		{"预热中断可重试", "", "green"},
		{"旧实例仍有请求", "排水完成", "blue,green"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.slots["green"] = "2026-12-17-14-05-30"
				switch tc.name {
				case "绿色接流":
					s.active = "green"
				case "未知颜色":
					s.replies["route.blue"] = `{"color":"red","version":"2026-12-17-14-05-31"}`
				case "路由不稳定":
					s.routes = []string{s.health("blue")}
					s.replies["route.blue"] = s.health("green")
				case "读取残留状态失败":
					s.faults["detail.green"] = -1
				case "旧实例仍有请求":
					s.replies["detail.green"] = `{"color":"green","rejecting":true,"activeRequests":3}`
				default:
					for _, color := range []string{"blue", "green"} {
						a := []string{"inspect", "--format", "{{json .}}", "demo-" + color}
						raw, err := s.cfg.output(s.t.Context(), a...)
						if err != nil {
							s.t.Fatal(err)
						}
						if tc.name == "旧版路由不明确" {
							s.priority = 100
							raw = strings.ReplaceAll(raw, "traefik.http.routers.", "legacy.")
						} else if color == "green" {
							s.priority = 103
							raw = strings.Replace(raw, `"99"`, `"102"`, 1)
						}
						s.replies["inspect."+color] = raw
					}
					s.replies["detail.green#1"] = `{"color":"green","rejecting":false,"activeRequests":0}`
					if tc.name == "预热标记仍在" {
						s.faults["marker.green"] = -1
					}
				}
				s.expect(s.cfg.release(s.t.Context()), tc.match, tc.slots)
				if tc.match != "" && s.count("up.green")+s.count("up.blue") != 0 {
					s.t.Fatal("不明确的双实例状态不能重新创建容器")
				}
			})
		})
	}
}

func TestKeeperRecheckedBeforeDeletion(t *testing.T) {
	for _, tc := range []struct{ name, key, value, match string }{
		{"读取失败", "list", "", "list"}, {"健康丢失", "status.blue#2", "unhealthy", "Docker"},
		{"保留实例拒绝请求", "detail.blue#2", `{"color":"blue","activeRequests":0,"rejecting":true}`, "已摘流"},
		{"状态不全", "detail.blue#2", "{}", "不完整"},
		{"网关中途切换", "route.blue", `{"color":"green","version":"2026-12-17-14-05-30"}`, "网关期望"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.slots["green"] = "2026-12-17-14-05-30"
				s.replies["detail.blue"] = `{"color":"blue","activeRequests":0,"rejecting":false}`
				s.routes = []string{s.health("blue")}
				if tc.value == "" {
					s.faults[tc.key] = -1
				} else {
					s.replies[tc.key] = tc.value
				}
				s.expect(s.cfg.cleanupSlots(s.t.Context(), "blue", true, ""), tc.match, "blue,green")
				if s.count("reject.green") > 0 {
					s.t.Fatal(s.events)
				}
			})
		})
	}
	simulate(t, func(s *scenario) {
		if err := s.cfg.cleanupSlots(s.t.Context(), "blue", true, ""); err == nil {
			s.t.Fatal("不允许清理唯一实例")
		}
		s.slots["green"] = "2026-12-17-14-05-30"
		s.replies["detail.blue"] = `{"color":"blue","activeRequests":0,"rejecting":false}`
		s.faults["route.blue"] = -1
		ctx, cancel := context.WithTimeout(s.t.Context(), s.cfg.CutoverTimeout/2)
		defer cancel()
		if err := s.cfg.cleanupSlots(ctx, "blue", true, ""); !errors.Is(err, context.DeadlineExceeded) || s.count("reject.green") > 0 {
			s.t.Fatal(err, s.events)
		}
	})
}

func TestContainerAndGatewayDrift(t *testing.T) {
	for _, tc := range []string{"配置环境不符", "挂载目录", "配置可写", "实例暂停", "实例重启", "优先级非法", "网关状态损坏", "网关哈希非法", "重建后检查失败", "重建后哈希仍旧", "实例停止"} {
		t.Run(tc, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				ctx := s.t.Context()
				switch tc {
				case "实例暂停", "实例重启", "优先级非法", "实例停止":
					raw, err := s.cfg.output(ctx, "inspect", "--format", "{{json .}}", "demo-blue")
					if err != nil {
						s.t.Fatal(err)
					}
					switch tc {
					case "实例暂停":
						raw = strings.Replace(raw, `"Running":true`, `"Running":true,"Paused":true`, 1)
					case "实例重启":
						raw = strings.Replace(raw, `"Running":true`, `"Running":true,"Restarting":true`, 1)
					case "优先级非法":
						raw = strings.Replace(raw, `"100"`, `"oops"`, 1)
					case "实例停止":
						raw = strings.Replace(raw, `"Running":true`, `"Running":false`, 1)
					}
					s.replies["inspect.blue"] = raw
					if tc == "实例暂停" || tc == "实例重启" {
						s.slots["green"] = "2026-12-17-14-05-32"
					}
					slots, err := s.cfg.runningSlots(ctx)
					if len(slots) != 0 || (err == nil) != (tc == "实例停止") {
						s.t.Fatalf("容器识别错误 %v %v", slots, err)
					}
					return
				case "配置环境不符", "挂载目录", "配置可写":
					raw, err := s.cfg.read(ctx, s.cfg.appCompose(slot{Color: green, Priority: s.priority}, "config", "--format", "json"))
					if err != nil {
						s.t.Fatal(err)
					}
					switch tc {
					case "配置环境不符":
						raw = strings.ReplaceAll(raw, `"APP_ENV":"test"`, `"APP_ENV":"production"`)
					case "挂载目录":
						raw = strings.ReplaceAll(raw, "/app/manifest/config/config.test.yaml", "/app/manifest/config")
					case "配置可写":
						raw = strings.ReplaceAll(raw, `"read_only":true`, `"read_only":false`)
					}
					s.replies["config.green"] = raw
				case "网关状态损坏":
					s.replies["inspect.gateway"] = "{"
				case "网关哈希非法":
					s.replies["hash"] = "traefik " + strings.Repeat("z", 64)
				default:
					s.cfg.DashboardEnabled = true
					s.cfg.ForceGatewayReplacement = true
					s.hash = "old"
					if tc == "重建后检查失败" {
						s.faults["inspect.gateway#2"] = -1
					} else {
						raw, err := s.cfg.output(ctx, "inspect", "--format", "{{json .}}", "demo-gateway")
						if err != nil {
							s.t.Fatal(err)
						}
						s.replies["inspect.gateway"] = raw
					}
				}
				if err := s.cfg.release(ctx); err == nil || s.count("up.green") > 0 {
					s.t.Fatalf("配置异常仍进入发布 %v %v", err, s.events)
				}
			})
		})
	}
}

func TestDeploymentLockContention(t *testing.T) {
	const workers = 32
	path := filepath.Join(t.TempDir(), "lock")
	start := make(chan struct{})
	release := make(chan struct{})
	var winners atomic.Int64
	var attempted, finished sync.WaitGroup
	attempted.Add(workers)
	for range workers {
		finished.Go(func() {
			<-start
			f, err := lockDeployment(path)
			if err == nil {
				winners.Add(1)
			}
			attempted.Done()
			if err == nil {
				<-release
				f.Close()
			}
		})
	}
	close(start)
	attempted.Wait()
	close(release)
	finished.Wait()
	if winners.Load() != 1 {
		t.Fatalf("获得部署锁的进程数 %d", winners.Load())
	}
}

func TestCleanupExplicitDiscard(t *testing.T) {
	for _, tc := range []struct {
		name, status, observed, discard, match, remain string
	}{
		{"重启需确认", "restarting", "restarting", "", "discard=green", "blue,green"},
		{"暂停需确认", "paused", "paused", "", "discard=green", "blue,green"},
		{"已创建", "created", "created", "green", "", "blue"},
		{"已恢复运行", "restarting", "running", "green", "状态已变化", "blue,green"},
		{"同名替换", "paused", "replaced", "green", "状态已变化", "blue,green"},
		{"保留异常实例", "paused", "paused", "blue", "不能保留", "blue,green"},
		{"运行中仍须排水", "running", "running", "green", "保留容器", "blue,green"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.slots["green"] = "2026-12-17-14-05-32"
				ctx := s.t.Context()
				raw, err := s.cfg.output(ctx, "inspect", "--format", "{{json .}}", "demo-green")
				if err != nil {
					s.t.Fatal(err)
				}
				s.replies["inspect.green"] = strings.Replace(raw, `"Running":true`, `"Running":true,"Status":"`+tc.status+`"`, 1)
				s.replies["detail.blue"] = `{"color":"blue","activeRequests":1,"rejecting":false}`
				s.replies["state"] = "demo-green id-green " + tc.observed
				if tc.observed == "replaced" {
					s.replies["state"] = "demo-green new-id paused"
				}
				s.faults["reject.green"] = -1
				keep := "blue"
				if tc.discard == "blue" {
					keep = "green"
				}
				s.expect(s.cfg.cleanupSlots(ctx, keep, false, tc.discard), tc.match, tc.remain)
				if s.count("force.blue") > 0 || (s.count("force.green") == 1) != (tc.remain == "blue") {
					s.t.Fatal(s.events)
				}
			})
		})
	}
}

func TestOfflineLowerPriority(t *testing.T) {
	for _, discard := range []string{"", "blue"} {
		simulate(t, func(s *scenario) {
			s.slots["green"] = "2026-12-17-14-05-32"
			s.replies["detail.green"] = `{"color":"green","activeRequests":0,"rejecting":false}`
			s.faults["route.blue"] = -1
			err := s.cfg.cleanupSlots(s.t.Context(), "green", true, discard)
			if discard == "" {
				s.expect(err, "discard=blue", "blue,green")
				if s.count("reject.blue") != 0 {
					s.t.Fatal(s.events)
				}
			} else {
				s.expect(err, "", "green")
				if s.count("reject.blue") == 0 || s.count("force.blue") != 0 {
					s.t.Fatal(s.events)
				}
			}
		})
	}
}

func TestPublishBesideOnlyRestartingSlot(t *testing.T) {
	simulate(t, func(s *scenario) {
		ctx := s.t.Context()
		raw, err := s.cfg.output(ctx, "inspect", "--format", "{{json .}}", "demo-blue")
		if err != nil {
			s.t.Fatal(err)
		}
		s.replies["inspect.blue"] = strings.Replace(raw, `"Running":true`, `"Running":true,"Restarting":true`, 1)
		s.expect(s.cfg.release(ctx), "discard=blue", "blue,green")
		if s.active != "green" || s.count("stop.blue") != 0 || s.count("force.blue") != 0 {
			s.t.Fatal(s.events)
		}
	})
}
