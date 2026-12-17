package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestTimestampVersion(t *testing.T) {
	for _, tc := range []struct {
		time, want string
	}{
		{"2026-12-17T06:05:30Z", "2026-12-17-14-05-30"},
		{"2026-12-17T14:05:30+08:00", "2026-12-17-14-05-30"},
		{"2026-12-17T01:05:30-05:00", "2026-12-17-14-05-30"},
		{"2026-12-31T16:00:00Z", "2027-01-01-00-00-00"},
		{"2028-02-28T16:00:00Z", "2028-02-29-00-00-00"},
	} {
		t.Run(tc.time, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tc.time)
			if err != nil {
				t.Fatal(err)
			}
			if got := timestampVersion(now); got != tc.want || !versionPattern.MatchString(got) {
				t.Fatalf("时间版本 %q，期望 %q", got, tc.want)
			}
		})
	}
}

func TestAutomaticLocalVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		want := timestampVersion(time.Now())
		got, err := resolveVersion("build", "local", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("本地自动版本 %q，期望 %q", got, want)
		}
		// 模拟构建跨秒，后续推送和服务器部署仍显式复用第一次的版本。
		time.Sleep(2 * time.Second)
		if next, err := resolveVersion("deploy", "local", "local", ""); err != nil || next == got {
			t.Fatal("后续构建未生成新的时间版本")
		}
		for _, env := range []string{"local", "test", "production"} {
			for _, version := range []string{got, "2026-12-17-14-05-30"} {
				if actual, err := resolveVersion("deploy", env, "remote", version); err != nil || actual != version {
					t.Fatalf("%s 显式版本被更改 %q", env, actual)
				}
			}
		}
	})
}

func TestMissingVersions(t *testing.T) {
	for _, env := range []string{"local", "test", "production"} {
		for _, cmd := range []string{"build", "deploy", "rollback", "push"} {
			for _, source := range []string{"local", "remote"} {
				v, err := resolveVersion(cmd, env, source, "")
				auto := env == "local" && (cmd == "build" || cmd == "deploy" && source == "local")
				if (err == nil) != (auto || cmd == "push") || auto != validVersion(v) || cmd == "push" && v != "" {
					t.Fatalf("%s %s %s 版本策略错误 %q %v", cmd, env, source, v, err)
				}
			}
		}
	}
}

func TestStrictTimestampVersions(t *testing.T) {
	for _, tc := range []struct {
		version string
		valid   bool
	}{
		{"2026-12-17-14-05-30", true},
		{"2028-02-29-23-59-59", true},
		{"2000-02-29-00-00-00", true},
		{"0001-01-01-00-00-00", true},
		{"9999-12-31-23-59-59", true},
		{"2026-02-29-00-00-00", false},
		{"1900-02-29-00-00-00", false},
		{"2026-04-31-00-00-00", false},
		{"2026-00-17-14-05-30", false},
		{"2026-13-17-14-05-30", false},
		{"2026-12-00-14-05-30", false},
		{"2026-12-17-24-00-00", false},
		{"2026-12-17-14-60-00", false},
		{"2026-12-17-14-05-60", false},
		{"0000-01-01-00-00-00", false},
		{"2026-1-17-14-05-30", false},
		{"2026-12-17-4-05-30", false},
		{"2026-12-17-14:05:30", false},
		{"2026-12-17T14-05-30", false},
		{"2026-12-17-14-05-30Z", false},
		{"2026-12-17-14-05-30.1", false},
		{"2026-12-17-14-05-30\n", false},
		{" 2026-12-17-14-05-30", false},
		{"２０２６-12-17-14-05-30", false},
		{"bad:version", false}, {"2026-12-17-14-05-31\nAPP_ENV=test", false}, {"v1.0.2", false}, {"1.0.2", false}, {"latest", false}, {"", false},
	} {
		t.Run(tc.version, func(t *testing.T) {
			if got := validVersion(tc.version); got != tc.valid {
				t.Fatalf("时间标签 %q 的校验为 %v，期望 %v", tc.version, got, tc.valid)
			}
			for _, cmd := range []string{"build", "deploy", "rollback", "push"} {
				for _, env := range []string{"local", "test", "production"} {
					_, opts, err := parseOptions([]string{cmd, env, "version=" + tc.version})
					if (err == nil) != tc.valid || err == nil && opts["version"] != tc.version {
						t.Fatalf("%s %s 接受版本的结果异常 %v", cmd, env, err)
					}
				}
			}
		})
	}
}
