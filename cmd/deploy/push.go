package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
)

func validImageID(id string) bool {
	if !strings.HasPrefix(id, "sha256:") || len(id) != 71 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(id, "sha256:"))
	return err == nil
}

// 只查询当前 Docker 主机，不拉取或重新构建镜像。
func (cfg deployment) localImageID(ctx context.Context, reference string) (string, error) {
	raw, err := cfg.output(ctx, "image", "ls", "--quiet", "--no-trunc", reference)
	if err != nil {
		return "", fmt.Errorf("查询本地镜像 %s 失败: %w", reference, err)
	}
	ids := strings.Fields(raw)
	if len(ids) == 0 {
		return "", nil
	}
	if len(ids) != 1 || !validImageID(ids[0]) {
		return "", fmt.Errorf("本地镜像 %s 返回异常 ID %q", reference, raw)
	}
	return ids[0], nil
}

// 优先使用 local 同版本镜像，兼容直接 build 目标环境后再 push 的流程。
func (cfg deployment) pushImage(ctx context.Context, source string) error {
	image := cfg.image()
	id, err := cfg.localImageID(ctx, source)
	if err != nil {
		return err
	}
	if id == "" && source != image {
		fmt.Printf("本地源镜像 %s 不存在，检查已构建的目标镜像 %s\n", source, image)
		source = image
		id, err = cfg.localImageID(ctx, source)
		if err != nil {
			return err
		}
	}
	if id == "" {
		return fmt.Errorf("未找到版本 %s 的本地镜像，请先执行 deploy local version=%s 或 build %s version=%s；push 不会构建或拉取镜像", cfg.Version, cfg.Version, cfg.Env, cfg.Version)
	}
	return cfg.pushImageID(ctx, source, id)
}

// 默认推送只认成功构建记录，不回退到目标仓库的旧标签或 latest。
func (cfg deployment) pushLatestBuild(ctx context.Context) error {
	local := cfg.deployConfig
	if cfg.Env != "local" {
		var err error
		local, err = loadImageConfig("local")
		if err != nil {
			return err
		}
	}
	record, err := readBuildRecord(local)
	if err != nil {
		return err
	}
	id, err := cfg.output(ctx, "image", "inspect", "--format", "{{.Id}}", record.ImageID)
	if err != nil {
		return fmt.Errorf("最近构建的本地镜像 %s 不可用，请确认当前 Docker 主机及镜像是否存在，或显式指定 version: %w", record.ImageID, err)
	}
	if strings.TrimSpace(id) != record.ImageID {
		return fmt.Errorf("最近构建的镜像 ID 校验失败，期望 %s，收到 %q", record.ImageID, id)
	}
	cfg.Version = record.Version
	fmt.Printf("默认选择最近一次 local 成功构建 %s，构建完成于 %s，请确认该版本已验证\n", record.Version, record.BuiltAt)
	return cfg.pushImageID(ctx, record.Source, record.ImageID)
}

// 仅从已选定的镜像 ID 生成时间标签。
func (cfg deployment) pushImageID(ctx context.Context, source, id string) error {
	image := cfg.image()
	fmt.Printf("推送源镜像 %s，固定镜像 ID %s，目标 %s\n", source, id, image)
	// 按 ID 打标签，目标已有旧标签时也以本次选中的源镜像为准。
	if err := cfg.command(ctx, "tag", id, image); err != nil {
		return err
	}
	if err := cfg.command(ctx, "push", image); err != nil {
		return err
	}
	fmt.Printf("推送完成 %s，未执行服务器部署\n", image)
	return nil
}
