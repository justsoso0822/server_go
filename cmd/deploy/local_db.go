package main

import (
	"context"
	"fmt"
)

func (rt runtimeContext) localDB(ctx context.Context, start bool) error {
	envFile := rt.projectPath(".env.local")
	vars, err := loadEnv(envFile)
	if err != nil {
		return err
	}
	file := rt.projectPath(resolveConfig(vars, "LOCAL_DB_COMPOSE_FILE", defaultLocalDBComposeFile))
	name := resolveConfig(vars, "APP_NAME", defaultAppName)
	op := []string{"stop", "mysql", "redis"}
	if start {
		op = []string{"up", "-d"}
	}
	values := map[string]string{"APP_NAME": name, "COMPOSE_PROJECT_NAME": name, "COMPOSE_IGNORE_ORPHANS": "true"}
	call := composeCall(envFile, []string{file}, vars, values, op...)
	if err := rt.docker().write(ctx, call); err != nil {
		return err
	}
	if !start {
		fmt.Println("本地数据库已停止")
		return nil
	}
	fmt.Println("本地数据库已启动")
	fmt.Println("  MySQL: 127.0.0.1:" + resolveConfig(vars, "LOCAL_MYSQL_PORT", "330"))
	fmt.Println("  Redis: 127.0.0.1:" + resolveConfig(vars, "LOCAL_REDIS_PORT", "637"))
	fmt.Println("执行 go run main.go 启动应用")
	return nil
}
