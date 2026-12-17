package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
func resolveRegistryCredentials(envVars map[string]string, host string) registryCredentials {
	username := resolveConfig(envVars, "IMAGE_REGISTRY_USERNAME", "")
	if username != "" {
		return registryCredentials{
			username: username,
			password: resolveConfig(envVars, "IMAGE_REGISTRY_PASSWORD", ""),
		}
	}
	return dockerLoginCredentials(host)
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
func dockerLoginCredentials(host string) registryCredentials {
	configPath := dockerConfigPath()
	if configPath == "" {
		return registryCredentials{}
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return registryCredentials{}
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
		return registryCredentials{}
	}

	for key, entry := range config.Auths {
		if !sameRegistryHost(key, host) {
			continue
		}
		if entry.Username != "" {
			return registryCredentials{username: entry.Username, password: entry.Password}
		}
		if username, password, ok := decodeDockerAuth(entry.Auth); ok {
			return registryCredentials{username: username, password: password}
		}
	}

	helper := ""
	for key, value := range config.CredHelpers {
		if sameRegistryHost(key, host) {
			helper = value
			break
		}
	}
	if helper == "" {
		helper = config.CredsStore
	}
	if helper == "" {
		return registryCredentials{}
	}
	return dockerCredentialHelper(helper, host)
}

// 比较 docker config 中的仓库键与目标 host，兼容带协议前缀和末尾斜杠的写法。
func sameRegistryHost(configKey, host string) bool {
	normalized := strings.TrimPrefix(configKey, "https://")
	normalized = strings.TrimPrefix(normalized, "http://")
	normalized = strings.TrimSuffix(normalized, "/")
	return normalized == host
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

// 调用 docker-credential-<helper> get 读取凭证助手保存的用户名密码。
// identity token（用户名为 <token>）无法用于 Basic Auth，按无凭证处理。
func dockerCredentialHelper(helper, host string) registryCredentials {
	cmd := exec.Command("docker-credential-"+helper, "get")
	cmd.Stdin = strings.NewReader(host)
	output, err := cmd.Output()
	if err != nil {
		return registryCredentials{}
	}
	var payload struct {
		Username string `json:"Username"`
		Secret   string `json:"Secret"`
	}
	if err := json.Unmarshal(output, &payload); err != nil {
		return registryCredentials{}
	}
	if payload.Username == "" || payload.Username == "<token>" {
		return registryCredentials{}
	}
	return registryCredentials{username: payload.Username, password: payload.Secret}
}
