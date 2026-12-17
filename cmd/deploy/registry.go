package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// 查询仓库时每页读取的标签数。
const registryTagsPageSize = 1000

// 通过 Docker Registry V2 API 拉取仓库的全部 tag。
// 首次请求返回 401 时按 WWW-Authenticate 挑战获取 Bearer token 后重试；
// 公开仓库可匿名访问，私有仓库需要 docker login 凭证或 IMAGE_REGISTRY_USERNAME/PASSWORD。
func (runtime *runtimeContext) fetchRegistryTags(ctx context.Context, host, repository string, creds registryCredentials) ([]string, error) {
	baseURL := "https://" + host
	var token string
	var allTags []string
	last := ""
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pageURL := registryTagsURL(baseURL, repository, last)
		resp, err := runtime.doRegistryGet(ctx, pageURL, token)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode == http.StatusUnauthorized {
			resp.Body.Close()
			token, err = runtime.requestRegistryToken(ctx, host, repository, creds, resp)
			if err != nil {
				return nil, err
			}
			resp, err = runtime.doRegistryGet(ctx, pageURL, token)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode == http.StatusUnauthorized {
				resp.Body.Close()
				return nil, fmt.Errorf("仓库 %s/%s 认证失败，请运行 'docker login %s' 或设置 IMAGE_REGISTRY_USERNAME/IMAGE_REGISTRY_PASSWORD", host, repository, host)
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
			return nil, fmt.Errorf("解析 %s/%s 的标签响应失败: %w", host, repository, err)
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
		return fmt.Errorf(`在 %s 上找不到仓库 %q (HTTP 404%s)
请检查是否已推送过该镜像、.env.<env> 的 IMAGE_REGISTRY 命名空间是否正确，以及 docker login 账号是否有访问权限。
也可通过 IMAGE_REGISTRY_USERNAME 和 IMAGE_REGISTRY_PASSWORD 指定仓库账号。
仓库响应 %s`, host, repository, code, body)
	}
	return fmt.Errorf("查询 %s/%s 的标签失败: HTTP %d: %s", host, repository, statusCode, body)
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
func (runtime *runtimeContext) doRegistryGet(ctx context.Context, requestURL, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("创建仓库请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := runtime.registryClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", requestURL, err)
	}
	return resp, nil
}

// 按 Registry 的 WWW-Authenticate 挑战获取访问 token。
// 挑战形如：Bearer realm="https://...",service="...",scope="repository:ns/img:pull"。
func (runtime *runtimeContext) requestRegistryToken(ctx context.Context, host, repository string, creds registryCredentials, challengeResp *http.Response) (string, error) {
	scheme, params := parseRegistryAuthChallenge(challengeResp.Header.Get("WWW-Authenticate"))
	if !strings.EqualFold(scheme, "Bearer") {
		return "", fmt.Errorf("仓库 %s 要求 %q 认证，目前仅支持 Bearer", host, scheme)
	}
	realm := params["realm"]
	if realm == "" {
		return "", fmt.Errorf("仓库 %s 未提供认证地址 realm", host)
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

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm+"?"+query.Encode(), nil)
	if err != nil {
		return "", fmt.Errorf("创建仓库令牌请求失败: %w", err)
	}
	if !creds.empty() {
		req.SetBasicAuth(creds.username, creds.password)
	}
	resp, err := runtime.registryClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求仓库令牌失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", fmt.Errorf("仓库 %s 拒绝认证，请运行 'docker login %s' 或设置 IMAGE_REGISTRY_USERNAME/IMAGE_REGISTRY_PASSWORD", host, host)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("请求仓库令牌失败: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("解析仓库令牌响应失败: %w", err)
	}
	token := payload.Token
	if token == "" {
		token = payload.AccessToken
	}
	if token == "" {
		return "", fmt.Errorf("仓库 %s 返回空令牌", host)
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
