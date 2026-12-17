package main

import (
	"strings"
	"testing"
	"time"
)

func TestReleaseInvalidResponses(t *testing.T) {
	for _, tc := range []struct{ name, key, reply, match string }{
		{"容器信息损坏", "inspect.blue", "{", "unexpected"},
		{"环境不符", "inspect.blue", "{}", "不一致"},
		{"网关不归本项目", "inspect.gateway", "{}", "拒绝替换"},
		{"配置哈希损坏", "hash", "invalid", "哈希"},
		{"网关超时", "status.gateway", "unhealthy", "网关"},
		{"Compose 解析失败", "config.green", "{", "unexpected"},
		{"Compose 配置不符", "config.green", "{}", "不符合"},
		{"健康响应损坏", "health.green", "{", "unexpected"},
		{"编译版本不符", "health.green", `{"status":"ok","environment":"test","color":"green","version":"wrong"}`, "不匹配"},
		{"环境错配", "health.green", `{"status":"ok","environment":"production","color":"green","version":"2026-12-17-14-05-32"}`, "不匹配"},
		{"健康状态异常", "health.green", `{"status":"unavailable","environment":"test","color":"green","version":"2026-12-17-14-05-32"}`, "不匹配"},
		{"旧镜像禁止普通发布", "health.green", `{"color":"green","version":"2026-12-17-14-05-32"}`, "不匹配"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.replies[tc.key] = tc.reply
				s.expect(s.cfg.release(s.t.Context()), tc.match, "blue")
				if s.count("open.green")+s.count("stop.blue")+s.count("gateway.up") != 0 {
					s.t.Fatal(s.events)
				}
			})
		})
	}
}

func TestReleaseRetriesAndRecovery(t *testing.T) {
	for _, step := range []string{"ready.green", "health.green", "route.green", "inspect-after-up.gateway", "reject.blue", "detail.blue"} {
		t.Run("短暂错误-"+step, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.faults[step] = 1
				if step == "inspect-after-up.gateway" {
					s.gateway = false
				}
				s.expect(s.cfg.release(s.t.Context()), "", "green")
				if s.count(step) < 2 {
					s.t.Fatalf("%s 未重试", step)
				}
			})
		})
	}
	t.Run("允许显式回退旧镜像", func(t *testing.T) {
		simulate(t, func(s *scenario) {
			s.cfg.Options.Rollback = true
			s.replies["health.green"] = `{"color":"green","version":"2026-12-17-14-05-32"}`
			s.expect(s.cfg.release(s.t.Context()), "", "green")
		})
	})
	t.Run("首次发布路由不可用", func(t *testing.T) {
		simulate(t, func(s *scenario) {
			s.slots = map[string]string{}
			s.priority = 100
			s.faults["route.blue"] = -1
			s.expect(s.cfg.release(s.t.Context()), "撤回", "")
		})
	})
	for _, force := range []bool{false, true} {
		t.Run("网关变化", func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.hash = "outdated"
				s.cfg.Options.ForceGatewayReplacement = force
				err := s.cfg.release(s.t.Context())
				if force {
					s.expect(err, "", "green")
					if s.count("gateway.up") != 1 {
						s.t.Fatal(s.events)
					}
				} else {
					s.expect(err, "-f", "blue")
					if s.count("gateway.up")+s.count("pull.green") != 0 {
						s.t.Fatal(s.events)
					}
				}
			})
		})
	}
	t.Run("上次排水中断", func(t *testing.T) {
		simulate(t, func(s *scenario) {
			s.slots["green"] = "2026-12-17-14-05-30"
			s.expect(s.cfg.release(s.t.Context()), "", "green")
			if s.count("remove.green") != 1 || s.slots["green"] != "2026-12-17-14-05-32" {
				s.t.Fatal(s.events)
			}
		})
	})
	t.Run("双实例网关不可达", func(t *testing.T) {
		simulate(t, func(s *scenario) {
			s.slots["green"] = "2026-12-17-14-05-30"
			s.faults["route.blue"] = -1
			s.expect(s.cfg.release(s.t.Context()), "cleanup", "blue,green")
		})
	})
}

func TestAutomaticRecoveryChecksKeeper(t *testing.T) {
	for _, tc := range []struct{ name, key, reply, match string }{
		{"首次检查失败", "status.blue#1", "unhealthy", "接流实例 blue 不可用"},
		{"确认后失去健康", "status.blue#2", "unhealthy", "Docker 状态"},
		{"放行标记丢失", "marker.blue#2", "", "放行标记缺失"},
		{"就绪检查失败", "ready.blue#2", "", "就绪检查失败"},
		{"负载均衡检查失败", "lb.blue#2", "", "接流检查失败"},
		{"已摘流", "detail.blue#2", `{"color":"blue","activeRequests":0,"draining":true,"rejecting":false}`, "已摘流"},
		{"拒绝新请求", "detail.blue#2", `{"color":"blue","activeRequests":0,"rejecting":true}`, "已摘流"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.slots["green"] = "2026-12-17-14-05-30"
				if tc.reply == "" {
					s.faults[tc.key] = 1
				} else {
					s.replies[tc.key] = tc.reply
				}
				s.expect(s.cfg.release(s.t.Context()), tc.match, "blue,green")
				for _, op := range []string{"reject.", "stop.", "remove.", "up."} {
					if s.count(op+blue)+s.count(op+green) != 0 {
						s.t.Fatal("保留实例检查失败后不应修改应用容器", s.events)
					}
				}
			})
		})
	}
}

func TestDrainFaults(t *testing.T) {
	for _, tc := range []struct {
		name, state, detail string
		probeFails, success bool
	}{
		{"容器已删除", "", "", true, true}, {"已退出", "exited", "", true, true}, {"已停止", "dead", "", true, true},
		{"重启中", "restarting", "", true, false}, {"仅探测异常", "running", "", true, false},
		{"同名替换", "replaced", "", true, false}, {"状态查询失败", "unknown", "", true, false},
		{"缺字段", "", "{}", false, false}, {"响应损坏", "", "{", false, false},
		{"仍有请求", "", `{"color":"blue","activeRequests":1,"rejecting":true}`, false, false},
		{"仍接收请求", "", `{"color":"blue","activeRequests":0,"rejecting":false}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				if tc.probeFails {
					s.faults["detail.blue"] = -1
					switch tc.state {
					case "":
						s.replies["state"] = ""
					case "unknown":
						s.faults["state"] = -1
					case "replaced":
						s.replies["state"] = "demo-blue other exited"
					default:
						s.replies["state"] = "demo-blue id-blue " + tc.state
					}
				} else {
					s.replies["detail.blue"] = tc.detail
				}
				started := time.Now()
				err := s.cfg.retire(s.t.Context(), slot{ID: "id-blue", Color: "blue", Port: "7001"})
				if (err == nil) != tc.success {
					s.t.Fatalf("排水结果不符 %v", err)
				}
				if !tc.success {
					if time.Since(started) < s.cfg.Release.DrainTimeout || s.count("stop.blue")+s.count("remove.blue") != 0 {
						s.t.Fatal(s.events)
					}
				} else if (tc.state != "") != (s.count("remove.blue") == 1) {
					s.t.Fatal(s.events)
				}
				if (tc.state == "exited" || tc.state == "dead") && s.count("stop.blue") != 0 {
					s.t.Fatalf("已停止容器不应再次 stop: %v", s.events)
				}
			})
		})
	}
}

func TestCleanupPaths(t *testing.T) {
	for _, tc := range []struct {
		name, keep, failure, match, remain string
		offline                            bool
	}{
		{"正常清理", "blue", "", "", "blue", false},
		{"网关拒绝错误保留目标", "green", "", "不符", "blue,green", true},
		{"禁止自动离线清理", "blue", "route.blue", "offline=true", "blue,green", false},
		{"显式离线清理", "blue", "route.blue", "", "blue", true},
		{"保留容器不健康", "blue", "status.blue", "不可用", "blue,green", true},
		{"保留容器未放行", "blue", "marker.blue", "不可用", "blue,green", true},
		{"保留容器未就绪", "blue", "ready.blue", "不可用", "blue,green", true},
		{"保留容器已摘流", "blue", "lb.blue", "不可用", "blue,green", true},
		{"待清理容器排水失败", "blue", "reject.green", "保留容器", "blue,green", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.slots["green"] = "2026-12-17-14-05-30"
				s.replies["detail."+tc.keep] = `{"color":"` + tc.keep + `","activeRequests":2,"rejecting":false}`
				if tc.failure != "" {
					s.faults[tc.failure] = -1
				}
				s.expect(s.cfg.cleanupSlots(s.t.Context(), tc.keep, tc.offline, ""), tc.match, tc.remain)
				if s.count("stop."+tc.keep) > 0 || s.count("gateway.up") > 0 {
					s.t.Fatal(s.events)
				}
			})
		})
	}
}

func TestCleanupImagesProtectsRollback(t *testing.T) {
	simulate(t, func(s *scenario) {
		s.cfg.Release.KeepImages = 1
		s.replies["images"] = strings.Join([]string{
			"example.invalid/demo:2026-12-17-14-05-31|2025-01-01T00:00:00Z",
			"example.invalid/demo:2026-12-17-14-05-32|2024-01-01T00:00:00Z",
			"example.invalid/demo:2026-12-17-14-05-33|2026-01-01T00:00:00Z",
			"example.invalid/demo:latest|2026-01-01T00:00:00Z",
		}, "\n")
		s.cfg.cleanupOldImages(s.t.Context())
		if strings.Join(s.events, ",") != "images,rmi.2026-12-17-14-05-31" {
			s.t.Fatal(s.events)
		}
	})
}
