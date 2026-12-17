package main

import (
	"fmt"
)

// 启动本地开发用的 MySQL 和 Redis 容器。
func startLocalDB() {
	cfg := deployment{deployConfig: must(loadDeployConfig("local"))}
	fmt.Println("Starting local database services...")
	ctx, done := beginOperation(cfg.Env)
	defer done()
	if err := cfg.command(ctx, "compose", "-f", cfg.LocalDBComposeFile, "--env-file", cfg.EnvFile, "up", "-d"); err != nil {
		panic(err)
	}

	fmt.Println("Local database services started:")
	fmt.Println("  MySQL: 127.0.0.1:" + resolveConfig(cfg.FileVars, "LOCAL_MYSQL_PORT", "330"))
	fmt.Println("  Redis: 127.0.0.1:" + resolveConfig(cfg.FileVars, "LOCAL_REDIS_PORT", "637"))
	fmt.Println("")
	fmt.Println("You can now run the application with:")
	fmt.Println("  go run main.go")
}

// 停止本地开发数据库容器。
func stopLocalDB() {
	cfg := deployment{deployConfig: must(loadDeployConfig("local"))}
	fmt.Println("Stopping local database services...")
	ctx, done := beginOperation(cfg.Env)
	defer done()
	if err := cfg.command(ctx, "compose", "-f", cfg.LocalDBComposeFile, "--env-file", cfg.EnvFile, "stop", "mysql", "redis"); err != nil {
		panic(err)
	}
	fmt.Println("Local database services stopped")
}
