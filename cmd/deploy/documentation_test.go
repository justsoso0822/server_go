package main

import (
	"os"
	"strings"
	"testing"
)

// 只校验文档中的命令行和版本选择，绝不执行示例中的 Docker 操作。
func TestDocumentedCommands(t *testing.T) {
	root, err := projectRoot()
	if err != nil {
		t.Fatal(err)
	}
	rt := newRuntime(root)
	sources := map[string]string{"命令行帮助": usageText}
	for _, path := range []string{"cmd/deploy/README.md", ".env.local", ".env.test", ".env.production"} {
		data, err := os.ReadFile(rt.projectPath(path))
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
					cfg, err := rt.loadDeployConfig(env)
					if err != nil {
						t.Fatal(err)
					}
					source = cfg.ImageSource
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
