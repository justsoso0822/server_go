# 蓝绿发布

测试和生产分别连接腾讯云内网独立的 MySQL 和 Redis，发布只管理网关和业务容器。三套环境各用一台机器，命令操作当前 Docker 主机。网关探测走本机回环端口，发布时在目标机器的项目目录执行。请把部署工具、Compose 文件、Dockerfile 和应用代码一起更新。蓝绿 Compose 通过 `extends` 引用同目录的 `app.yaml`，分发时必须一并携带。

## 首次配置和旧工作区迁移

**旧机器更新前，先把运行配置备份到仓库外的受限目录。** Git 已停止跟踪四份真实 YAML，旧工作区直接拉取删除记录可能移除原文件。更新后只在各主机恢复对应的文件。工作区已有配置时不要用模板覆盖。

- 宿主机直跑默认读取 `manifest/config/config.yaml`，可用 `APP_CONFIG_FILE` 指定配置文件名。Docker 部署读取 `manifest/config/config.<环境>.yaml`。新机器从对应的 `.yaml.example` 复制一份，去掉末尾的 `.example`，替换签名密钥、数据库和 Redis 占位值。每个环境独立分配凭证，签名密钥与对应客户端协调更新。
- `.env.local`、`.env.test`、`.env.production` 存放可入库的部署参数。不要写入仓库密码或应用凭证。镜像仓库凭证可由 `docker login` 管理。
- 应用容器使用 UID/GID `10001:10001`，只读挂载当前环境的一个配置文件。Linux 上须让该用户可读，例如文件所有者为运维用户、组为 10001、权限为 0640。修改配置后重新发布，尤其是用原子替换更新单文件时。
- 取消 Git 跟踪不会抹除历史记录。曾入库的 MySQL、Redis 凭证和签名密钥都应视为已泄露，需在服务端及相关客户端配套轮换。

### 配置由谁读取

| 配置项 | 读取方与生效方式 |
| --- | --- |
| `APP_ENV`、`APP_CONFIG_FILE` | 部署工具直接核对环境文件中的值。两项都必须显式填写，不能靠进程环境变量补齐。 |
| `APP_PORT`、`GATEWAY_PUBLISHED_PORT`、`DEPLOY_*` 等 | 部署工具按命令读取并校验，依次使用环境文件中的非空值、进程环境变量、默认值。仅开启 Dashboard 时才读取和校验 `TRAEFIK_DASHBOARD_PORT`。 |
| `APP_CORS_ORIGINS` | Compose 通过 `app.yaml` 传给应用。应用启动时按逗号分隔来源，非空时覆盖挂载配置中的 `app.allowedOrigins`，留空则沿用 YAML。修改后重新发布应用。 |
| `TRAEFIK_ACCESSLOG_FORMAT` | Compose 通过 `traefik.yaml` 传给 Traefik。模板默认 `json`，本地配置为 `common`。更改生效值会改变网关配置哈希，按下文的网关更新流程处理。 |

最后两项由 Compose 直接传入容器，部署工具不校验其取值。调用 Compose 时，工具通过 `--env-file` 指定 `.env.<env>`，并从子进程环境移除文件里已有的同名变量。因此这两项在文件中**留空**会使用模板默认值，只有**省略该键**才会继承进程环境变量。

## 命令速查

在项目根目录运行以下命令，统一加上前缀 `go run ./cmd/deploy`。`<env>` 取 `local`、`test` 或 `production`。方括号表示可选，版本必须是有效的 `YYYY-MM-DD-HH-mm-ss` 时间标签。

| 命令 | 版本和镜像选择 |
| --- | --- |
| `build <env> [version=…]` | 始终在当前 Docker 主机构建。仅 `local` 可省略版本。 |
| `push <env> [version=…]` | 省略时使用最近一次 local 成功构建记录，显式指定时按本机标签查找。 |
| `deploy <env> [version=…] [-f]` | `IMAGE_SOURCE=local` 时构建，`remote` 时拉取。仅 `deploy local` 且来源为 `local` 时可省略版本。 |
| `rollback <env> version=… [-f]` | 必须指定版本。`IMAGE_SOURCE=local` 时复用本机镜像，`remote` 时拉取，均不构建。 |
| `cleanup <env> keep=颜色 [offline=true] [discard=颜色]` | 手工恢复双实例。颜色为 `blue` 或 `green`，`discard` 不能与 `keep` 相同。 |
| `status [env]` | 查看运行状态。识别到环境或给定环境时还检查槽位、网关配置及路由。 |
| `tags <env>` | 查询远程标签，按字典序升序显示，`latest` 排在最后。列出的历史标签未必能用于部署。 |
| `start-local-db`、`stop-local-db` | 启动或停止本地 MySQL 和 Redis，不接受环境或其他参数。 |

`IMAGE_SOURCE` 未配置时回退到 `remote`。当前 `.env.local` 显式指定 `local`，`.env.test` 和 `.env.production` 指定 `remote`。`build`、`push` 和 `tags` 均不依赖该设置。

## 发布与回退

在本地构建并部署一份镜像，验证通过后直接推送到测试仓库。若使用随项目提供的本地数据库，先运行 `go run ./cmd/deploy start-local-db`，等数据库就绪后再部署。下面两条命令在本地项目目录执行，两次操作之间完成业务验证。构建省略版本时自动使用北京时间生成标签，例如 `2026-12-17-14-05-30`。推送省略版本时沿用最近一次 local 成功构建的版本和镜像 ID。

```sh
go run ./cmd/deploy deploy local
go run ./cmd/deploy push test
```

在测试服务器查看仓库版本、部署并确认当前状态。部署时将示例时间替换为推送日志里的实际版本，回退时使用目标历史版本。

```sh
go run ./cmd/deploy tags test
go run ./cmd/deploy deploy test version=2026-12-17-14-05-30
go run ./cmd/deploy status test
```

测试环境验证通过后，在本地直接推送同一份镜像到生产仓库，再到生产服务器执行部署。下例假设期间没有再次构建 local 镜像，服务器部署中的示例版本须替换为推送日志显示的实际版本。

```sh
# 本地执行
go run ./cmd/deploy push production

# 生产服务器执行
go run ./cmd/deploy deploy production version=2026-12-17-14-05-30
```

`build local` 和 `deploy local` 的本地构建成功后，将版本、源镜像引用、Docker 返回的镜像 ID 和完成时间保存到当前工作区的 `.deploy.build/local.json`。默认 `push local/test/production` 只读取这份记录，检查当前 `.env.local` 的仓库和应用名匹配，并确认镜像 ID 仍存在于当前 Docker 主机，然后自动添加目标仓库标签并推送。它不会从标签排序推断版本，也不会因镜像的标签改变而选中另一份镜像。记录目录不入 Git，也不进入构建上下文。

记录不存在、损坏、配置不匹配或对应镜像已删除时，默认推送会报错，不会改用目标仓库的旧标签或 `latest`。首次更新工具前已构建的镜像没有记录，可显式指定 `version=...` 推送。构建失败保留上一次成功记录。记录写在构建成功后，因此后续本地部署失败仍可能留下新的成功构建记录，它不表示业务验证通过。

两次推送之间如果又构建了 local 镜像，默认选择随之改变。要继续推送测试通过的版本，显式执行 `push production version=2026-12-17-14-05-30`，使用实际已验证的版本。回滚或拉取远程镜像不会更新构建记录，`build test/production` 也不会改变 local 构建记录。

显式 `push test/production version=...` 优先使用 `.env.local` 指定仓库和应用名下的同版本本地镜像。为兼容 `build test/production` 后再 `push` 的流程，local 同版本镜像不存在时才使用本机已有的目标环境镜像。两者都不存在或 Docker 查询失败会停止。显式推送无需构建记录。

两种推送方式都无需手动 `docker tag`，不会重新构建、拉取或部署服务器。构建和推送只生成时间标签，已停止生成或更新 `latest`。时间标签从选定的镜像 ID 生成，目标仓库已有同名标签时会尝试更新。推送完成仅表示仓库已更新，业务验证需自行完成。不要重新构建或覆盖已经验证的同一版本标签。

需要回退时，确认所选时间标签仍存在于当前环境配置的镜像来源中。旧的非时间标签不能再通过部署工具发布或回滚，迁移时须重新构建时间版本。

```sh
go run ./cmd/deploy rollback test version=2026-12-17-14-00-00
```

- 生产使用 `production`。首次升级请用新版构建工具重新构建镜像，普通部署会检查应用的编译版本和运行环境。对缺少 `environment` 字段的旧镜像，只有显式回滚才允许通过预热，且 `/health` 返回的颜色和版本必须匹配。此时无法核实编译版本。
- `build local` 和默认配置下的 `deploy local` 未指定版本时，自动生成北京时间标签。所有显式版本只能使用 `YYYY-MM-DD-HH-mm-ss` 格式，例如 `2026-12-17-14-05-30`，各部分必须补零且日期、时间真实有效。`v1.0.2`、`latest`、带冒号的时间及不存在的日期都会在调用 Docker 前被拒绝。版本在命令准备配置时生成一次，构建参数、镜像标签和部署确认沿用同一版本。
- 自动标签精确到秒，同一秒内重复构建可能得到相同标签。不要重复构建或覆盖已经验证、推送的版本。
- 回退沿用当前配置，按指定镜像重建应用容器，仍会执行网关预检和切流流程。发布前确认数据库结构和 Redis 数据兼容旧版本。
- Windows 可用 `go build -o deploy.exe ./cmd/deploy` 编译。若目录继承了低完整性级别导致 Docker 管道拒绝访问，可直接使用 `go run ./cmd/deploy` 加相同参数。

## 流量与异常处理

新容器重建后，先核对 Compose 项目、服务、环境、版本、端口和路由优先级，记录容器 ID。预热、放行、撤回、排水和删除都使用同一个 ID。若启动失败或身份无法确认，工具不会按名称删除容器。先用 `status <env>` 检查实例和路由，另用 `docker ps -a` 检查已退出的容器。已核实身份的新实例如果预热失败，工具会按 ID 尝试停止并删除它。

预热时还会在容器内验证就绪状态、颜色、环境与编译版本。放行前 Docker 健康检查不能通过。放行后，Traefik 使用优先级更高的新路由。网关连续确认期间新版本已接收真实请求，旧版本可继续完成在途请求。不要手动创建放行文件，也不要为该网关打开 Docker provider 的 `allowEmptyServices`。

- 放行失败、网关确认失败或确认期间中断时，脚本尝试关闭新路由。有旧实例时先确认旧路由恢复，再排空新实例。首次发布没有旧实例时直接排空新实例。关闭失败或无法确认旧路由恢复时保留容器。
- 切换确认后，脚本要求仍在运行的旧实例拒绝新请求并明确报告在途请求为零。只有 Docker 明确证实实例不存在，或实例处于 `exited` 或 `dead` 状态，才可在探测失败时跳过排水。超时或状态未知时保留旧实例。请先查看 `status` 和错误日志，恢复 Docker 或依赖服务后重试。若无法确认哪个实例接流，请先排查网关，避免手动删除正在服务的容器。
- 应用每 5 秒探测全部渠道的 MySQL 和 Redis。任一渠道检查失败都会令整个实例暂时退出就绪状态，依赖恢复后自动重新检查。
- 写操作按工作区和环境加锁，`status` 和 `tags` 不加锁。`.deploy.<环境>.lock` 是持久锁文件，命令结束或进程退出时释放锁。不要手动删除。

## 健康检查和告警

- 监控从网关访问 `/health`，以 HTTP 200 且 `status=ok` 判定成功。响应包含颜色、编译版本、环境、进程号、运行时长和时间戳。`/health/detail` 同样允许经网关访问，并提供排水标记和在途计数。详情接口的 `status=ok` 不代表依赖就绪，外部健康告警使用 `/health`。内部控制接口仍仅允许容器内回环直连。
- 当最后一个健康实例失去 MySQL 或 Redis 连接，容器内 `/health/ready` 会返回 503。Docker 随后标记 unhealthy，Traefik 在没有可用路由时可能返回 **404**。摘流传播期间也可能先看到 503。请对网关 `/health` 的非 200、超时和连接失败告警，普通业务路径的 404 需另行判断。只检查 Traefik 的 `/ping` 无法证明业务可用。
- 镜像在设置 `APP_COLOR` 时额外检查 `/tmp/release-enabled`。独立运行且未设置颜色时只检查就绪状态。蓝绿 Compose 始终检查放行文件。

## 网关更新和双实例恢复

发布会比较合并 Dashboard 覆盖文件和环境变量后的 Traefik 服务哈希与容器的 Compose 标签。网关不存在时自动创建。配置相同时，已停止的网关会被启动，运行中的网关只做健康检查，即使传入 `-f` 也不会重建。已有网关配置不同或配置哈希标签缺失时，未指定 `-f` 会在构建或拉取前停止发布。确认允许网关在重建期间短暂中断后，再执行以下命令。

```sh
go run ./cmd/deploy deploy test version=2026-12-17-14-05-30 -f
```

`deploy` 和 `rollback` 均可使用 `-f`。此开关只授权重建配置变化或缺少配置哈希的本项目网关，不能跳过归属检查或健康检查。若 Compose 版本变化导致哈希差异，先核对实际配置。网关故障但配置一致时，检查网关日志和 Docker 状态，工具不会重启相同配置的运行中网关。

Dashboard 覆盖文件同时开启 API 和面板，由 `TRAEFIK_DASHBOARD_ENABLED` 控制。当前模板不读取旧变量 `TRAEFIK_API_ENABLED`。升级后若哈希发生变化，核对差异后再决定是否加 `-f`。

两种颜色同时运行时，再次发布会先预检两侧配置，通过网关识别接流实例。工具在连续确认路由前和排空另一侧前各检查一次保留实例的 Docker 健康状态、放行标记（带路由优先级时）、就绪、负载均衡和排水状态。流量归属不明或任一次检查失败时停止发布并保留两侧。手工恢复前先用 `status test` 核对容器和实际路由。下例只保留蓝色并排空绿色，命令不会重建网关或创建镜像。

```sh
go run ./cmd/deploy cleanup test keep=blue
```

若网关探测持续失败（包括连接失败、非 2xx 响应或无法解析路由），须人工核实保留的版本。明确接受无法从网关判断流量归属的风险后，才可使用 `cleanup test keep=blue offline=true`。它仍检查蓝色实例的容器健康、就绪、负载均衡和排水状态，带路由优先级的实例还会检查放行标记。绿色排水失败会保留容器。若探测得到的路由指向不同颜色或版本，离线选项也会拒绝清理。清理不会修复网关本身。

当网关不可达且保留目标优先级不高于待清理实例时，工具会拦截并提示指定 `discard=另一颜色`。旧版缺少优先级标签时按 0 计算，因此两侧都没有标签也会要求确认。确认接流情况后才能补上该参数。运行中的容器仍须正常排空。

若绿色实例处于 `restarting`、`paused` 或 `created`，普通清理会拒绝强删。先核实蓝色实例能独立服务，在接受可能丢失绿色在途请求的前提下执行以下命令。

```sh
go run ./cmd/deploy cleanup test keep=blue discard=green
```

强制删除前工具会再次核对待删实例的 ID 和状态。若容器已恢复或被替换，操作会停止。发布时 `created` 视为尚未启动，可直接复用其槽位。仅剩一个 `paused` 或 `restarting` 实例时，可先部署到另一侧。新实例确认接流后，旧实例清理会报错并提示手工处理。两侧均暂停或重启时先恢复一侧服务。不要用 `-f` 跳过这些检查。

### 手工恢复已摘流的实例

**新版本已正常接流、旧实例排水超时时，保持旧实例摘流。** 等在途请求结束后，用上面的 `cleanup` 保留接流侧，或在下次发布时自动清理。只有明确需要让已放行、仍在运行的实例重新接收请求时，才使用以下步骤。恢复后它可能立即接流，尤其是路由优先级较高时。

**1. 确认目标。** 确保没有其他发布、回滚或清理正在执行。以下以测试环境蓝色实例为例，在目标主机上核对容器名、镜像、状态和版本。其他环境或颜色请替换命令中的环境名和容器名。

```sh
go run ./cmd/deploy status test
docker ps --no-trunc --filter 'name=^/server-go-blue$' --format '{{.ID}} {{.Names}} {{.Image}} {{.Status}}'
```

将核实过的完整容器 ID 存入变量。Bash 使用 `id='完整容器ID'`，PowerShell 使用 `$id = '完整容器ID'`。后续命令读取容器内的 `APP_PORT`，无需填写网关端口。

```sh
docker exec "$id" sh -c 'echo $APP_NAME $APP_ENV $APP_COLOR $APP_VERSION $APP_CONFIG_FILE $APP_PORT'
docker exec "$id" sh -c 'test -f /tmp/release-enabled && wget -q -O- --timeout=3 http://127.0.0.1:${APP_PORT}/health/ready'
docker exec "$id" sh -c 'wget -q -O- --timeout=3 http://127.0.0.1:${APP_PORT}/health/detail'
```

确认环境、颜色、版本与目标一致，放行检查和就绪探测成功，并且详情中 `draining` 或 `rejecting` 为 `true`。身份不符、缺少放行文件、依赖未就绪或无法确认版本可用时，停止操作，先排查原因。不要手工创建放行文件，也不要对已撤回的失败版本执行恢复。

**2. 恢复接流。** 控制接口只允许容器内回环直连。以下 POST 会同时清除摘流和拒绝新请求标记，保留在途请求计数，不改变路由优先级。

```sh
docker exec "$id" sh -c 'wget -q -O- --timeout=3 --post-data= http://127.0.0.1:${APP_PORT}/internal/control/resume-traffic'
```

**3. 核实实际路由。** 确认响应包含 `"state":"resume-traffic"`，再检查两个标记均为 `false`，且 `/health/lb` 与 `/health` 恢复正常。等待网关更新后，用 `status` 核对实际接流颜色和版本。

```sh
docker exec "$id" sh -c 'wget -q -O- --timeout=3 http://127.0.0.1:${APP_PORT}/health/detail'
docker exec "$id" sh -c 'wget -q -O- --timeout=3 http://127.0.0.1:${APP_PORT}/health/lb'
docker exec "$id" sh -c 'wget -q -O- --timeout=3 http://127.0.0.1:${APP_PORT}/health'
go run ./cmd/deploy status test
```

若网关仍指向另一侧，先检查两侧的路由优先级和健康状态。确认目标版本实际接流前，保留两侧容器。

## 运行约定

- `.env.<env>` 中的 `APP_ENV` 和 `APP_CONFIG_FILE` 必须分别匹配环境名和 `config.<env>.yaml`。发布工具会生成 `APP_IMAGE`、`APP_VERSION`、`APP_COLOR`、`RELEASE_PRIORITY` 和 `APP_STOP_GRACE_SECONDS`，无需手动设置。
- `APP_NAME` 同时用作 Compose 项目名和镜像名。使用小写字母和数字，分隔符可用连字符或一至两个下划线。应用、网关、启用的面板及本地数据库端口取值为 1 到 65535。
- 按仓库内的环境文件，本地网关端口为 17001，测试和生产为 7001。健康检查超时均为 60 秒。切流确认超时本地和测试为 30 秒，生产为 60 秒，均要求连续 9 次命中目标颜色与版本。未配置切流超时时回退到 30 秒。
- 发布或回滚成功后按镜像创建时间清理当前应用仓库的本地时间标签，`DEPLOY_KEEP_IMAGES` 默认保留最近 10 个，并跳过本次发布版本。清理失败会告警，不会撤回已成功的发布。
- 未指定环境的 `status` 在无法识别运行环境时会跳过端口探测，可使用 `status local` 等显式指定。探测时，网关路由必须对应当前环境中运行的蓝色或绿色实例，版本与环境必须匹配，否则返回非零退出码。旧版 `/health` 未返回环境时会提示警告，仍核对容器环境、路由颜色和版本。
- 单次 Docker 写操作每运行满一分钟，工具会向标准错误输出操作名、累计等待时间和排查提示。告警不会终止命令或释放部署锁。
- 第一次 Ctrl+C 会取消常规查询并阻止新的常规写操作。发布前清理上次残留的双实例时也可能中断，请用 `status` 核实。进入本次切流后，失败时的回切和确认成功后的排水仍会执行。重复按键不会强制退出。工具会等待已开始的 Docker 写操作退出再释放锁。
- 生产排水默认 30 秒，本地和测试默认 15 秒。容器停止宽限期取环境默认值和实际排水秒数中的较大值，再加 5 秒。应用优雅退出时间由 `server.gracefulTimeout` 独立控制，生产模板为 30 秒，本地和测试模板为 15 秒。若 YAML 未设置正值，应用在所有环境都回退到 15 秒。调大此值时请同步调大 `DEPLOY_DRAIN_TIMEOUT_SECONDS`。
- `tags` 默认通过 HTTPS 查询 `IMAGE_REGISTRY`，显式配置 `http://` 时只允许匿名查询，不读取登录凭证。私有仓库和令牌服务请使用 HTTPS。`IMAGE_REGISTRY_USERNAME` 和 `IMAGE_REGISTRY_PASSWORD` 仅用于查询标签。未指定账号时优先使用仓库专用凭证助手，其次为全局助手，未配置助手时才读取 Docker 的 `auths`。推送与拉取的协议和认证由 Docker 处理。
- `tags` 查询超时为 60 秒，含 Docker 凭证助手（超时 10 秒）、令牌交换和分页。每次 HTTP 请求超时为 15 秒，可按 Ctrl+C 取消。
- 构建参数 `GOPROXY`、`GOSUMDB`、`GOPRIVATE` 优先使用对应 `.env.<env>` 的非空值，再读取进程环境变量，最后使用默认值。请勿在构建参数中放入密码。
- 本地数据服务保留宿主机端口 330 和 637。若系统不允许绑定低端口，可在 `.env.local` 配置 `LOCAL_MYSQL_PORT`、`LOCAL_REDIS_PORT`，同步修改宿主机直跑使用的 `manifest/config/config.yaml`。容器内仍用 3306 和 6379。默认 `local.yaml` 直接定义本地开发数据库的初始凭证，不读取宿主机的 `MYSQL_ROOT_PASSWORD`。
- 现有 Compose 项目和网络名保持不变。停止本地数据库用 `stop-local-db`，只停止 mysql 和 redis，保留容器、数据卷和网络。避免对整个共享项目执行 `down`。

## 部署回归测试

### 模块职责

- `main.go` 负责进程入口、统一错误输出和用法错误时的帮助输出，`cli.go` 负责参数解析和命令分发，`usage.go` 负责命令行帮助文本。配置、时间格式、镜像引用和排序使用独立函数。
- `config.go` 按命令组合应用、镜像、构建、网关、发布策略五组配置。`config_env.go` 解析环境文件，按文件、进程环境、默认值的优先级取值。`config_validate.go` 校验名称、仓库、端口、布尔值、正整数和超时。`runtime.go` 将本次执行的版本、回滚标记和强制替换网关选项放在 `executionOptions` 中。
- `docker.go` 负责命令执行、超时和写操作等待，`compose.go` 负责变量注入和应用配置验证，`slots.go` 负责容器识别。发布实例独立持有运行上下文、Docker 执行器和 HTTP 客户端，测试可替换这些外部边界。
- `gateway.go` 负责网关规划和应用，`release.go` 负责发布预检、目标选择和双实例恢复，`traffic.go` 负责切流和回切，`drain.go` 负责排水，`container.go` 负责容器操作，`cleanup.go` 负责显式恢复。发布先只读检查目标槽位 Compose 和网关变化权限，再准备镜像，之后才允许修改网关及清理残留实例。镜像准备期间网关配置改变会停止发布。
- `images.go`、`push.go`、`build_record.go` 分别负责镜像构建与保留、推送、最近成功构建记录。`tags.go` 负责标签命令和稳定排序，`registry.go`、`registry_auth.go` 分别负责仓库 HTTP 协议和凭证读取。底层操作返回错误，命令入口统一处理。

### 各命令依赖的配置

| 命令 | 读取和校验的配置 |
| --- | --- |
| `tags`、`push` | 应用名、镜像仓库。查询标签按需读取认证信息，跨环境推送还会读取本地镜像标识。 |
| `build` | 应用名、镜像仓库、应用端口、Dockerfile 和 Go 模块参数。 |
| `status` | 应用标识、环境绑定和网关配置，用于识别已有实例、比对网关哈希和探测路由。无法自动识别环境时只列出资源。 |
| `cleanup` | 应用标识、环境绑定、网关宿主机端口、切流超时及确认次数、排水超时。 |
| `deploy`、`rollback` | 应用、镜像、网关和完整发布策略。只有 `deploy` 且 `IMAGE_SOURCE=local` 时才解析构建参数。 |
| `start-local-db`、`stop-local-db` | 本地应用名、数据库 Compose 文件及 MySQL 和 Redis 端口。 |

环境绑定要求目标文件显式声明匹配的 `APP_ENV` 和 `APP_CONFIG_FILE`。检查已有实例时，应用端口来自容器自身。即使新版本的镜像仓库或应用端口配置错误，仍可查看状态、按原有安全检查恢复双实例。

### 执行测试

在项目根目录运行 PowerShell 脚本。默认只跑部署、请求中间件和健康检查的单元测试，任意一项失败都会使脚本报错退出。

```powershell
.\cmd\deploy\test.ps1
.\cmd\deploy\test.ps1 -Repeat 3
.\cmd\deploy\test.ps1 -Integration -Clients 48
```

`-Repeat` 控制单元测试的轮数。加 `-Integration` 时，单元测试通过后再运行真实镜像构建记录测试和 Docker 并发场景，默认 24 个客户端，允许 1 至 128 个。也可以直接使用 Go 命令，集成测试的并发数从 `HC_DEPLOY_TEST_CLIENTS` 读取。

```sh
go test -shuffle=on -count=1 ./cmd/deploy ./middleware ./handler
go test -tags=integration -run '^TestLocalBuildRecord$' -count=1 -timeout=2m -v ./cmd/deploy
go test -tags=integration -run '^TestLiveDeployment$' -count=1 -timeout=6m -v ./cmd/deploy
```

### 单元测试

- 使用虚拟时钟和可注入的 Docker、HTTP 响应运行发布逻辑，覆盖初次部署、构建与拉取、切流与回滚、双实例恢复、网关配置变化、临时故障重试、超时、排水及安全清理。检查失败后保留哪些实例、何时允许停止旧实例。
- 模拟 Docker 命令行和本机 HTTPS 仓库，检查推送顺序、认证、分页和异常响应。锁竞争和中断用例验证写操作结束前不得启动下一轮部署。
- 构建记录测试覆盖自动版本、成功后替换记录、失败保留旧记录、损坏或缺失记录、配置变化、镜像删除、显式版本兼容，以及推送期间出现新构建仍固定原版本和 ID。
- 不修改 Docker 资源。安装 Compose 时还会用 `docker compose config` 检查三套环境的蓝绿配置，未安装时跳过这项检查。

### 本地并发集成测试

`TestLocalBuildRecord` 单独使用本地 Docker 构建一份不需要拉取基础镜像的最小测试镜像，核对构建记录中的 ID 与 Docker 实际 ID，再检查默认推送的参数。查询使用真实 Docker，推送写操作由替身记录，不访问远程仓库。临时镜像自动清理。它无需启动业务容器或数据库，完整发布并发场景由 `TestLiveDeployment` 覆盖。

需要本地 Linux 容器、Docker Compose 和可用的 Docker 套接字。测试拒绝非空的 `DOCKER_HOST`，并要求 Docker 上下文端点为 `unix://` 或 `npipe://`。首次运行可能需要拉取 Traefik、Alpine 3.20、MySQL 8.4 和 Redis 7 Alpine 镜像。测试使用随机命名的 `hc-flow-*` 项目、临时配置、独立网络与数据库，网关仅绑定回环地址的临时端口。正常结束和断言失败时自动清理，强杀测试进程后可按日志中的项目名核查残留资源。

1. 首次发布蓝色 2026-12-17-14-05-31。客户端通过 Traefik 发送带签名和唯一编号的读写请求，读写比例 3∶1，混合新连接和连接复用。每个客户端收到响应后间隔 24 至 58 毫秒再发下一次。
2. 故意指定缺失镜像，确认发布失败后原实例继续服务。随后挂起一条慢请求，切到绿色 2026-12-17-14-05-32，检查慢请求是否完整返回，再回滚到 2026-12-17-14-05-31。最后在 2026-12-17-14-05-32 已收到请求时取消发布，验证自动回切。配置不变时即使加 `-f` 也要求网关容器 ID 和启动时间不变。
3. 检查每条响应的状态码、请求编号、玩家、颜色及版本。核对 Redis 每个请求只记录一次、MySQL 写入数量及记录内容正确。输出吞吐量和延迟分位数，任何业务请求失败都判定测试失败。
4. 单独暂停并恢复 Redis、MySQL，确认就绪探针返回 503、网关摘除最后一条应用路由后返回 404，恢复后重新确认网关路由并执行签名业务读写。故意挂起的慢请求与依赖故障阶段均不计入切流统计。
5. 在健康蓝色实例旁分别创建未启动、已暂停和循环重启的绿色容器，检查无确认时拒绝强删，明确指定后只删除相应容器。

测试程序复用项目初始化、路由、签名和排水逻辑，模拟业务接口只在测试镜像中注册。统计反映本机合成流量下的发布表现，不能据此推算线上容量或腾讯云内网延迟。
