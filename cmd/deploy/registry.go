package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// 查询仓库时每页读取的标签数。
const registryTagsPageSize = 1000

func checkRegistryRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("仓库重定向次数过多")
	}
	if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("拒绝将 HTTPS 仓库请求重定向至明文地址")
	}
	return nil
}

// 通过 Docker Registry V2 API 拉取仓库的全部 tag。
// 首次请求返回 401 时按 WWW-Authenticate 挑战获取 Bearer token 后重试；
// 公开仓库可匿名访问，私有仓库需要 docker login 凭证或 IMAGE_REGISTRY_USERNAME/PASSWORD。
func (runtime runtimeContext) fetchRegistryTags(ctx context.Context, scheme, host, repository string, creds registryCredentials) ([]string, error) {
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("仓库协议 %q 无效", scheme)
	}
	baseURL := scheme + "://" + host
	var token string
	var allTags []string
	pageURL := registryTagsURL(baseURL, repository, "")
	seenPages := make(map[string]struct{})
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, exists := seenPages[pageURL]; exists {
			return nil, fmt.Errorf("仓库标签分页链接重复，已停止查询")
		}
		seenPages[pageURL] = struct{}{}
		resp, err := runtime.doRegistryGet(ctx, pageURL, token)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode == http.StatusUnauthorized {
			resp.Body.Close()
			if scheme != "https" {
				return nil, fmt.Errorf("明文 HTTP 仓库只支持匿名查询，请改用 HTTPS 后认证")
			}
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
			Tags []string `json:"tags"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("解析 %s/%s 的标签响应失败: %w", host, repository, err)
		}
		resp.Body.Close()

		allTags = append(allTags, payload.Tags...)
		nextLink, err := registryNextLink(resp.Header.Values("Link"))
		if err != nil {
			return nil, err
		}
		if nextLink != "" {
			pageURL, err = resolveRegistryNextLink(pageURL, nextLink)
			if err != nil {
				return nil, err
			}
			continue
		}
		// 兼容未提供 Link、仅支持 last 游标的仓库。
		if len(payload.Tags) < registryTagsPageSize {
			break
		}
		pageURL = registryTagsURL(baseURL, repository, payload.Tags[len(payload.Tags)-1])
	}
	return allTags, nil
}

func registryNextLink(values []string) (string, error) {
	var next string
	for _, value := range values {
		for _, item := range splitRegistryLinkValues(value) {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			link, ok := strings.CutPrefix(item, "<")
			target, params, closed := strings.Cut(link, ">")
			if !ok || !closed {
				return "", fmt.Errorf("仓库返回的 Link 响应头格式无效")
			}
			// 使用标准库解析分号参数，避免把引号内的分号误认成参数分隔符。
			_, attrs, err := mime.ParseMediaType("link" + params)
			if err != nil {
				return "", fmt.Errorf("仓库返回的 Link 参数无效: %w", err)
			}
			for _, rel := range strings.Fields(attrs["rel"]) {
				if !strings.EqualFold(rel, "next") {
					continue
				}
				if next != "" || strings.TrimSpace(target) == "" {
					return "", fmt.Errorf("仓库返回了重复或空的 next 链接")
				}
				next = target
			}
		}
	}
	return next, nil
}

func splitRegistryLinkValues(header string) []string {
	var values []string
	start := 0
	inAngle, inQuote, escaped := false, false, false
	for i, char := range header {
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' && inQuote {
			escaped = true
			continue
		}
		switch char {
		case '<':
			if !inQuote {
				inAngle = true
			}
		case '>':
			if !inQuote {
				inAngle = false
			}
		case '"':
			if !inAngle {
				inQuote = !inQuote
			}
		case ',':
			if !inAngle && !inQuote {
				values = append(values, header[start:i])
				start = i + 1
			}
		}
	}
	return append(values, header[start:])
}

func resolveRegistryNextLink(pageURL, target string) (string, error) {
	current, err := url.Parse(pageURL)
	if err != nil {
		return "", fmt.Errorf("仓库分页地址无效: %w", err)
	}
	next, err := current.Parse(target)
	if err != nil {
		return "", fmt.Errorf("仓库 next 链接无效: %w", err)
	}
	if next.Scheme != current.Scheme || !strings.EqualFold(next.Host, current.Host) || next.User != nil || next.EscapedPath() != current.EscapedPath() || next.Fragment != "" {
		return "", fmt.Errorf("分页链接超出当前仓库范围，已拒绝请求")
	}
	return next.String(), nil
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
func (runtime runtimeContext) doRegistryGet(ctx context.Context, requestURL, token string) (*http.Response, error) {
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
func (runtime runtimeContext) requestRegistryToken(ctx context.Context, host, repository string, creds registryCredentials, challengeResp *http.Response) (string, error) {
	scheme, params := parseRegistryAuthChallenge(challengeResp.Header.Get("WWW-Authenticate"))
	if !strings.EqualFold(scheme, "Bearer") {
		return "", fmt.Errorf("仓库 %s 要求 %q 认证，目前仅支持 Bearer", host, scheme)
	}
	realm := params["realm"]
	if realm == "" {
		return "", fmt.Errorf("仓库 %s 未提供认证地址 realm", host)
	}

	authURL, err := url.Parse(realm)
	if err != nil || authURL.Scheme != "https" || authURL.Host == "" || authURL.User != nil {
		return "", fmt.Errorf("仓库 %s 的认证地址必须是有效的 HTTPS 地址", host)
	}
	query := authURL.Query()
	if service := params["service"]; service != "" {
		query.Set("service", service)
	}
	scope := params["scope"]
	if scope == "" {
		scope = fmt.Sprintf("repository:%s:pull", repository)
	}
	query.Set("scope", scope)

	authURL.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authURL.String(), nil)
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
