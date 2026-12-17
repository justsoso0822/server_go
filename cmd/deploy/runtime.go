package main

import (
	"net/http"
	"time"
)

// runtimeContext 保存命令的工作目录和网络边界，测试可为每个部署独立提供。
type runtimeContext struct {
	root           string
	probeClient    *http.Client
	registryClient *http.Client
}

// cliRuntime 仅作为命令行入口的默认运行上下文。
var cliRuntime = runtimeContext{
	probeClient:    &http.Client{Timeout: 5 * time.Second},
	registryClient: &http.Client{Timeout: 15 * time.Second},
}

func (cfg deployment) runtimeContext() *runtimeContext {
	if cfg.runtime != nil {
		return cfg.runtime
	}
	return &cliRuntime
}
