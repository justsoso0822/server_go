package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 拼接完整镜像名：registry/image:tag。
// registry 必须是 normalizeRegistry 归一化之后的地址，否则可能拼出
// 带协议头或空路径段的非法引用。
func formatImageName(appName, registry, tag string) string {
	return fmt.Sprintf("%s/%s:%s", registry, appName, tag)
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
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
	return errors.Join(ctx.Err(), last)
}
