package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// registryCredentials 是访问私有仓库所需的用户名和密码。
type registryCredentials struct {
	username string
	password string
}

func (c registryCredentials) empty() bool {
	return c.username == ""
}

// 按「.env.<env> 或进程环境变量 > docker login 凭证」的顺序解析仓库凭证。
func resolveRegistryCredentials(ctx context.Context, envVars map[string]string, host string) (registryCredentials, error) {
	username := resolveConfig(envVars, "IMAGE_REGISTRY_USERNAME", "")
	if username != "" {
		return registryCredentials{
			username: username,
			password: resolveConfig(envVars, "IMAGE_REGISTRY_PASSWORD", ""),
		}, nil
	}
	return dockerLoginCredentials(ctx, host)
}

// 返回 docker CLI 配置文件路径，优先使用 DOCKER_CONFIG，其次 ~/.docker/config.json。
func dockerConfigPath() string {
	if dir := strings.TrimSpace(os.Getenv("DOCKER_CONFIG")); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".docker", "config.json")
}

// 读取 docker login 保存的凭证，支持 config.json 内嵌 auth 和 credential helper 两种形式。
// 凭证不可用时降级为匿名查询，但损坏与缺失必须给出提示，避免把配置问题误报成认证失败。
func dockerLoginCredentials(ctx context.Context, host string) (registryCredentials, error) {
	configPath := dockerConfigPath()
	if configPath == "" {
		return registryCredentials{}, nil
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			warnCredentialFallback("读取 Docker 凭证文件 %s 失败", configPath, err)
		}
		return registryCredentials{}, nil
	}

	var config struct {
		Auths map[string]struct {
			Auth     string `json:"auth"`
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"auths"`
		CredsStore  string            `json:"credsStore"`
		CredHelpers map[string]string `json:"credHelpers"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		warnCredentialFallback("Docker 凭证文件 %s 不是合法 JSON", configPath, err)
		return registryCredentials{}, nil
	}

	// 配置了凭证助手时，旧 auths 可能仍有已失效的账号。仓库专用助手优先于全局助手。
	helper := config.CredsStore
	for key, value := range config.CredHelpers {
		if value != "" && sameRegistryHost(key, host) {
			helper = value
			break
		}
	}
	if helper != "" {
		return dockerCredentialHelper(ctx, helper, host)
	}
	for key, entry := range config.Auths {
		if !sameRegistryHost(key, host) {
			continue
		}
		if entry.Username != "" {
			return registryCredentials{username: entry.Username, password: entry.Password}, nil
		}
		if username, password, ok := decodeDockerAuth(entry.Auth); ok {
			return registryCredentials{username: username, password: password}, nil
		}
	}

	return registryCredentials{}, nil
}

// 比较 docker config 中的仓库键与目标 host，兼容带协议前缀和末尾斜杠的写法。
func sameRegistryHost(configKey, host string) bool {
	return trimRegistryAddress(configKey) == host
}

// 解码 docker config 里的 base64 "user:password"。
func decodeDockerAuth(encoded string) (string, string, bool) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(encoded)
		if err != nil {
			return "", "", false
		}
	}
	parts := strings.SplitN(string(decoded), ":", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// 凭证降级只影响查询能力，不阻断命令，因此提示写 stderr 而非返回错误。
func warnCredentialFallback(format, path string, err error) {
	fmt.Fprintf(os.Stderr, "警告："+format+"，按无凭证继续查询: %v\n", path, err)
}

// 调用 docker-credential-<helper> get 读取凭证助手保存的用户名密码。
// identity token（用户名为 <token>）无法用于 Basic Auth，按无凭证处理。
func dockerCredentialHelper(ctx context.Context, helper, host string) (registryCredentials, error) {
	const helperTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker-credential-"+helper, "get")
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(host)
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return registryCredentials{}, fmt.Errorf("读取 Docker 仓库凭证失败: %w", ctx.Err())
	}
	if err != nil {
		warnCredentialFallback("凭证助手 docker-credential-%s 执行失败", helper, err)
		return registryCredentials{}, nil
	}
	var payload struct {
		Username string `json:"Username"`
		Secret   string `json:"Secret"`
	}
	if err := json.Unmarshal(output, &payload); err != nil {
		warnCredentialFallback("凭证助手 docker-credential-%s 输出不是合法 JSON", helper, err)
		return registryCredentials{}, nil
	}
	if payload.Username == "" || payload.Username == "<token>" {
		return registryCredentials{}, nil
	}
	return registryCredentials{username: payload.Username, password: payload.Secret}, nil
}
