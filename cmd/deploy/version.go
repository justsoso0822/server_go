package main

import (
	"fmt"
	"regexp"
	"time"
)

const buildVersionTimeLayout = "2006-01-02-15-04-05"

var versionPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{2}-[0-9]{2}-[0-9]{2}$`)
var buildLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

func validVersion(version string) bool {
	if !versionPattern.MatchString(version) {
		return false
	}
	parsed, err := time.ParseInLocation(buildVersionTimeLayout, version, buildLocation)
	// time.Parse 接受年份 0，必须显式拒绝。
	return err == nil && parsed.Year() > 0 && parsed.Format(buildVersionTimeLayout) == version
}

func timestampVersion(now time.Time) string {
	return now.In(buildLocation).Format(buildVersionTimeLayout)
}

// 显式版本已由参数解析校验。push 留空时由成功构建记录决定版本。
func resolveVersion(cmd, env, source, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	switch cmd {
	case "rollback":
		return "", fmt.Errorf("回滚必须指定 version 版本号")
	case "build", "deploy":
		if env != "local" {
			return "", fmt.Errorf("%s 必须指定 version=YYYY-MM-DD-HH-mm-ss", env)
		}
		if cmd == "deploy" && source != "local" {
			return "", fmt.Errorf("local 使用远程镜像时必须指定 version，只有本地构建会自动生成时间标签")
		}
		return timestampVersion(time.Now()), nil
	default:
		return "", nil
	}
}
