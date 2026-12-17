package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// 列出远程镜像仓库中该环境的全部 tag，用于部署前确认可用的版本号。
// 仓库地址来自 .env.<env> 的 IMAGE_REGISTRY，镜像名来自 APP_NAME。
func (cfg deployment) listTags(ctx context.Context) error {
	// 包括凭证助手、令牌交换及所有分页，避免持续翻页无限等待。
	const queryTimeout = time.Minute
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	host, repository := splitImageRepository(cfg.Image.Registry, cfg.App.Name)
	fmt.Printf("环境 %s，镜像仓库 %s/%s\n", cfg.Env, cfg.Image.Registry, cfg.App.Name)
	var creds registryCredentials
	if cfg.Image.RegistryScheme == "https" {
		var err error
		creds, err = resolveRegistryCredentials(ctx, cfg.FileVars, host)
		if err != nil {
			return err
		}
	}
	tags, err := cfg.fetchRegistryTags(ctx, cfg.Image.RegistryScheme, host, repository, creds)
	if err != nil {
		return err
	}
	if len(tags) == 0 {
		fmt.Println("未找到标签")
		return nil
	}
	sortImageTags(tags)
	fmt.Printf("共 %d 个标签\n", len(tags))
	for _, tag := range tags {
		fmt.Printf("  %s\n", tag)
	}
	return nil
}

// registry 已由配置层归一化并校验。
func splitImageRepository(registry, appName string) (string, string) {
	host, namespace, _ := strings.Cut(registry, "/")
	if namespace == "" {
		return host, appName
	}
	return host, namespace + "/" + appName
}

// 时间标签按字典序即为时间顺序。历史自定义标签也使用同一比较规则。
func sortImageTags(tags []string) {
	sort.SliceStable(tags, func(i, j int) bool { return compareImageTags(tags[i], tags[j]) < 0 })
}

func compareImageTags(a, b string) int {
	if a == b {
		return 0
	}
	if a == "latest" {
		return 1
	}
	if b == "latest" {
		return -1
	}
	return strings.Compare(a, b)
}
