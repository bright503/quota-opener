# quota-opener

`quota-opener` 按各任务的 Cron 和时区调用 Codex CLI 或 Antigravity CLI，发送轻量提示词，用于在指定时间开启相应账号的 5 小时配额窗口。本地配置校验和离线测试需要 Go 1.24 或更高版本。

## 构建和部署

Docker 采用三阶段构建。运行时基于 `debian:bookworm-slim`，包含静态 Go 调度器、原生 `codex` 和 `agy`，以及 `ca-certificates`、`tini` 和 `tzdata`。Node.js、npm、Git 和 curl 均未进入运行时镜像。

推送到 `main`、推送 `v*` 标签或在 Actions 中手动运行 **Docker publish** 时，工作流会先运行测试和示例配置校验，再将 `linux/amd64` 镜像发布到 `ghcr.io/<所有者>/<仓库>`。手动运行可通过 `codex_version` 指定 Codex CLI 版本，默认使用 `latest`。默认分支构建发布 `latest` 标签。GHCR 首次发布的包默认为私有，拉取账号需要该包的读取权限。[GitHub 容器注册表文档](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)

用 GitHub 用户名登录，在密码提示处输入带有 `read:packages` 权限的 classic PAT。将示例复制为 `config.json` 并按需调整，再启动服务。

```sh
docker login ghcr.io -u YOUR_GITHUB_USERNAME
cp config.example.json config.json
docker compose pull
docker compose up -d
docker compose logs -f quota-opener
```

修改配置后，运行 `docker compose restart quota-opener` 重新加载。容器以只读方式挂载 `config.json`。

## 首次登录

在运行中的容器内分别执行以下命令，按终端提示在浏览器完成授权。Codex 使用设备码，Antigravity 使用交互登录。退出 CLI 后调度服务会复用登录状态。[Codex 登录文档](https://learn.chatgpt.com/docs/auth?surface=cli) · [Antigravity 登录文档](https://antigravity.google/docs/install/?tab=cli)

```sh
docker exec -it quota-opener codex login --device-auth
docker exec -it quota-opener agy
```

`codex-data` 挂载到 `/root/.codex`，`agy-data` 挂载到 `/root/.gemini`。这两个命名卷保留 CLI 的文件数据，重新创建容器时会复用。`docker compose down -v` 会删除这些卷。

需要代理时，取消 `docker-compose.yml` 中 `HTTP_PROXY`、`HTTPS_PROXY` 和 `NO_PROXY` 示例的注释，填入容器可访问的地址，再运行 `docker compose up -d` 应用变更。

## 配置字段

配置路径优先级依次为 `--config`、`CONFIG_PATH`、`/config/config.json`。示例包含两个任务，均在上海时间工作日 06:30 运行。

| 字段 | 说明 |
| --- | --- |
| `timezone` | 顶层默认时区，可选。依次回退到 `TZ` 和 `Asia/Shanghai`。 |
| `maxConcurrency` | 顶层可选正整数，限制调度器同时运行的任务数。省略时无限制，达到上限时任务按先进先出（FIFO）顺序排队。 |
| `jobs` | 必填，至少包含一个任务。 |
| `jobs[].name` | 必填，非空且唯一。 |
| `jobs[].enabled` | 可选，布尔值，默认 `true`。 |
| `jobs[].provider` | 必填，`codex` 或 `agy`。 |
| `jobs[].cron` | 必填，按分钟、小时、日、月、星期排列的五段表达式。支持通配符、范围、步长和逗号列表，星期日可用 `0` 或 `7`。 |
| `jobs[].timezone` | 可选，IANA 时区名，默认继承顶层时区。 |
| `jobs[].prompt` | 可选，非空字符串，默认 `仅输出：你好`。 |
| `jobs[].model` | 可选，非空模型名。 |
| `jobs[].effort` | 可选。`agy` 支持 `low`、`medium`、`high`、`xhigh`、`max`，`codex` 接受非空字符串。 |
| `jobs[].timeoutSeconds` | 可选，正整数，默认 `120`。 |
| `jobs[].extraArgs` | 可选，传给相应 CLI 的字符串数组，默认 `[]`。 |

日和星期字段均以具体值或范围起始时，满足任一日字段即可。任一字段以 `*` 起始时，两个日字段都必须匹配。

## 手动调试

```sh
go test ./...
go run ./cmd/quota-opener --validate-config --config config.example.json
go run ./cmd/quota-opener --run-now --dry-run --config config.example.json
go run ./cmd/quota-opener --run-job agy-morning --dry-run --config config.example.json
go run ./cmd/quota-opener --help
docker exec quota-opener quota-opener --run-job agy-morning
```

`--dry-run` 只记录计划执行的任务。手动执行时，`--run-now` 按配置顺序执行启用的任务，`--run-job` 可执行指定的禁用任务。运行日志会记录退出码、耗时及截断后的标准输出和错误输出。本地可用 `CODEX_BIN` 和 `AGY_BIN` 指定可执行文件。
