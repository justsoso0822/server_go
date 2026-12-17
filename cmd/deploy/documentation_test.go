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

// 只校验文档中的命令行和版本选择，绝不执行示例中的 Docker 操作。
func TestDocumentedCommands(t *testing.T) {
	root, err := projectRoot()
	if err != nil {
		t.Fatal(err)
	}
	rt := newRuntime(root)
	sources := map[string]string{"命令行帮助": usageText}
	// 教程仅在本地工作区提供，干净检出时没有 docs 目录。
	const tutorial = "docs/go-tutorial/16-cmd-deploy蓝绿部署.md"
	for _, path := range []string{"cmd/deploy/README.md", tutorial, ".env.local", ".env.test", ".env.production"} {
		data, err := os.ReadFile(rt.projectPath(path))
		if path == tutorial && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		sources[path] = string(data)
	}
	for name, content := range sources {
		t.Run(name, func(t *testing.T) {
			count := 0
			for i, line := range strings.Split(content, "\n") {
				line = strings.TrimSpace(strings.TrimPrefix(line, "# 用于 "))
				argsText, ok := strings.CutPrefix(line, "go run ./cmd/deploy ")
				if !ok {
					continue
				}
				count++
				argsText, _, _ = strings.Cut(argsText, "#")
				args := strings.Fields(argsText)
				env, opts, err := parseOptions(args)
				if err != nil {
					t.Errorf("第 %d 行示例无效，%v", i+1, err)
					continue
				}
				source := ""
				if args[0] == "deploy" || args[0] == "rollback" {
					cfg, err := rt.loadDeployConfig(env, args[0] == "rollback")
					if err != nil {
						t.Fatal(err)
					}
					source = cfg.Image.Source
				}
				if _, err := resolveVersion(args[0], env.name, source, opts["version"]); err != nil {
					t.Errorf("第 %d 行版本无效，%v", i+1, err)
				}
			}
			if count == 0 {
				t.Fatal("未找到可校验的部署命令示例")
			}
			t.Logf("已校验 %d 条命令", count)
		})
	}
}
