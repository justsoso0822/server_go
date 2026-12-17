package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

// 中断只阻止后续写操作。让当前 Docker 命令及其插件正常结束，再进行恢复并释放锁。
func operationContext(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-signals:
			fmt.Fprintln(os.Stderr, "收到中断信号，将取消查询并等待已启动的 Docker 写操作完成，请勿删除锁文件")
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { signal.Stop(signals); cancel() }
}

func (rt runtimeContext) withLock(ctx context.Context, env string, run func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := lockDeployment(rt.projectPath(".deploy." + env + ".lock"))
	if err != nil {
		return err
	}
	defer f.Close()
	return run(ctx)
}
