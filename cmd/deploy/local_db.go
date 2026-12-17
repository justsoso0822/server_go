package main

import (
	"context"
	"fmt"
)

func (rt runtimeContext) localDB(ctx context.Context, start bool) error {
	cfg, err := rt.loadBaseConfig(localEnvironment)
	if err != nil {
		return err
	}
	vars := cfg.FileVars
	name := cfg.App.Name
	file := rt.projectPath(resolveConfig(vars, "LOCAL_DB_COMPOSE_FILE", defaultLocalDBComposeFile))
	op := []string{"stop", "mysql", "redis"}
	if start {
		op = []string{"up", "-d"}
	}
	values := map[string]string{"APP_NAME": name, "COMPOSE_PROJECT_NAME": name, "COMPOSE_IGNORE_ORPHANS": "true"}
	for key, fallback := range map[string]string{"LOCAL_MYSQL_PORT": "330", "LOCAL_REDIS_PORT": "637"} {
		values[key], err = portConfig(vars, key, fallback)
		if err != nil {
			return err
		}
	}
	call := composeCall(cfg.EnvFile, []string{file}, vars, values, op...)
	if err := rt.docker().write(ctx, call); err != nil {
		return err
	}
	if !start {
		fmt.Println("本地数据库已停止")
		return nil
	}
	fmt.Println("本地数据库已启动")
	fmt.Println("  MySQL: 127.0.0.1:" + values["LOCAL_MYSQL_PORT"])
	fmt.Println("  Redis: 127.0.0.1:" + values["LOCAL_REDIS_PORT"])
	fmt.Println("执行 go run main.go 启动应用")
	return nil
}
