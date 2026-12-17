package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

type cleanupImageLine struct {
	ref, tag, createdAt string
	createdTS           time.Time
}

func (cfg deployConfig) imageRef(version string) string {
	return formatImageName(cfg.App.Name, cfg.Image.Registry, version)
}

func (cfg deployment) image() string {
	return cfg.imageRef(cfg.Options.Version)
}

func (cfg deployment) buildImage(ctx context.Context) error {
	buildArgs := []string{
		"build",
		"--build-arg", "APP_VERSION=" + cfg.Options.Version,
		"--build-arg", "APP_PORT=" + cfg.App.Port,
		"--build-arg", "GOPROXY=" + cfg.Build.GoProxy,
		"--build-arg", "GOSUMDB=" + cfg.Build.GoSumDB,
		"--build-arg", "GOPRIVATE=" + cfg.Build.GoPrivate,
		"-t", cfg.image(),
		"-f", cfg.Build.Dockerfile,
	}
	// 直接保存 Docker 本次构建返回的 ID，避免后续从可变标签猜测构建结果。
	if cfg.Env == "local" {
		return cfg.buildAndRecord(ctx, buildArgs)
	}
	return cfg.command(ctx, append(buildArgs, ".")...)
}

// 保留最近的镜像和正在使用的版本。
func (cfg deployment) cleanupOldImages(ctx context.Context) {
	if cfg.Release.KeepImages <= 0 {
		return
	}
	fmt.Printf("\n[cleanup] 清理旧镜像，保留最近 %d 个版本\n", cfg.Release.KeepImages)

	reference := fmt.Sprintf("%s/%s", cfg.Image.Registry, cfg.App.Name)
	output, err := cfg.output(ctx, "images",
		"--filter", fmt.Sprintf("reference=%s:*", reference),
		"--format", "{{.Repository}}:{{.Tag}}|{{.CreatedAt}}",
		"--no-trunc")
	if err != nil {
		fmt.Printf("[cleanup] 警告，列出镜像失败 %v\n", err)
		return
	}
	if output == "" {
		fmt.Println("[cleanup] 未找到镜像")
		return
	}

	var images []cleanupImageLine
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(line, "|", 2)
		if len(parts) == 2 {
			ref := parts[0]
			images = append(images, cleanupImageLine{
				ref:       ref,
				tag:       extractImageTag(ref),
				createdAt: parts[1],
				createdTS: parseDockerCreatedAt(parts[1]),
			})
		}
	}

	versions := make([]cleanupImageLine, 0, len(images))
	for _, img := range images {
		if !validVersion(img.tag) {
			continue
		}
		versions = append(versions, img)
	}
	if len(versions) == 0 {
		fmt.Println("[cleanup] 未找到带时间标签的镜像")
		return
	}

	sort.Slice(versions, func(i, j int) bool {
		ti, tj := versions[i].createdTS, versions[j].createdTS
		if ti.IsZero() != tj.IsZero() {
			return !ti.IsZero()
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		if versions[i].createdAt != versions[j].createdAt {
			return versions[i].createdAt > versions[j].createdAt
		}
		return versions[i].ref > versions[j].ref
	})

	if len(versions) <= cfg.Release.KeepImages {
		fmt.Printf("[cleanup] 共 %d 个时间版本，无需清理\n", len(versions))
		return
	}

	deleted := 0
	for _, img := range versions[cfg.Release.KeepImages:] {
		if ctx.Err() != nil {
			return
		}
		if img.tag == cfg.Options.Version {
			continue
		}
		if err := cfg.command(ctx, "rmi", img.ref); err == nil {
			fmt.Printf("[cleanup] 已删除 %s\n", img.ref)
			deleted++
		} else {
			fmt.Printf("[cleanup] 警告，删除失败 %s\n", img.ref)
		}
	}
	fmt.Printf("[cleanup] 清理完成，已删除 %d 个旧镜像\n", deleted)
}

// 返回镜像引用中的标签。
func extractImageTag(ref string) string {
	if i := strings.LastIndex(ref, ":"); i >= 0 {
		return ref[i+1:]
	}
	return ""
}

// 解析 Docker 镜像创建时间，无法解析时返回零值。
func parseDockerCreatedAt(s string) time.Time {
	s = strings.TrimSpace(s)
	layouts := []string{
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05 MST",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
