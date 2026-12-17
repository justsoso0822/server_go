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
	return rt.docker().write(ctx, dockerCall{args: args})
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
		if call.args[0] == "build" {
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
func runWrite(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	isolateCommand(cmd)
	cmd.Stdout = struct{ io.Writer }{os.Stdout}
	cmd.Stderr = struct{ io.Writer }{os.Stderr}
	return cmd.Run()
}
