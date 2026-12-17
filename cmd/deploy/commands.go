package main

import (
	"fmt"
)

// 构建带时间标签的 Docker 镜像。
func build() {
	env, options := parseArgs()
	cfg := deployment{deployConfig: must(loadBuildConfig(env)), runtime: &cliRuntime}
	cfg.Version = getVersion(options, env)

	ctx, done := beginOperation(cfg.Env)
	defer done()

	fmt.Printf("Building for environment: %s with version: %s\n", env, cfg.Version)
	if err := cfg.buildImage(ctx); err != nil {
		panic(err)
	}
	fmt.Printf("Build completed: %s\n", formatImageName(cfg.AppName, cfg.Registry, cfg.Version))
}

// 自动为本地构建的同版本镜像添加目标仓库标签并推送。
func push() {
	env, options := parseArgs()
	cfg := deployment{deployConfig: must(loadImageConfig(env))}
	if _, explicit := options["version"]; explicit {
		cfg.Version = getVersion(options, env)
	}

	ctx, done := beginOperation(cfg.Env)
	defer done()

	if cfg.Version == "" {
		if err := cfg.pushLatestBuild(ctx); err != nil {
			panic(err)
		}
		return
	}

	source := cfg.image()
	if env != "local" {
		local := must(loadImageConfig("local"))
		local.Version = cfg.Version
		source = local.image()
	}
	if err := cfg.pushImage(ctx, source); err != nil {
		panic(err)
	}
}
