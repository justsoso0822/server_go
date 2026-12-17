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
		registryClient: &http.Client{Timeout: 15 * time.Second},
	}
}

type deployment struct {
	runtimeContext
	deployConfig
	// 回滚只允许复用已有镜像。
	Rollback bool
}
