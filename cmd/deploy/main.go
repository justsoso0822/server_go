package main

import (
	"fmt"
	"os"
)

// deployment 负责一次发布的运行状态和 Docker 操作。
type deployment struct {
	runtime *runtimeContext
	deployConfig
	// 每次部署可独立提供 Docker 执行器，默认使用本机 Docker CLI。
	executor dockerExecutor
	// 回滚只允许复用已有镜像。
	Rollback bool
	// 新路由优先级高于当前实例。
	Priority int
}

// 顶层 recover：打印错误后退出，资源由各操作的 defer 释放。
func main() {
	defer func() {
		if r := recover(); r != nil {
			if ue, ok := r.(*usageError); ok {
				fmt.Println(ue.message)
				printUsage()
			} else {
				fmt.Fprintf(os.Stderr, "%v\n", r)
			}
			os.Exit(1)
		}
	}()
	run()
}

type usageError struct {
	message string
}

func (e *usageError) Error() string {
	return e.message
}
