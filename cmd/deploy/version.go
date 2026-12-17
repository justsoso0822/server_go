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
	return err == nil && parsed.Year() > 0 && parsed.Format(buildVersionTimeLayout) == version
}

func timestampVersion(now time.Time) string {
	return now.In(buildLocation).Format(buildVersionTimeLayout)
}

func getVersion(options map[string]string, env string) string {
	if version, ok := options["version"]; ok {
		if !validVersion(version) {
			panic(&usageError{message: fmt.Sprintf("版本必须是有效的时间标签 YYYY-MM-DD-HH-mm-ss，例如 2026-12-17-14-05-30，收到 %q", version)})
		}
		return version
	}
	if env == "local" {
		return timestampVersion(time.Now())
	}
	panic(&usageError{message: fmt.Sprintf("%s 必须指定 version=YYYY-MM-DD-HH-mm-ss", env)})
}
