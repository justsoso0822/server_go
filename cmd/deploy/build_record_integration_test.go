//go:build integration

package main

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 查询走真实本地 Docker，推送写操作只记录参数，确保测试永远不会访问远程仓库。
type buildRecordPushProbe struct {
	deployment
	writes []string
}

func (p *buildRecordPushProbe) command(_ context.Context, args ...string) error {
	p.writes = append(p.writes, strings.Join(args, " "))
	return nil
}

func TestLocalBuildRecord(t *testing.T) {
	if os.Getenv("DOCKER_HOST") != "" {
		t.Fatal("请使用本地 Docker，测试不接受 DOCKER_HOST")
	}
	endpoint := dockerTest(t, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if !strings.HasPrefix(endpoint, "unix://") && !strings.HasPrefix(endpoint, "npipe://") {
		t.Fatal("构建记录测试只允许本地 Docker")
	}
	local, _ := isolatedBuildRecord(t)
	local.AppName = "hc-build-record-" + strings.ToLower(rand.Text()[:10])
	cfg := deployment{deployConfig: local}
	cfg.Dockerfile = filepath.Join(cliRuntime.root, "Dockerfile")
	for file, content := range map[string]string{
		"Dockerfile":    "FROM scratch\nCOPY marker /marker\n",
		"marker":        "本地构建记录测试\n",
		".dockerignore": buildRecordDirectory + "/\n",
	} {
		if err := os.WriteFile(projectPath(file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { dockerTest(t, "image", "rm", cfg.image()) })
	if err := cfg.buildImage(t.Context()); err != nil {
		t.Fatal(err)
	}
	record, err := readBuildRecord(local)
	if err != nil {
		t.Fatal(err)
	}
	id := dockerTest(t, "image", "inspect", "--format", "{{.Id}}", cfg.image())
	if record.ImageID != id {
		t.Fatalf("构建记录 %s 与镜像实际 ID %s 不符", record.ImageID, id)
	}
	probe := &buildRecordPushProbe{deployment: cfg}
	cfg.executor = probe
	if err := cfg.pushLatestBuild(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"tag " + id + " " + cfg.image(), "push " + cfg.image()}
	if !slices.Equal(probe.writes, want) {
		t.Fatalf("推送未使用真实构建的版本和 ID %v", probe.writes)
	}
}
