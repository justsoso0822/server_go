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

// 参数和子进程变量都来自同一个调用。
func composeCall(envFile string, files []string, vars, values map[string]string, op ...string) dockerCall {
	args := []string{"compose"}
	for _, file := range files {
		args = append(args, "-f", file)
	}
	args = append(args, "--env-file", envFile)
	return dockerCall{args: append(args, op...), env: composeEnv(os.Environ(), vars, values)}
}

func (cfg deployment) appCompose(target slot, op ...string) dockerCall {
	file := filepath.Join(cfg.App.ComposeDir, target.Color+".yaml")
	return composeCall(cfg.EnvFile, []string{file}, cfg.FileVars, cfg.appValues(target), op...)
}

func (cfg deployment) gatewayCompose(op ...string) dockerCall {
	files := []string{cfg.Gateway.ComposeFile}
	if cfg.Gateway.DashboardEnabled {
		files = append(files, cfg.Gateway.DashboardFile)
	}
	return composeCall(cfg.EnvFile, files, cfg.FileVars, cfg.commonComposeValues(), op...)
}

// 网关哈希只取决于网关配置，status 无需构造应用镜像或发布版本。
func (cfg deployConfig) commonComposeValues() map[string]string {
	values := map[string]string{
		"APP_NAME":                  cfg.App.Name,
		"APP_ENV":                   cfg.Env,
		"APP_CONFIG_FILE":           cfg.App.ConfigFile,
		"GATEWAY_CONTAINER_PORT":    cfg.Gateway.ContainerPort,
		"GATEWAY_PUBLISHED_PORT":    cfg.Gateway.PublishedPort,
		"TRAEFIK_DASHBOARD_ENABLED": strconv.FormatBool(cfg.Gateway.DashboardEnabled),
		"COMPOSE_PROJECT_NAME":      cfg.App.Name,
		"COMPOSE_IGNORE_ORPHANS":    "true",
	}
	// 端口只被 Dashboard 覆盖文件引用。关闭时不注入，否则空值会经进程环境覆盖 --env-file。
	// traefik.yaml 不引用该变量，因此不影响网关配置哈希。
	if cfg.Gateway.DashboardEnabled {
		values["TRAEFIK_DASHBOARD_PORT"] = cfg.Gateway.DashboardPort
	}
	return values
}

func (cfg deployment) appValues(target slot) map[string]string {
	values := cfg.commonComposeValues()
	values["APP_IMAGE"] = cfg.image()
	values["APP_VERSION"] = cfg.Options.Version
	values["APP_STOP_GRACE_SECONDS"] = strconv.Itoa(cfg.Release.StopGraceSeconds)
	values["APP_PORT"] = cfg.App.Port
	values["APP_COLOR"] = target.Color
	values["RELEASE_PRIORITY"] = strconv.Itoa(target.Priority)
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

// composeService 是 docker compose config --format json 中单个服务的渲染结果。
type composeService struct {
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

func (cfg deployment) validateCompose(ctx context.Context, target slot) error {
	raw, err := cfg.read(ctx, cfg.appCompose(target, "config", "--format", "json"))
	if err != nil {
		return err
	}
	var model struct {
		Services map[string]composeService
	}
	if err := json.Unmarshal([]byte(raw), &model); err != nil {
		return err
	}
	svc := model.Services[target.Color]
	if err := cfg.validateComposeIdentity(target, svc); err != nil {
		return err
	}
	return cfg.validateComposeRuntime(target, svc)
}

// 身份校验：镜像、容器名、路由优先级和接流检查必须与本次发布一致。
func (cfg deployment) validateComposeIdentity(target slot, svc composeService) error {
	color := target.Color
	name := appContainerName(cfg.App.Name, color)
	if svc.Image != cfg.image() || svc.ContainerName != name ||
		svc.Labels["traefik.http.routers."+name+".priority"] != strconv.Itoa(target.Priority) ||
		!strings.Contains(strings.Join(svc.Healthcheck.Test, " "), gateFile) {
		return fmt.Errorf("%s 的镜像、容器名、路由优先级或接流检查不符合发布配置", color)
	}
	return nil
}

// 运行时校验：只读挂载当前环境的单个配置文件，且注入的环境变量与发布参数一致。
func (cfg deployment) validateComposeRuntime(target slot, svc composeService) error {
	color := target.Color
	file := cfg.App.ConfigFile
	if len(svc.Volumes) != 1 || svc.Volumes[0].Type != "bind" || !svc.Volumes[0].ReadOnly ||
		svc.Volumes[0].Bind.CreateHostPath || filepath.Base(svc.Volumes[0].Source) != file ||
		svc.Volumes[0].Target != "/app/manifest/config/"+file {
		return fmt.Errorf("%s 必须只读挂载当前环境的单个配置文件 %s", color, file)
	}
	values := cfg.appValues(target)
	for _, k := range []string{"APP_NAME", "APP_ENV", "APP_COLOR", "APP_PORT", "APP_VERSION", "APP_CONFIG_FILE"} {
		if svc.Environment[k] != values[k] {
			return fmt.Errorf("渲染后的 %s 与发布配置不一致", k)
		}
	}
	return nil
}
