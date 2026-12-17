package main

import (
	"fmt"
	"os"
)

// 锁文件始终保留。独占锁随句柄关闭或进程退出释放，不能按时间删除文件。
func lockDeployment(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = tryLock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("无法取得部署锁 %s，请检查是否有并发操作: %w", path, err)
	}
	return f, nil
}

func acquireDeployLock(env string) func() {
	f, err := lockDeployment(projectPath(".deploy." + env + ".lock"))
	if err != nil {
		panic(err)
	}
	return func() { _ = f.Close() }
}
