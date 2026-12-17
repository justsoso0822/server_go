package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// registryPattern 校验归一化之后的镜像仓库地址，规则与 Docker 镜像引用保持一致：
// host 允许大小写字母、数字、点和中划线，可带端口；路径（命名空间）必须是小写
// 字母数字，分隔符只允许 . _ - 且不能连续或出现在首尾。
var registryPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?(?::[0-9]+)?(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*$`)

func trimRegistryAddress(raw string) string {
	addr := strings.TrimSpace(raw)
	if host, ok := strings.CutPrefix(addr, "https://"); ok {
		addr = host
	} else {
		addr = strings.TrimPrefix(addr, "http://")
	}
	return strings.TrimRight(addr, "/")
}

// normalizeRegistry 归一化并校验 IMAGE_REGISTRY：
//   - 去掉首尾空白、http(s):// 前缀以及结尾多余的 /；
//   - 校验剩余部分是否为合法的镜像仓库地址。
//
// 归一化是宽松的（能顺手修好协议头和尾斜杠），校验是严格的。
// build / push / release / tags 全部复用同一份结果，避免出现
// “tags 能用、build 报 invalid reference format” 的行为分裂。
func normalizeRegistry(raw string) (string, error) {
	normalized := trimRegistryAddress(raw)

	if normalized == "" {
		return "", fmt.Errorf("不能为空")
	}
	if !registryPattern.MatchString(normalized) {
		return "", fmt.Errorf("格式非法，不要包含空格、协议头、空路径段或大写命名空间")
	}
	return normalized, nil
}

// 应用名同时用作 Compose 项目名和镜像仓库的最后一段。
var appNamePattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:_{1,2}|-+)[a-z0-9]+)*$`)

func appNameConfig(vars map[string]string) (string, error) {
	name := resolveConfig(vars, "APP_NAME", defaultAppName)
	if !appNamePattern.MatchString(name) {
		return "", fmt.Errorf("APP_NAME=%q 无效，请使用小写字母和数字，可用连字符或一至两个下划线分隔", name)
	}
	return name, nil
}

func portConfig(vars map[string]string, key, fallback string) (string, error) {
	value := resolveConfig(vars, key, fallback)
	port, err := strconv.ParseUint(value, 10, 16)
	if err != nil || port == 0 {
		return "", fmt.Errorf("%s=%q 无效，端口范围为 1 到 65535", key, value)
	}
	return strconv.FormatUint(port, 10), nil
}

// 获取镜像源配置，只能是 local 或 remote。
func imageSourceConfig(fileVars map[string]string) (string, error) {
	value := resolveConfig(fileVars, "IMAGE_SOURCE", defaultImageSource)
	switch value {
	case "local", "remote":
		return value, nil
	default:
		return "", fmt.Errorf("IMAGE_SOURCE=%q 无效，只能使用 local 或 remote", value)
	}
}

// 未设置时使用默认值，显式配置无效时返回错误。
func intConfig(vars map[string]string, key string, fallback int) (int, error) {
	value := resolveConfig(vars, key, "")
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s=%q 无效，必须为正整数", key, value)
	}
	return parsed, nil
}

func boolConfig(vars map[string]string, key string, fallback bool) (bool, error) {
	value := resolveConfig(vars, key, "")
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err == nil {
		return parsed, nil
	}
	switch strings.ToLower(value) {
	case "yes", "on":
		return true, nil
	case "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s=%q 无效，必须为布尔值", key, value)
	}
}

// 配置单位为秒，转换后检查溢出，避免超时值被截断。
func durationConfig(vars map[string]string, key string, fallback int) (time.Duration, error) {
	seconds, err := intConfig(vars, key, fallback)
	if err != nil {
		return 0, err
	}
	d := time.Duration(seconds) * time.Second
	if d <= 0 || int(d/time.Second) != seconds {
		return 0, fmt.Errorf("%s 超出时间范围", key)
	}
	return d, nil
}
