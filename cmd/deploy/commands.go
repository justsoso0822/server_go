package main

import (
	"context"
	"fmt"
)

func (cfg deployment) build(ctx context.Context) error {
	fmt.Printf("正在构建 %s 环境镜像，版本 %s\n", cfg.Env, cfg.Options.Version)
	if err := cfg.buildImage(ctx); err != nil {
		return err
	}
	fmt.Printf("构建完成 %s\n", cfg.image())
	return nil
}

func (cfg deployment) push(ctx context.Context) error {
	local := cfg.deployConfig
	if cfg.Env != "local" {
		var err error
		local, err = cfg.loadImageConfig(localEnvironment)
		if err != nil {
			return err
		}
	}
	if cfg.Options.Version == "" {
		return cfg.pushLatestBuild(ctx, local)
	}
	return cfg.pushImage(ctx, local.imageRef(cfg.Options.Version))
}

func (cfg deployment) deploy(ctx context.Context) error {
	if err := cfg.release(ctx); err != nil {
		return err
	}
	fmt.Printf("发布成功 %s %s，网关 http://localhost:%s\n", cfg.Env, cfg.Options.Version, cfg.Gateway.PublishedPort)
	if ctx.Err() == nil {
		cfg.cleanupOldImages(ctx)
	}
	return nil
}
