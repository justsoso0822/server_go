package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type dockerExecutor interface {
	command(context.Context, ...string) error
	output(context.Context, ...string) (string, error)
}

func (cfg deployment) docker(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = cfg.runtimeContext().root
	if args[0] == "compose" {
		color := ""
		if len(args) > 2 {
			color = strings.TrimSuffix(filepath.Base(args[2]), ".yaml")
		}
		if color == "blue" || color == "green" {
			cmd.Env = cfg.composeEnv(os.Environ(), color)
		} else {
			cmd.Env = cfg.composeEnv(os.Environ())
		}
	}
	return cmd
}

func (cfg deployment) command(ctx context.Context, args ...string) error {
	if cfg.executor != nil {
		return cfg.executor.command(ctx, args...)
	}
	cmd := cfg.docker(context.WithoutCancel(ctx), args...)
	if err := runWrite(ctx, cmd); err != nil {
		return fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func (cfg deployment) output(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultGetOutputTimeout)
	defer cancel()
	if cfg.executor != nil {
		return cfg.executor.output(ctx, args...)
	}
	out, err := cfg.docker(ctx, args...).Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
