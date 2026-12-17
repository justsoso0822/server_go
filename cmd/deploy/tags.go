package main

import (
	"fmt"
	"sort"
	"strings"
)

// 列出远程镜像仓库中该环境的全部 tag，用于部署前确认可用的版本号。
// 仓库地址来自 .env.<env> 的 IMAGE_REGISTRY，镜像名来自 APP_NAME。
func listTags() {
	env, _ := parseArgs()
	cfg := must(loadImageConfig(env))
	envVars, appName, registry := cfg.FileVars, cfg.AppName, cfg.Registry
	host, repository := splitImageRepository(registry, appName)

	fmt.Printf("=== Image Tags ===\n")
	fmt.Printf("Environment: %s\n", env)
	fmt.Printf("Repository: %s/%s\n\n", registry, appName)

	creds := resolveRegistryCredentials(envVars, host)
	imageTags, err := cliRuntime.fetchRegistryTags(host, repository, creds)
	if err != nil {
		panic(err)
	}
	if len(imageTags) == 0 {
		fmt.Println("No tags found")
		return
	}

	sortImageTags(imageTags)
	fmt.Printf("Tags (%d):\n", len(imageTags))
	for _, tag := range imageTags {
		fmt.Printf("  %s\n", tag)
	}
}

// 把 registry 和镜像名拆成 Registry API 需要的 host 与 repository。
// 例如 ccr.ccs.tencentyun.com/justsoso-test + server-go
// -> host=ccr.ccs.tencentyun.com, repository=justsoso-test/server-go。
//
// registry 正常情况下已由 registryConfig 归一化，这里再兜底一次，
// 确保与 build / push 使用完全相同的地址语义。
func splitImageRepository(registry, appName string) (string, string) {
	if normalized, err := normalizeRegistry(registry); err == nil {
		registry = normalized
	}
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
