package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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
func writeBuildRecord(record buildRecord) error {
	dir := projectPath(buildRecordDirectory)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "record-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(record)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), projectPath(buildRecordDirectory, "local.json"))
}

func readBuildRecord(local deployConfig) (buildRecord, error) {
	var record buildRecord
	path := projectPath(buildRecordDirectory, "local.json")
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
	local.Version = record.Version
	if record.Source != local.image() {
		return record, fmt.Errorf("本地构建记录的镜像 %s 与当前 .env.local 的 %s 不符，请重新构建或显式指定 version", record.Source, local.image())
	}
	return record, nil
}

func (cfg deployment) buildAndRecord(ctx context.Context, args []string) error {
	dir := projectPath(buildRecordDirectory)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("准备本地构建记录目录失败: %w", err)
	}
	f, err := os.CreateTemp(dir, "image-*.iid")
	if err != nil {
		return fmt.Errorf("准备镜像 ID 文件失败: %w", err)
	}
	defer os.Remove(f.Name())
	if err := f.Close(); err != nil {
		return err
	}
	// 预留唯一文件名后交给 Docker 写入本次构建结果。
	if err := os.Remove(f.Name()); err != nil {
		return err
	}
	args = append(args[:len(args)-1], "--iidfile", f.Name(), args[len(args)-1])
	if err := cfg.command(ctx, args...); err != nil {
		return err
	}
	data, err := os.ReadFile(f.Name())
	if err != nil {
		return fmt.Errorf("构建成功但无法读取本次镜像 ID，未更新构建记录: %w", err)
	}
	id := strings.TrimSpace(string(data))
	if !validImageID(id) {
		return fmt.Errorf("构建成功但镜像 ID %q 无效，未更新构建记录", id)
	}
	if err := writeBuildRecord(buildRecord{Version: cfg.Version, Source: cfg.image(), ImageID: id, BuiltAt: time.Now()}); err != nil {
		return fmt.Errorf("构建成功但保存本地构建记录失败: %w", err)
	}
	fmt.Printf("已记录本地构建 %s，可执行 push test 或 push production 复用此镜像\n", cfg.Version)
	return nil
}
