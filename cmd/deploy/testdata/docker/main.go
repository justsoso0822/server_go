// 命令行测试的本地替身，仅记录参数和模拟指定失败，不调用 Docker。
package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

func main() {
	if os.Getenv("HC_TEST_DOCKER") != "record" {
		os.Exit(2)
	}
	// 凭证助手取消测试只模拟阻塞，不读写任何凭证。
	if len(os.Args) == 2 && os.Args[1] == "get" {
		if err := os.WriteFile(os.Getenv("HC_TEST_HELPER_STARTED"), nil, 0600); err != nil {
			os.Exit(3)
		}
		time.Sleep(10 * time.Second)
		return
	}
	line := strings.Join(os.Args[1:], " ")
	f, err := os.OpenFile("calls.txt", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		panic(err)
	}
	if _, err = f.WriteString(line + "\n"); err != nil {
		panic(err)
	}
	if err = f.Close(); err != nil {
		panic(err)
	}
	if prefix := os.Getenv("HC_TEST_FAIL"); prefix != "" && strings.Contains(line, prefix) {
		fmt.Fprintln(os.Stderr, os.Getenv("HC_TEST_STDERR"))
		os.Exit(7)
	}
	if os.Args[1] == "build" && os.Args[len(os.Args)-1] != "." {
		os.Exit(8)
	}
	for i, arg := range os.Args {
		if arg == "--iidfile" && i+1 < len(os.Args) {
			if err := os.WriteFile(os.Args[i+1], []byte("sha256:"+strings.Repeat("a", 64)), 0600); err != nil {
				panic(err)
			}
		}
	}
	if strings.HasPrefix(line, "image inspect --format {{.Id}} ") {
		fmt.Println("sha256:" + strings.Repeat("a", 64))
	}
	if strings.HasPrefix(line, "image ls --quiet --no-trunc ") {
		fmt.Println("sha256:" + strings.Repeat("a", 64))
	}
}
