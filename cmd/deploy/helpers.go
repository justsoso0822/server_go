package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 镜像仓库地址（不含标签）。拼接镜像名与筛选本地镜像共用同一规则。
func imageRepository(appName, registry string) string {
	return registry + "/" + appName
}

// 拼接完整镜像名：registry/image:tag。
// registry 必须是 normalizeRegistry 归一化之后的地址，否则可能拼出
// 带协议头或空路径段的非法引用。
func formatImageName(appName, registry, tag string) string {
	return imageRepository(appName, registry) + ":" + tag
}

// 检查多行输出中是否包含精确匹配的行。
func hasLine(output, expected string) bool {
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == expected {
			return true
		}
	}
	return false
}

// 返回网关容器名称：{appName}-gateway。
func gatewayContainerName(appName string) string {
	return fmt.Sprintf("%s-gateway", appName)
}

// 返回应用容器名称：{appName}-{color}。
func appContainerName(appName, color string) string {
	return fmt.Sprintf("%s-%s", appName, color)
}

// 返回对立颜色：blue -> green, green -> blue。
// 调用方必须先用 validColor 或 inspectSlot 保证颜色合法，此处以 panic 暴露编程错误。
func oppositeColor(color string) string {
	switch color {
	case blue:
		return green
	case green:
		return blue
	default:
		panic(fmt.Errorf("未知的部署颜色 %s", color))
	}
}

func poll(ctx context.Context, timeout, interval time.Duration, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for ctx.Err() == nil {
		last = check(ctx)
		if last == nil {
			// 探测已成功，不能再被同时到期的超时否决。
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
	return errors.Join(ctx.Err(), last)
}
