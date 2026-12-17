package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const buildRecordDirectory = ".deploy.build"

type buildRecord struct {
	Version string    `json:"version"`
	Source  string    `json:"source"`
	ImageID string    `json:"imageID"`
	BuiltAt time.Time `json:"builtAt"`
}

// 记录属于当前工作区的 local 构建。先写临时文件再替换，读取方只消费完整记录。
func (rt runtimeContext) recordPath() string {
	return rt.projectPath(buildRecordDirectory, "local.json")
}

func (rt runtimeContext) recordTemp(pattern string) (*os.File, error) {
	if !filepath.IsAbs(rt.root) {
		return nil, fmt.Errorf("构建记录需要项目根目录")
	}
	dir := filepath.Dir(rt.recordPath())
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return os.CreateTemp(dir, pattern)
}

func (rt runtimeContext) writeBuildRecord(record buildRecord) error {
	f, err := rt.recordTemp("record-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// Rename 成功后该路径已不存在，此处只用于失败时清理残留。
	defer os.Remove(tmp)
	err = json.NewEncoder(f).Encode(record)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, rt.recordPath())
}

func (rt runtimeContext) readBuildRecord(local deployConfig) (buildRecord, error) {
	var record buildRecord
	path := rt.recordPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return record, fmt.Errorf("读取最近本地构建记录失败，请先执行 build local 或 deploy local，已有镜像也可显式指定 version: %w", err)
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return record, fmt.Errorf("本地构建记录 %s 损坏，请重新构建或显式指定 version: %w", path, err)
	}
	if !validVersion(record.Version) || !validImageID(record.ImageID) || record.BuiltAt.IsZero() {
		return record, fmt.Errorf("本地构建记录 %s 字段无效，请重新构建或显式指定 version", path)
	}
	expected := local.imageRef(record.Version)
	if record.Source != expected {
		return record, fmt.Errorf("本地构建记录的镜像 %s 与当前 .env.local 的 %s 不符，请重新构建或显式指定 version", record.Source, expected)
	}
	return record, nil
}

// 预留独占目录存放本次构建的镜像 ID。目录由 MkdirTemp 原子创建，
// 不存在"先删除再交给 Docker 重建"之间被其他进程抢占文件名的窗口。
func (rt runtimeContext) recordIIDDir() (string, error) {
	if !filepath.IsAbs(rt.root) {
		return "", fmt.Errorf("构建记录需要项目根目录")
	}
	dir := rt.projectPath(buildRecordDirectory)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return os.MkdirTemp(dir, "iid-*")
}

func (cfg deployment) buildAndRecord(ctx context.Context, args []string) error {
	dir, err := cfg.recordIIDDir()
	if err != nil {
		return fmt.Errorf("准备镜像 ID 文件失败: %w", err)
	}
	defer os.RemoveAll(dir)
	iidFile := filepath.Join(dir, "image.iid")
	args = append(args, "--iidfile", iidFile, ".")
	if err := cfg.command(ctx, args...); err != nil {
		return err
	}
	data, err := os.ReadFile(iidFile)
	if err != nil {
		return fmt.Errorf("构建成功但无法读取本次镜像 ID，未更新构建记录: %w", err)
	}
	id := strings.TrimSpace(string(data))
	if !validImageID(id) {
		return fmt.Errorf("构建成功但镜像 ID %q 无效，未更新构建记录", id)
	}
	if err := cfg.writeBuildRecord(buildRecord{Version: cfg.Options.Version, Source: cfg.image(), ImageID: id, BuiltAt: time.Now()}); err != nil {
		return fmt.Errorf("构建成功但保存本地构建记录失败: %w", err)
	}
	fmt.Printf("已记录本地构建 %s，可执行 push test 或 push production 复用此镜像\n", cfg.Options.Version)
	return nil
}
