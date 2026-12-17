package main

import (
	"net/http"
	"time"
)

// 一次命令的项目目录与外部依赖，部署和测试均不修改全局状态。
type runtimeContext struct {
	root                        string
	probeClient, registryClient *http.Client
	executor                    dockerExecutor
}

func newRuntime(root string) runtimeContext {
	return runtimeContext{root: root,
		probeClient:    &http.Client{Timeout: 5 * time.Second},
		registryClient: &http.Client{Timeout: 15 * time.Second, CheckRedirect: checkRegistryRedirect},
	}
}

// executionOptions 仅在本次命令生效，版本可由参数、构建时间或本地记录确定。
type executionOptions struct {
	Version                 string
	Rollback                bool
	ForceGatewayReplacement bool
}

type deployment struct {
	runtimeContext
	deployConfig
	Options executionOptions
}
