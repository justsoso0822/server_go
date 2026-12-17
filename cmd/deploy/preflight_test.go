package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestReleasePreflightPreservesContainers(t *testing.T) {
	for _, tc := range []struct {
		name, key, reply, match string
		dual, local             bool
	}{
		{"单实例应用配置错误", "config.green", "{}", "不符合", false, false},
		{"双实例蓝色配置错误", "config.blue", "{}", "不符合", true, false},
		{"双实例绿色配置错误", "config.green", "{}", "不符合", true, false},
		{"拉取失败", "pull.green", "", "模拟失败", false, false},
		{"双实例拉取失败", "pull.blue", "", "模拟失败", true, false},
		{"构建失败", "build", "", "模拟失败", false, true},
		{"双实例构建失败", "build", "", "模拟失败", true, true},
		{"网关配置中途变化", "hash#2", "traefik " + strings.Repeat("b", 64), "准备期间", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				s.hash = "outdated"
				s.cfg.Options.ForceGatewayReplacement = true
				remain := "blue"
				if tc.dual {
					s.slots["green"] = "2026-12-17-14-05-30"
					remain = "blue,green"
				}
				if tc.local {
					s.cfg.Image.Source = "local"
				}
				if tc.reply != "" {
					s.replies[tc.key] = tc.reply
				} else {
					s.faults[tc.key] = -1
				}
				s.expect(s.cfg.release(s.t.Context()), tc.match, remain)
				for _, event := range s.events {
					for _, prefix := range []string{"gateway.up", "up.", "reject.", "stop.", "remove.", "open.", "close."} {
						if strings.HasPrefix(event, prefix) {
							s.t.Fatalf("预检或镜像准备失败后改变了容器 %v", s.events)
						}
					}
				}
				if strings.HasPrefix(tc.key, "config.") && s.count("pull.blue")+s.count("pull.green")+s.count("build") != 0 {
					s.t.Fatalf("应用配置无效时开始了镜像准备 %v", s.events)
				}
			})
		})
	}
}

func TestReleaseRejectsUnverifiedTarget(t *testing.T) {
	for _, tc := range []struct{ name, match string }{
		{"无法检查", "无法确认新实例"}, {"版本变化", "身份"}, {"缺少ID", "缺少容器 ID"}, {"已暂停", "身份"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			simulate(t, func(s *scenario) {
				ctx := s.t.Context()
				if tc.name == "无法检查" {
					s.faults["inspect.green"] = -1
				} else {
					raw, err := s.cfg.output(ctx, "inspect", "--format", "{{json .}}", "demo-green")
					if err != nil {
						s.t.Fatal(err)
					}
					raw = strings.Replace(raw, "APP_VERSION=", "APP_VERSION="+s.cfg.Options.Version, 1)
					raw = strings.Replace(raw, `"99"`, `"101"`, 1)
					switch tc.name {
					case "版本变化":
						raw = strings.Replace(raw, s.cfg.Options.Version, "old", 1)
					case "缺少ID":
						raw = strings.Replace(raw, "id-green", "", 1)
					case "已暂停":
						raw = strings.Replace(raw, `"Running":true`, `"Running":true,"Paused":true`, 1)
					}
					s.replies["inspect.green#2"] = raw
				}
				s.expect(s.cfg.release(ctx), tc.match, "blue,green")
				if s.count("open.green")+s.count("ready.green")+s.count("stop.green")+s.count("reject.blue") != 0 {
					s.t.Fatal(s.events)
				}
			})
		})
	}
}

func TestPreflightRejectsBeforeWrites(t *testing.T) {
	simulate(t, func(s *scenario) {
		if err := os.Remove(s.cfg.projectPath("manifest", "config", "config.test.yaml")); err != nil {
			s.t.Fatal(err)
		}
		s.expect(s.cfg.release(s.t.Context()), "请先准备", "blue")
		if len(s.events) != 0 {
			s.t.Fatal(s.events)
		}
	})
	simulate(t, func(s *scenario) {
		raw, err := s.cfg.output(s.t.Context(), "inspect", "--format", "{{json .}}", "demo-blue")
		if err != nil {
			s.t.Fatal(err)
		}
		s.replies["inspect.blue"] = strings.Replace(raw, `"100"`, strconv.Quote(strconv.Itoa(priorityLimit-1)), 1)
		s.expect(s.cfg.release(s.t.Context()), "优先级已达到上限", "blue")
		if s.count("pull.green") != 0 {
			s.t.Fatal(s.events)
		}
	})
}
