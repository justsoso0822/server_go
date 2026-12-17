package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type dockerCall struct {
	args []string
	env  []string
}

type dockerExecutor interface {
	write(context.Context, dockerCall) error
	read(context.Context, dockerCall) (string, error)
}

func (rt runtimeContext) docker() dockerExecutor {
	if rt.executor != nil {
		return rt.executor
	}
	return dockerCLI{root: rt.root}
}

func (rt runtimeContext) command(ctx context.Context, args ...string) error {
	return rt.write(ctx, dockerCall{args: args})
}

// write 执行改变状态的 Docker 调用：不加读超时。命令启动后不随 ctx 取消而中断，
// 保证已提交的构建、启动或清理跑完；启动前 ctx 已取消时仍会直接失败，不发起命令。
func (rt runtimeContext) write(ctx context.Context, call dockerCall) error {
	return rt.docker().write(ctx, call)
}

func (rt runtimeContext) output(ctx context.Context, args ...string) (string, error) {
	return rt.read(ctx, dockerCall{args: args})
}

func (rt runtimeContext) read(ctx context.Context, call dockerCall) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerReadTimeout)
	defer cancel()
	return rt.docker().read(ctx, call)
}

type dockerCLI struct{ root string }

func (d dockerCLI) command(ctx context.Context, call dockerCall) (*exec.Cmd, error) {
	if !filepath.IsAbs(d.root) {
		return nil, fmt.Errorf("执行 Docker 命令的工作目录必须为绝对路径")
	}
	cmd := exec.CommandContext(ctx, "docker", call.args...)
	cmd.Dir, cmd.Env = d.root, call.env
	return cmd, nil
}

func (d dockerCLI) write(ctx context.Context, call dockerCall) error {
	cmd, err := d.command(context.WithoutCancel(ctx), call)
	if err != nil {
		return err
	}
	if err := runWrite(ctx, cmd); err != nil {
		// 构建参数可能包含私有代理地址，失败时不要把完整命令写入日志。
		if len(call.args) > 0 && call.args[0] == "build" {
			return fmt.Errorf("docker build 失败: %w", err)
		}
		return fmt.Errorf("docker %s: %w", strings.Join(call.args, " "), err)
	}
	return nil
}

func (d dockerCLI) read(ctx context.Context, call dockerCall) (string, error) {
	cmd, err := d.command(ctx, call)
	if err != nil {
		return "", err
	}
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr := []rune(strings.TrimSpace(string(exitErr.Stderr)))
			const maxStderrRunes = 4096
			if len(stderr) > maxStderrRunes {
				stderr = append(stderr[:maxStderrRunes], []rune("…（stderr 已截断）")...)
			}
			if len(stderr) > 0 {
				return "", fmt.Errorf("docker %s: %w，stderr: %s", strings.Join(call.args, " "), err, string(stderr))
			}
		}
		return "", fmt.Errorf("docker %s: %w", strings.Join(call.args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// 使用管道转发输出，避免只等到 docker.exe 退出就丢下仍持有输出句柄的插件。
// 匿名 struct 包装是必需的：exec 对 *os.File 会直接把 fd 交给子进程并跳过复制 goroutine，
// 包装后类型不再是 *os.File，exec 才会建管道并让 Wait 等待所有写端关闭。
func runWrite(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	isolateCommand(cmd)
	cmd.Stdout = struct{ io.Writer }{os.Stdout}
	cmd.Stderr = struct{ io.Writer }{os.Stderr}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return waitForWrite(done, os.Stderr, dockerWriteName(cmd.Args[1:]))
}

// 告警只显示操作名，不能输出构建参数、路径或仓库凭证。
func dockerWriteName(args []string) string {
	if len(args) == 0 {
		return "docker"
	}
	switch args[0] {
	case "build", "push", "tag", "exec", "stop", "rm", "rmi":
		return "docker " + args[0]
	case "compose":
		// composeCall 将子命令放在 --env-file 和文件名之后。
		for i, arg := range args {
			if arg == "--env-file" && i+2 < len(args) {
				switch args[i+2] {
				case "pull", "up", "start", "stop":
					return "docker compose " + args[i+2]
				}
			}
		}
		return "docker compose"
	}
	return "docker"
}

// 仅提醒，不中止写操作。即使收到中断信号也必须等到 Docker 及插件退出。
func waitForWrite(done <-chan error, log io.Writer, operation string) error {
	start := time.Now()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-ticker.C:
			fmt.Fprintf(log, "警告：%s 已等待 %s，部署锁仍在持有。请检查 Docker 状态和命令输出，勿删除锁文件。\n", operation, time.Since(start).Truncate(time.Second))
		}
	}
}
