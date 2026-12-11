// 本文件实现 `tags` 子命令：通过 Docker Registry V2 API 查询远程仓库的 tag 列表。
// 配置直接复用 main.go 的 parseArgs / loadEnv / resolveConfig / defaultRegistry，
// 不重复定义应用名和仓库映射，运行方式与其它子命令一致：go run ./cmd/deploy tags <env>。
//
// 认证流程：首次请求 401 → 解析 WWW-Authenticate 挑战 → 请求 token → 带 Bearer token 重试。
// 凭证来源：IMAGE_REGISTRY_USERNAME/PASSWORD（.env 或进程环境变量）> docker login 凭证。

package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// registryTagsPageSize 查询远程仓库 tag 列表时每页请求的数量。
const registryTagsPageSize = 1000

// 查询镜像仓库 tag 使用的 HTTP 客户端，需要跨公网访问 TCR，超时比本地探测放宽。
var registryHTTPClient = &http.Client{Timeout: 15 * time.Second}

// 列出远程镜像仓库中该环境的全部 tag，用于部署前确认可用的版本号。
// 仓库地址来自 .env.<env> 的 IMAGE_REGISTRY，镜像名来自 APP_NAME。
func listTags() {
	env, _ := parseArgs()
	if len(os.Args) > 3 {
		panic(&usageError{message: fmt.Sprintf("'tags' accepts exactly one environment argument, got: %s", strings.Join(os.Args[2:], " "))})
	}
	if env == "" {
		panic(&usageError{message: "Error: environment required"})
	}

	envFile := projectPath(fmt.Sprintf(".env.%s", env))
	if _, err := os.Stat(envFile); os.IsNotExist(err) {
		panic(fmt.Errorf("environment file not found: %s", envFile))
	} else if err != nil {
		panic(fmt.Errorf("inspect environment file %s: %w", envFile, err))
	}

	envVars := loadEnv(envFile)
	appName := resolveConfig(envVars, "APP_NAME", defaultAppName)
	registry := registryConfig(envVars, env)
	host, repository := splitImageRepository(registry, appName)

	fmt.Printf("=== Image Tags ===\n")
	fmt.Printf("Environment: %s\n", env)
	fmt.Printf("Repository: %s/%s\n\n", registry, appName)

	creds := resolveRegistryCredentials(envVars, host)
	imageTags, err := fetchRegistryTags(host, repository, creds)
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
	ref := registry + "/" + appName
	if idx := strings.Index(ref, "/"); idx >= 0 {
		return ref[:idx], ref[idx+1:]
	}
	return ref, appName
}

// 通过 Docker Registry V2 API 拉取仓库的全部 tag。
// 首次请求返回 401 时按 WWW-Authenticate 挑战获取 Bearer token 后重试；
// 公开仓库可匿名访问，私有仓库需要 docker login 凭证或 IMAGE_REGISTRY_USERNAME/PASSWORD。
func fetchRegistryTags(host, repository string, creds registryCredentials) ([]string, error) {
	baseURL := "https://" + host
	var token string
	var allTags []string
	last := ""
	for {
		pageURL := registryTagsURL(baseURL, repository, last)
		resp, err := doRegistryGet(pageURL, token)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode == http.StatusUnauthorized {
			resp.Body.Close()
			token, err = requestRegistryToken(host, repository, creds, resp)
			if err != nil {
				return nil, err
			}
			resp, err = doRegistryGet(pageURL, token)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode == http.StatusUnauthorized {
				resp.Body.Close()
				return nil, fmt.Errorf("registry authentication failed for %s/%s: run 'docker login %s' or set IMAGE_REGISTRY_USERNAME/IMAGE_REGISTRY_PASSWORD", host, repository, host)
			}
		}

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			resp.Body.Close()
			return nil, registryStatusError(host, repository, resp.StatusCode, strings.TrimSpace(string(body)))
		}

		var payload struct {
			Name string   `json:"name"`
			Tags []string `json:"tags"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("parse tags response for %s/%s: %w", host, repository, err)
		}
		resp.Body.Close()

		allTags = append(allTags, payload.Tags...)
		if len(payload.Tags) < registryTagsPageSize {
			break
		}
		nextLast := payload.Tags[len(payload.Tags)-1]
		if nextLast == last {
			break
		}
		last = nextLast
	}
	return allTags, nil
}

// 把 Registry API 的非 200 响应翻译成可操作的错误信息。
// 404 NAME_UNKNOWN 表示当前账号下看不到该仓库：可能从未 push、IMAGE_REGISTRY 配错，
// 或凭证属于另一个账号、无权访问这个命名空间。
func registryStatusError(host, repository string, statusCode int, body string) error {
	if statusCode == http.StatusNotFound {
		code := registryErrorCode(body)
		if code != "" {
			code = " " + code
		}
		return fmt.Errorf(`repository %q was not found on %s (HTTP 404%s)

Possible causes:
  1. The image has never been pushed to this repository.
     Push it first: go run ./cmd/deploy build <env> version=xxx
                    go run ./cmd/deploy push <env> version=xxx
  2. IMAGE_REGISTRY in .env.<env> points to the wrong namespace.
  3. The current docker login credentials belong to another account and cannot see this namespace.
     Set IMAGE_REGISTRY_USERNAME/IMAGE_REGISTRY_PASSWORD for the account that owns it.

Registry response: %s`, repository, host, code, body)
	}
	return fmt.Errorf("list tags for %s/%s: HTTP %d: %s", host, repository, statusCode, body)
}

// 从 Registry 错误响应里提取错误码（如 NAME_UNKNOWN），提取失败时返回空串。
func registryErrorCode(body string) string {
	var payload struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil || len(payload.Errors) == 0 {
		return ""
	}
	return payload.Errors[0].Code
}

// 拼接单页 tag 列表的请求地址；last 用于翻页，为空表示第一页。
func registryTagsURL(baseURL, repository, last string) string {
	pageURL := fmt.Sprintf("%s/v2/%s/tags/list?n=%d", baseURL, repository, registryTagsPageSize)
	if last != "" {
		pageURL += "&last=" + url.QueryEscape(last)
	}
	return pageURL
}

// 发送一次 Registry API GET 请求，携带可选的 Bearer token。
func doRegistryGet(requestURL, token string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build registry request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := registryHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request %s: %w", requestURL, err)
	}
	return resp, nil
}

// 按 Registry 的 WWW-Authenticate 挑战获取访问 token。
// 挑战形如：Bearer realm="https://...",service="...",scope="repository:ns/img:pull"。
func requestRegistryToken(host, repository string, creds registryCredentials, challengeResp *http.Response) (string, error) {
	scheme, params := parseRegistryAuthChallenge(challengeResp.Header.Get("WWW-Authenticate"))
	if !strings.EqualFold(scheme, "Bearer") {
		return "", fmt.Errorf("registry %s requires %q authentication, only Bearer is supported", host, scheme)
	}
	realm := params["realm"]
	if realm == "" {
		return "", fmt.Errorf("registry %s did not provide an authentication realm", host)
	}

	query := url.Values{}
	if service := params["service"]; service != "" {
		query.Set("service", service)
	}
	scope := params["scope"]
	if scope == "" {
		scope = fmt.Sprintf("repository:%s:pull", repository)
	}
	query.Set("scope", scope)

	req, err := http.NewRequest(http.MethodGet, realm+"?"+query.Encode(), nil)
	if err != nil {
		return "", fmt.Errorf("build registry token request: %w", err)
	}
	if !creds.empty() {
		req.SetBasicAuth(creds.username, creds.password)
	}
	resp, err := registryHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request registry token: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", fmt.Errorf("registry authentication rejected for %s: run 'docker login %s' or set IMAGE_REGISTRY_USERNAME/IMAGE_REGISTRY_PASSWORD", host, host)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("request registry token: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("parse registry token response: %w", err)
	}
	token := payload.Token
	if token == "" {
		token = payload.AccessToken
	}
	if token == "" {
		return "", fmt.Errorf("registry %s returned an empty token", host)
	}
	return token, nil
}

// 解析 WWW-Authenticate 挑战头的 scheme 和参数。
func parseRegistryAuthChallenge(header string) (string, map[string]string) {
	params := make(map[string]string)
	header = strings.TrimSpace(header)
	if header == "" {
		return "", params
	}
	parts := strings.SplitN(header, " ", 2)
	scheme := parts[0]
	if len(parts) < 2 {
		return scheme, params
	}

	rest := parts[1]
	for {
		rest = strings.TrimLeft(rest, " ,")
		if rest == "" {
			break
		}
		eq := strings.Index(rest, "=")
		if eq < 0 {
			break
		}
		key := strings.TrimSpace(rest[:eq])
		rest = rest[eq+1:]

		var value string
		if strings.HasPrefix(rest, `"`) {
			end := strings.Index(rest[1:], `"`)
			if end < 0 {
				break
			}
			value = rest[1 : end+1]
			rest = rest[end+2:]
		} else {
			end := strings.Index(rest, ",")
			if end < 0 {
				value = rest
				rest = ""
			} else {
				value = rest[:end]
				rest = rest[end+1:]
			}
		}
		params[key] = value
	}
	return scheme, params
}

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

// 对 tag 就地排序：版本号从小到大，latest 固定排在最后。
func sortImageTags(tags []string) {
	sort.SliceStable(tags, func(i, j int) bool {
		return compareImageTags(tags[i], tags[j]) < 0
	})
}

// 比较两个 tag：latest 最大；两边都是 vX.Y.Z 时按数值比较（v1.10.0 排在 v1.9.0 之后）；
// 其余按字符串比较。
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
	aMajor, aMinor, aPatch, aOK := parseSemverTag(a)
	bMajor, bMinor, bPatch, bOK := parseSemverTag(b)
	if aOK && bOK {
		if aMajor != bMajor {
			return compareInt(aMajor, bMajor)
		}
		if aMinor != bMinor {
			return compareInt(aMinor, bMinor)
		}
		return compareInt(aPatch, bPatch)
	}
	return strings.Compare(a, b)
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// 解析 vX.Y.Z 形式的 tag（v 前缀可省略），失败返回 false。
func parseSemverTag(tag string) (int, int, int, bool) {
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	numbers := make([]int, 3)
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return 0, 0, 0, false
		}
		numbers[i] = n
	}
	return numbers[0], numbers[1], numbers[2], true
}
