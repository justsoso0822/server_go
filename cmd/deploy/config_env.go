package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
)

// 按优先级获取配置值：env 文件 > 系统环境变量 > 默认值。
func resolveConfig(fileVars map[string]string, key, defaultVal string) string {
	if val, ok := fileVars[key]; ok && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	if val := os.Getenv(key); strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	return defaultVal
}

// 从 env 文件中加载所有配置项，返回键值对映射。
func loadEnv(envFile string) (map[string]string, error) {
	env := make(map[string]string)
	file, err := os.Open(envFile)
	if err != nil {
		return nil, fmt.Errorf("打开环境文件 %s 失败: %w", envFile, err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for lineNo, first := 1, true; scanner.Scan(); lineNo, first = lineNo+1, false {
		line := scanner.Text()
		if first {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("\u73AF\u5883\u6587\u4EF6 %s \u7B2C %d \u884C\u7F3A\u5C11 =\uFF0C\u5DF2\u505C\u6B62\u89E3\u6790: %s", envFile, lineNo, line)
		}
		env[strings.TrimSpace(key)] = cleanEnvValue(value)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取环境文件 %s 失败: %w", envFile, err)
	}
	return env, nil
}

// 清理 env 值：去除首尾引号、行内注释（未被引号包裹时）。
func cleanEnvValue(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		quote := value[0]
		if quote == '\'' || quote == '"' {
			for i := 1; i < len(value); i++ {
				if value[i] == '\\' {
					i++
				} else if value[i] == quote {
					tail := strings.TrimSpace(value[i+1:])
					if tail == "" || strings.HasPrefix(tail, "#") {
						return value[1:i]
					}
					break
				}
			}
		}
	}
	for i := 1; i < len(value); i++ {
		if value[i] == '#' && (value[i-1] == ' ' || value[i-1] == '\t') {
			return strings.TrimSpace(value[:i])
		}
	}
	return value
}

// status 未指定环境时，只读取已有文件中的应用名。
func (rt runtimeContext) getAppName() (string, error) {
	for _, settings := range environments {
		env := settings.name
		file := rt.projectPath(".env." + env)
		vars, err := loadEnv(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if resolveConfig(vars, "APP_NAME", "") != "" {
			return appNameConfig(vars)
		}
	}
	return defaultAppName, nil
}
