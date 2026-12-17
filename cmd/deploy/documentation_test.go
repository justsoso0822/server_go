package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestDeploymentTemplates(t *testing.T) {
	root, err := projectRoot()
	if err != nil {
		t.Fatal(err)
	}
	rt := newRuntime(root)
	for _, path := range []string{defaultDockerfile, defaultComposeDir + "/app.yaml"} {
		data, err := os.ReadFile(rt.projectPath(path))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "test -f "+gateFile) {
			t.Errorf("%s 未检查部署工具使用的放行文件 %s", path, gateFile)
		}
		if path != defaultDockerfile && !strings.Contains(string(data), "${RELEASE_PRIORITY:-"+strconv.Itoa(initialPriority)+"}") {
			t.Errorf("%s 的默认路由优先级与部署工具不一致", path)
		}
	}
	for _, env := range environments {
		vars, err := loadEnv(rt.projectPath(".env." + env.name))
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"TRAEFIK_API_ENABLED", "APP_IMAGE"} {
			if _, exists := vars[key]; exists {
				t.Errorf(".env.%s 不应手动设置 %s", env.name, key)
			}
		}
	}
}
