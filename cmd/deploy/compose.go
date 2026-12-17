package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (cfg deployConfig) image() string {
	return formatImageName(cfg.AppName, cfg.Registry, cfg.Version)
}

// 参数和子进程变量都来自同一个调用，不再从文件名或参数位置反推颜色。
func composeCall(envFile string, files []string, vars, values map[string]string, op ...string) dockerCall {
	args := []string{"compose"}
	for _, file := range files {
		args = append(args, "-f", file)
	}
	args = append(args, "--env-file", envFile)
	return dockerCall{args: append(args, op...), env: composeEnv(os.Environ(), vars, values), color: values["APP_COLOR"]}
}

func (cfg deployment) appCompose(target slot, op ...string) dockerCall {
	file := filepath.Join(cfg.ComposeDir, target.Color+".yaml")
	return composeCall(cfg.EnvFile, []string{file}, cfg.FileVars, cfg.composeValues(target), op...)
}

func (cfg deployment) gatewayCompose(op ...string) dockerCall {
	files := []string{cfg.TraefikComposeFile}
	if cfg.DashboardEnabled {
		files = append(files, cfg.TraefikDashboardFile)
	}
	return composeCall(cfg.EnvFile, files, cfg.FileVars, cfg.composeValues(slot{}), op...)
}

func (cfg deployConfig) composeValues(target slot) map[string]string {
	values := map[string]string{
		"APP_NAME":                  cfg.AppName,
		"APP_ENV":                   cfg.Env,
		"APP_IMAGE":                 cfg.image(),
		"APP_CONFIG_FILE":           cfg.FileVars["APP_CONFIG_FILE"],
		"APP_VERSION":               cfg.Version,
		"APP_STOP_GRACE_SECONDS":    strconv.Itoa(cfg.StopGraceSeconds),
		"APP_PORT":                  cfg.AppPort,
		"GATEWAY_CONTAINER_PORT":    cfg.GatewayContainerPort,
		"GATEWAY_PUBLISHED_PORT":    cfg.GatewayPublishedPort,
		"TRAEFIK_DASHBOARD_ENABLED": strconv.FormatBool(cfg.DashboardEnabled),
		"TRAEFIK_DASHBOARD_PORT":    cfg.DashboardPort,
		"RELEASE_PRIORITY":          strconv.Itoa(target.Priority),
		"COMPOSE_PROJECT_NAME":      cfg.AppName,
		"COMPOSE_IGNORE_ORPHANS":    "true",
	}
	if target.Color != "" {
		values["APP_COLOR"] = target.Color
	}
	return values
}

// Compose 优先读取进程环境。文件中已有的键交给 --env-file，其余发布参数只写入子进程。
func composeEnv(base []string, vars, values map[string]string) []string {
	env := make([]string, 0, len(base)+len(values))
	for _, item := range base {
		k, _, _ := strings.Cut(item, "=")
		key := strings.ToUpper(k)
		if _, ok := values[key]; ok {
			continue
		}
		if _, ok := vars[key]; ok {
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

const gateFile = "/tmp/release-enabled"

func (cfg deployment) validateCompose(ctx context.Context, target slot) error {
	color := target.Color
	raw, err := cfg.read(ctx, cfg.appCompose(target, "config", "--format", "json"))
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
		svc.Labels["traefik.http.routers."+name+".priority"] != strconv.Itoa(target.Priority) ||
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
