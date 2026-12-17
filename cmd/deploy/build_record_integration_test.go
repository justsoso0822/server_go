//go:build integration

package main

import (
	"context"
	"crypto/rand"
	"os"
	"slices"
	"strings"
	"testing"
)

// 查询走真实本地 Docker，推送写操作只记录参数，确保测试永远不会访问远程仓库。
type buildRecordPushProbe struct {
	cli    dockerCLI
	writes []string
}

func (p *buildRecordPushProbe) read(ctx context.Context, call dockerCall) (string, error) {
	return p.cli.read(ctx, call)
}

func (p *buildRecordPushProbe) write(_ context.Context, call dockerCall) error {
	args := call.args
	p.writes = append(p.writes, strings.Join(args, " "))
	return nil
}

func TestLocalBuildRecord(t *testing.T) {
	requireLocalDocker(t)
	cfg, _ := isolatedBuildRecord(t)
	cfg.App.Name = "hc-build-record-" + strings.ToLower(rand.Text()[:10])
	cfg.Build.Dockerfile = cfg.projectPath("Dockerfile")
	for file, content := range map[string]string{
		"Dockerfile":    "FROM scratch\nCOPY marker /marker\n",
		"marker":        "本地构建记录测试\n",
		".dockerignore": buildRecordDirectory + "/\n",
	} {
		if err := os.WriteFile(cfg.projectPath(file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { dockerTest(t, "image", "rm", cfg.image()) })
	if err := cfg.buildImage(t.Context()); err != nil {
		t.Fatal(err)
	}
	record, err := cfg.readBuildRecord(cfg.deployConfig)
	if err != nil {
		t.Fatal(err)
	}
	id := dockerTest(t, "image", "inspect", "--format", "{{.Id}}", cfg.image())
	if record.ImageID != id {
		t.Fatalf("构建记录 %s 与镜像实际 ID %s 不符", record.ImageID, id)
	}
	probe := &buildRecordPushProbe{cli: dockerCLI{root: cfg.root}}
	cfg.executor = probe
	if err := cfg.pushLatestBuild(t.Context(), cfg.deployConfig); err != nil {
		t.Fatal(err)
	}
	want := []string{"tag " + id + " " + cfg.image(), "push " + cfg.image()}
	if !slices.Equal(probe.writes, want) {
		t.Fatalf("推送未使用真实构建的版本和 ID %v", probe.writes)
	}
}
