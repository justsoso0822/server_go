package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// 中断只阻止后续写操作。让当前 Docker 命令及其插件正常结束，再进行恢复并释放锁。
func beginOperation(env string) (context.Context, func()) {
	release := acquireDeployLock(env)
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-signals:
			fmt.Fprintln(os.Stderr, "收到中断信号，等待当前 Docker 操作完成后安全退出，请勿删除锁文件")
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { signal.Stop(signals); cancel(); release() }
}

// 使用管道转发输出，避免只等到 docker.exe 退出就丢下仍持有输出句柄的插件。
func runWrite(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	isolateCommand(cmd)
	cmd.Stdout = struct{ io.Writer }{os.Stdout}
	cmd.Stderr = struct{ io.Writer }{os.Stderr}
	return cmd.Run()
}
