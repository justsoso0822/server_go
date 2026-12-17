package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// 探测并缓存项目根目录，允许在项目内移动脚本或从不同目录执行。
func initProjectRoot() {
	if cliRuntime.root != "" {
		return
	}

	rootSearchStarts := make([]string, 0, 3)
	if wd, err := os.Getwd(); err == nil {
		rootSearchStarts = append(rootSearchStarts, wd)
	}
	if exePath, err := os.Executable(); err == nil {
		rootSearchStarts = append(rootSearchStarts, filepath.Dir(exePath))
	}
	if _, currentFile, _, ok := runtime.Caller(0); ok {
		rootSearchStarts = append(rootSearchStarts, filepath.Dir(currentFile))
	}

	for _, start := range rootSearchStarts {
		if root, ok := findProjectRoot(start); ok {
			cliRuntime.root = root
			return
		}
	}

	panic(fmt.Errorf("failed to locate project root from current working directory, executable path, or source file path"))
}

// 从起始目录向上查找项目根目录。
func findProjectRoot(start string) (string, bool) {
	current := start
	for {
		if fileExists(filepath.Join(current, "go.mod")) && fileExists(filepath.Join(current, "manifest", "docker", "Dockerfile")) {
			return current, true
		}

		parent := filepath.Dir(current)
		if parent == current {
			return "", false
		}
		current = parent
	}
}

// 将项目相对路径解析为基于项目根目录的绝对路径。
func projectPath(parts ...string) string {
	segments := append([]string{cliRuntime.root}, parts...)
	return filepath.Join(segments...)
}

// 判断文件或目录是否存在。
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
