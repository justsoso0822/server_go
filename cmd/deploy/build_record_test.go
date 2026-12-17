package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func isolatedBuildRecord(t *testing.T) (deployment, buildRecord) {
	t.Helper()
	local := deployment{
		runtimeContext: newRuntime(t.TempDir()),
		Options:        executionOptions{Version: "2026-12-17-14-05-30"},
		deployConfig:   deployConfig{Env: "local", App: appConfig{Name: "demo"}, Image: imageConfig{Registry: "example.invalid/local"}},
	}
	return local, buildRecord{Version: local.Options.Version, Source: local.image(), ImageID: "sha256:" + strings.Repeat("a", 64), BuiltAt: time.Now().UTC()}
}

func TestReadBuildRecord(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*buildRecord)
		want string
	}{
		{"有效记录", func(*buildRecord) {}, ""},
		{"缺少版本", func(r *buildRecord) { r.Version = "" }, "字段无效"},
		{"非法版本", func(r *buildRecord) { r.Version = "bad:tag" }, "字段无效"},
		{"可变版本", func(r *buildRecord) { r.Version = "latest" }, "字段无效"},
		{"缺少构建时间", func(r *buildRecord) { r.BuiltAt = time.Time{} }, "字段无效"},
		{"短镜像ID", func(r *buildRecord) { r.ImageID = "sha256:abc" }, "字段无效"},
		{"非法镜像ID", func(r *buildRecord) { r.ImageID = "sha256:" + strings.Repeat("z", 64) }, "字段无效"},
		{"应用配置改变", func(r *buildRecord) { r.Source = "example.invalid/local/other:" + r.Version }, "不符"},
		{"仓库配置改变", func(r *buildRecord) { r.Source = "example.invalid/other/demo:" + r.Version }, "不符"},
		{"源标签不符", func(r *buildRecord) { r.Source = "example.invalid/local/demo:2026-12-17-14-05-31" }, "不符"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local, record := isolatedBuildRecord(t)
			tc.edit(&record)
			if err := local.writeBuildRecord(record); err != nil {
				t.Fatal(err)
			}
			got, err := local.readBuildRecord(local.deployConfig)
			if tc.want == "" {
				if err != nil || got != record {
					t.Fatalf("记录读取结果 %+v %v", got, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("期望错误 %s，实际 %v", tc.want, err)
			}
		})
	}
	for _, data := range []string{"缺少文件", "{", `{}`, `{} {}`} {
		t.Run(data, func(t *testing.T) {
			local, _ := isolatedBuildRecord(t)
			if data != "缺少文件" {
				if err := os.MkdirAll(local.projectPath(buildRecordDirectory), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(local.projectPath(buildRecordDirectory, "local.json"), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := local
			cfg.executor = &pushDocker{}
			if err := cfg.pushLatestBuild(t.Context(), local.deployConfig); err == nil {
				t.Fatal("无有效记录时不应推送")
			}
			if calls := cfg.executor.(*pushDocker).calls; len(calls) != 0 {
				t.Fatalf("记录无效时不应调用 Docker %v", calls)
			}
		})
	}
}

type buildRecordDocker struct {
	pushDocker
	id       string
	skipIID  bool
	buildErr error
}

func (d *buildRecordDocker) write(ctx context.Context, call dockerCall) error {
	args := call.args
	if err := d.pushDocker.write(ctx, call); err != nil {
		return err
	}
	if d.buildErr != nil {
		return d.buildErr
	}
	i := slices.Index(args, "--iidfile")
	if i < 0 || i+3 != len(args) || args[len(args)-1] != "." {
		return errors.New("构建参数必须以 --iidfile 路径 . 结尾")
	}
	if !d.skipIID {
		return os.WriteFile(args[i+1], []byte(d.id), 0600)
	}
	return nil
}

func TestBuildRecordsSuccessfulResultOnly(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		fail     bool
		skipIID  bool
		wantErr  string
	}{
		{"构建失败", "", true, false, "模拟构建失败"},
		{"中断", "", false, false, "context canceled"},
		{"未产生镜像ID", "", false, true, "无法读取本次镜像 ID"},
		{"空镜像ID", "", false, false, "镜像 ID"},
		{"非法镜像ID", "bad-id", false, false, "镜像 ID"},
		{"构建成功", "sha256:" + strings.Repeat("b", 64), false, false, ""},
		{"再次构建成功替换记录", "sha256:" + strings.Repeat("c", 64), false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			local, original := isolatedBuildRecord(t)
			if err := local.writeBuildRecord(original); err != nil {
				t.Fatal(err)
			}
			docker := &buildRecordDocker{id: tc.id, skipIID: tc.skipIID}
			local.Options.Version = "2026-12-17-14-05-32"
			cfg := local
			cfg.executor = docker
			ctx := t.Context()
			if tc.name == "中断" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			if tc.fail {
				docker.buildErr = errors.New("模拟构建失败")
			}
			err := cfg.buildImage(ctx)
			if (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("构建错误 %v，期望 %q", err, tc.wantErr)
			}
			got, readErr := local.readBuildRecord(local.deployConfig)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if err != nil && got != original {
				t.Fatalf("失败构建改变了成功记录 %+v", got)
			}
			if err == nil {
				if got.ImageID != tc.id || got.Version != "2026-12-17-14-05-32" || got.Source != local.image() {
					t.Fatalf("未记录本次构建结果 %+v", got)
				}
			}
			entries, err := os.ReadDir(local.projectPath(buildRecordDirectory))
			if err != nil || len(entries) != 1 || entries[0].Name() != "local.json" {
				t.Fatalf("临时文件未清理 %v %v", entries, err)
			}
		})
	}
}

func TestBuildRecordWriteFaults(t *testing.T) {
	t.Run("目录不可用", func(t *testing.T) {
		local, _ := isolatedBuildRecord(t)
		if err := os.WriteFile(local.projectPath(buildRecordDirectory), []byte("blocked"), 0600); err != nil {
			t.Fatal(err)
		}
		docker := &buildRecordDocker{}
		local.executor = docker
		if err := local.buildImage(t.Context()); err == nil || len(docker.calls) != 0 {
			t.Fatalf("记录目录不可用时不应构建 %v %v", err, docker.calls)
		}
	})
	t.Run("记录无法替换", func(t *testing.T) {
		local, record := isolatedBuildRecord(t)
		if err := os.MkdirAll(local.projectPath(buildRecordDirectory, "local.json"), 0700); err != nil {
			t.Fatal(err)
		}
		docker := &buildRecordDocker{id: record.ImageID}
		local.executor = docker
		if err := local.buildImage(t.Context()); err == nil || !strings.Contains(err.Error(), "保存本地构建记录失败") {
			t.Fatalf("记录写入失败应报错 %v", err)
		}
		entries, err := filepath.Glob(local.projectPath(buildRecordDirectory, "*.tmp"))
		if err != nil || len(entries) != 0 {
			t.Fatalf("写入失败残留临时文件 %v %v", entries, err)
		}
	})
	t.Run("其他环境构建不更新local记录", func(t *testing.T) {
		local, original := isolatedBuildRecord(t)
		if err := local.writeBuildRecord(original); err != nil {
			t.Fatal(err)
		}
		other := local
		other.Env, other.Options.Version = "test", "v-other"
		other.executor = &pushDocker{}
		if err := other.buildImage(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got, err := local.readBuildRecord(local.deployConfig); err != nil || got != original {
			t.Fatalf("其他环境构建改变local记录 %+v %v", got, err)
		}
	})
}

func TestPushLatestBuild(t *testing.T) {
	for _, outcome := range []string{"成功", "镜像已删除", "Docker查询失败", "镜像ID不符", "取消", "版本标签失败", "版本推送失败"} {
		t.Run(outcome, func(t *testing.T) {
			local, record := isolatedBuildRecord(t)
			if err := local.writeBuildRecord(record); err != nil {
				t.Fatal(err)
			}
			inspect := "image inspect --format {{.Id}} " + record.ImageID
			docker := &pushDocker{images: map[string]string{record.ImageID: record.ImageID, record.Source: "sha256:" + strings.Repeat("b", 64)}, fail: map[string]error{}}
			cfg := local
			cfg.executor = docker
			target := local.image()
			want := []string{inspect, "tag " + record.ImageID + " " + target, "push " + target}
			ctx := t.Context()
			switch outcome {
			case "镜像已删除":
				delete(docker.images, record.ImageID)
				want = want[:1]
			case "Docker查询失败":
				docker.fail[inspect] = errors.New("Docker unavailable")
				want = want[:1]
			case "镜像ID不符":
				docker.images[record.ImageID] = "sha256:" + strings.Repeat("b", 64)
				want = want[:1]
			case "取消":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = want[:1]
			case "版本标签失败", "版本推送失败":
				i := slices.Index([]string{"", "版本标签失败", "版本推送失败"}, outcome)
				docker.fail[want[i]] = errors.New("模拟写入失败")
				want = want[:i+1]
			}
			if err := cfg.pushLatestBuild(ctx, local.deployConfig); (err == nil) != (outcome == "成功") {
				t.Fatalf("推送结果不符 %v", err)
			}
			if !slices.Equal(docker.calls, want) {
				t.Fatalf("命令序列 %v，期望 %v", docker.calls, want)
			}
		})
	}
}

type replacedRecordDocker struct {
	*pushDocker
	next buildRecord
	rt   runtimeContext
}

func (d replacedRecordDocker) read(ctx context.Context, call dockerCall) (string, error) {
	out, err := d.pushDocker.read(ctx, call)
	if err != nil {
		return "", err
	}
	// 模拟推送查询镜像期间另一次 local 构建成功，原推送应继续使用已选定的版本。
	if err := d.rt.writeBuildRecord(d.next); err != nil {
		return "", err
	}
	return out, nil
}

func TestPushKeepsSelectedBuild(t *testing.T) {
	local, record := isolatedBuildRecord(t)
	if err := local.writeBuildRecord(record); err != nil {
		t.Fatal(err)
	}
	next := record
	next.Version, next.ImageID = "2026-12-17-15-00-00", "sha256:"+strings.Repeat("b", 64)
	next.Source = formatImageName(local.App.Name, local.Image.Registry, next.Version)
	docker := &pushDocker{images: map[string]string{record.ImageID: record.ImageID}}
	cfg := local
	cfg.executor = replacedRecordDocker{docker, next, local.runtimeContext}
	if err := cfg.pushLatestBuild(t.Context(), local.deployConfig); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"image inspect --format {{.Id}} " + record.ImageID,
		"tag " + record.ImageID + " " + record.Source,
		"push " + record.Source,
	}
	if !slices.Equal(docker.calls, want) {
		t.Fatalf("构建记录变化影响了本次推送 %v", docker.calls)
	}
	if got, err := local.readBuildRecord(local.deployConfig); err != nil || got != next {
		t.Fatalf("后续推送应读取新构建 %+v %v", got, err)
	}
}
