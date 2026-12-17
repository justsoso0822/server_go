package main

import (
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
				s.cfg.ForceGatewayReplacement = true
				remain := "blue"
				if tc.dual {
					s.slots["green"] = "2026-12-17-14-05-30"
					remain = "blue,green"
				}
				if tc.local {
					s.cfg.ImageSource = "local"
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
