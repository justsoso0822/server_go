package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 使用本机 TLS 服务模拟仓库和凭证交换，不读取本机 Docker 登录信息。
func TestRegistryHTTP(t *testing.T) {
	for _, tc := range []struct {
		name    string
		want    int
		failure string
	}{
		{"匿名空仓库", 0, ""}, {"授权分页", registryTagsPageSize + 1, ""}, {"拒绝令牌", 0, "拒绝认证"},
		{"令牌为空", 0, "空令牌"}, {"令牌损坏", 0, "解析仓库令牌"}, {"二次拒绝", 0, "认证失败"},
		{"无认证地址", 0, "realm"}, {"不支持的认证", 0, "仅支持 Bearer"}, {"仓库不存在", 0, "NAME_UNKNOWN"},
		{"服务异常", 0, "HTTP 503"}, {"响应损坏", 0, "/team/app 的标签响应失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 5 {
					http.Error(w, "请求过多", 500)
					return
				}
				if r.URL.Path == "/token" {
					u, p, ok := r.BasicAuth()
					if !ok || u != "fixture" || p != "demo" || r.URL.Query().Get("scope") != "repository:team/app:pull" {
						t.Error("模拟仓库令牌请求不匹配")
					}
					switch tc.name {
					case "拒绝令牌":
						w.WriteHeader(403)
					case "令牌为空":
						fmt.Fprint(w, "{}")
					case "令牌损坏":
						fmt.Fprint(w, "{")
					default:
						fmt.Fprint(w, `{"access_token":"test-token"}`)
					}
					return
				}
				if r.URL.Path != "/v2/team/app/tags/list" {
					t.Errorf("路径 %s", r.URL.Path)
				}
				switch tc.name {
				case "匿名空仓库":
					fmt.Fprint(w, `{"tags":[]}`)
					return
				case "仓库不存在":
					http.Error(w, `{"errors":[{"code":"NAME_UNKNOWN"}]}`, 404)
					return
				case "服务异常":
					w.WriteHeader(503)
					return
				case "响应损坏":
					fmt.Fprint(w, "{")
					return
				}
				if tc.name == "二次拒绝" || r.Header.Get("Authorization") != "Bearer test-token" {
					challenge := fmt.Sprintf(`Bearer realm="https://%s/token",service="demo"`, r.Host)
					if tc.name == "无认证地址" {
						challenge = `Bearer service="demo"`
					}
					if tc.name == "不支持的认证" {
						challenge = `Basic realm="demo"`
					}
					w.Header().Set("WWW-Authenticate", challenge)
					w.WriteHeader(401)
					return
				}
				if r.URL.Query().Get("last") == "last+one" {
					fmt.Fprint(w, `{"tags":["v2"]}`)
					return
				}
				tags := make([]string, registryTagsPageSize)
				for i := range tags {
					tags[i] = fmt.Sprintf("v1.0.%d", i)
				}
				tags[len(tags)-1] = "last+one"
				json.NewEncoder(w).Encode(map[string]any{"tags": tags})
			}))
			defer server.Close()
			runtime := runtimeContext{registryClient: server.Client()}
			runtime.registryClient.Timeout = 3 * time.Second
			tags, err := runtime.fetchRegistryTags(t.Context(), strings.TrimPrefix(server.URL, "https://"), "team/app", registryCredentials{"fixture", "demo"})
			if len(tags) != tc.want || (tc.failure == "" && err != nil) || (tc.failure != "" && (err == nil || !strings.Contains(err.Error(), tc.failure))) {
				t.Fatalf("返回 %d 个标签，错误 %v", len(tags), err)
			}
			if tc.name == "授权分页" && (calls.Load() != 4 || tags[len(tags)-1] != "v2") {
				t.Fatal("令牌复用或翻页失败")
			}
		})
	}
}

func TestRegistryLoginSources(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("IMAGE_REGISTRY_USERNAME", "")
	t.Setenv("IMAGE_REGISTRY_PASSWORD", "")
	t.Setenv("PATH", dir)
	const host = "registry.invalid"
	check := func(raw string, want registryCredentials) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := resolveRegistryCredentials(t.Context(), nil, host); err != nil || got != want {
			t.Fatal("Docker 模拟凭证匹配错误")
		}
	}
	empty := registryCredentials{}
	check("{", empty)
	check(`{"auths":{"other.invalid":{"username":"other"}}}`, empty)
	check(`{"credHelpers":{"registry.invalid":"missing"}}`, empty)
	check(`{"auths":{"https://registry.invalid/":{"username":"user","password":"pwd"}}}`, registryCredentials{"user", "pwd"})
	for _, auth := range []string{"", "!", "bm8="} {
		check(fmt.Sprintf(`{"auths":{"registry.invalid":{"auth":%q}}}`, auth), empty)
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		check(fmt.Sprintf(`{"auths":{"registry.invalid":{"auth":%q}}}`, enc.EncodeToString([]byte("user:a:b"))), registryCredentials{"user", "a:b"})
	}
	t.Setenv("IMAGE_REGISTRY_USERNAME", "env")
	t.Setenv("IMAGE_REGISTRY_PASSWORD", "pwd")
	fromEnv, err := resolveRegistryCredentials(t.Context(), nil, host)
	fromFile, fileErr := resolveRegistryCredentials(t.Context(), map[string]string{"IMAGE_REGISTRY_USERNAME": "file", "IMAGE_REGISTRY_PASSWORD": "pwd"}, host)
	if err != nil || fileErr != nil || fromEnv != (registryCredentials{"env", "pwd"}) || fromFile != (registryCredentials{"file", "pwd"}) {
		t.Fatal("仓库凭证优先级有误")
	}
}

func TestListTagsCLI(t *testing.T) {
	t.Parallel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/team/demo/tags/list" {
			t.Error("查询仓库路径错误", r.URL.Path)
		}
		fmt.Fprint(w, `{"tags":["latest","v2.0.0","v1.9.2"]}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	rt := newRuntime(dir)
	rt.registryClient = server.Client()
	env := "APP_NAME=demo\nIMAGE_REGISTRY=" + server.URL + "/team\nIMAGE_REGISTRY_USERNAME=fixture\nIMAGE_REGISTRY_PASSWORD=demo\n"
	if err := os.WriteFile(filepath.Join(dir, ".env.test"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rt.run(t.Context(), []string{"tags", "test"}); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryTagOrder(t *testing.T) {
	tags := []string{"latest", "v1.9.0", "v1.10.0", "v1.11.0-rc1", "2026-12-17-14-05-30", "2026-12-17-14-05-29", "alpha"}
	sortImageTags(tags)
	want := []string{"2026-12-17-14-05-29", "2026-12-17-14-05-30", "alpha", "v1.10.0", "v1.11.0-rc1", "v1.9.0", "latest"}
	if !slices.Equal(tags, want) {
		t.Fatal(tags)
	}
	for _, a := range tags {
		for _, b := range tags {
			for _, c := range tags {
				if compareImageTags(a, b) < 0 && compareImageTags(b, c) < 0 && compareImageTags(a, c) >= 0 {
					t.Fatalf("标签比较不满足传递性 %q %q %q", a, b, c)
				}
			}
		}
	}
}

func TestRegistryCancellation(t *testing.T) {
	for _, token := range []bool{false, true} {
		t.Run(fmt.Sprintf("令牌交换=%t", token), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if token && r.URL.Path != "/token" {
					w.Header().Set("WWW-Authenticate", fmt.Sprintf("Bearer realm=\"https://%s/token\"", r.Host))
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				cancel()
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
					t.Error("仓库请求未响应取消")
				}
			}))
			defer server.Close()
			rt := runtimeContext{registryClient: server.Client()}
			_, err := rt.fetchRegistryTags(ctx, strings.TrimPrefix(server.URL, "https://"), "team/app", registryCredentials{})
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := dockerCredentialHelper(ctx, "fixture", "registry.invalid"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
