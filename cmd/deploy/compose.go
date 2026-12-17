package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (cfg deployConfig) image() string {
	return formatImageName(cfg.AppName, cfg.Registry, cfg.Version)
}

// Compose 优先读取进程环境。文件中已有的键交给 --env-file，其余发布参数只写入子进程。
func (cfg deployment) composeEnv(base []string, color ...string) []string {
	minGrace := 15
	if cfg.Env == "production" {
		minGrace = 30
	}
	values := map[string]string{
		"APP_NAME":                  cfg.AppName,
		"APP_ENV":                   cfg.Env,
		"APP_IMAGE":                 cfg.image(),
		"APP_CONFIG_FILE":           cfg.FileVars["APP_CONFIG_FILE"],
		"APP_VERSION":               cfg.Version,
		"APP_STOP_GRACE_SECONDS":    strconv.Itoa(max(minGrace, int(cfg.DrainTimeout/time.Second)) + 5),
		"APP_PORT":                  cfg.AppPort,
		"GATEWAY_CONTAINER_PORT":    cfg.GatewayContainerPort,
		"GATEWAY_PUBLISHED_PORT":    cfg.GatewayPublishedPort,
		"TRAEFIK_DASHBOARD_ENABLED": strconv.FormatBool(cfg.DashboardEnabled),
		"TRAEFIK_DASHBOARD_PORT":    cfg.DashboardPort,
		"RELEASE_PRIORITY":          strconv.Itoa(cfg.Priority),
		"COMPOSE_PROJECT_NAME":      cfg.AppName,
		"COMPOSE_IGNORE_ORPHANS":    "true",
	}
	if len(color) > 0 {
		values["APP_COLOR"] = color[0]
	}
	env := make([]string, 0, len(base)+len(values))
	for _, item := range base {
		k, _, _ := strings.Cut(item, "=")
		key := strings.ToUpper(k)
		if _, ok := values[key]; ok {
			continue
		}
		if _, ok := cfg.FileVars[key]; ok {
			continue
		}
		if key == "COMPOSE_REMOVE_ORPHANS" || key == "COMPOSE_ENV_FILES" {
			continue
		}
		env = append(env, item)
	}
	for k, v := range values {
		env = append(env, k+"="+v)
	}
	return env
}

func (cfg deployment) composeArgs(color string, op ...string) []string {
	return append([]string{"compose", "-f", filepath.Join(cfg.ComposeDir, color+".yaml"), "--env-file", cfg.EnvFile}, op...)
}

const gateFile = "/tmp/release-enabled"

func (cfg deployment) validateCompose(ctx context.Context, color string) error {
	raw, err := cfg.output(ctx, cfg.composeArgs(color, "config", "--format", "json")...)
	if err != nil {
		return err
	}
	var model struct {
		Services map[string]struct {
			Image               string
			Environment, Labels map[string]string
			Healthcheck         struct{ Test []string }
			ContainerName       string `json:"container_name"`
			Volumes             []struct {
				Type, Source, Target string
				ReadOnly             bool `json:"read_only"`
				Bind                 struct {
					CreateHostPath bool `json:"create_host_path"`
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(raw), &model); err != nil {
		return err
	}
	svc := model.Services[color]
	name := appContainerName(cfg.AppName, color)
	if svc.Image != cfg.image() || svc.ContainerName != name ||
		svc.Labels["traefik.http.routers."+name+".priority"] != strconv.Itoa(cfg.Priority) ||
		!strings.Contains(strings.Join(svc.Healthcheck.Test, " "), gateFile) {
		return fmt.Errorf("%s 的镜像、容器名、路由优先级或接流检查不符合发布配置", color)
	}
	file := cfg.FileVars["APP_CONFIG_FILE"]
	if len(svc.Volumes) != 1 || svc.Volumes[0].Type != "bind" || !svc.Volumes[0].ReadOnly ||
		svc.Volumes[0].Bind.CreateHostPath || filepath.Base(svc.Volumes[0].Source) != file ||
		svc.Volumes[0].Target != "/app/manifest/config/"+file {
		return fmt.Errorf("%s 必须只读挂载当前环境的单个配置文件 %s", color, file)
	}
	for k, v := range map[string]string{"APP_ENV": cfg.Env, "APP_COLOR": color, "APP_PORT": cfg.AppPort,
		"APP_VERSION": cfg.Version, "APP_CONFIG_FILE": cfg.FileVars["APP_CONFIG_FILE"]} {
		if svc.Environment[k] != v {
			return fmt.Errorf("渲染后的 %s 与发布配置不一致", k)
		}
	}
	return nil
}
