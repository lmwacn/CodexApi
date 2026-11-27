# CodexApi

线上接口的鉴权、请求参数和调用示例见 [使用文档](USAGE.md)。

通过 HTTP 调用 Codex CLI 的内置生图功能。每个批次由同一次 Codex 会话规划并生成，可通过 OSS 或 COS 提供限时下载链接。

## 运行

使用 Go 1.22 或更新版本构建。运行环境需要能从 `PATH` 找到 Codex CLI，本项目用 `0.172.0` 验证。

```sh
go build -o codexapi .
codex login status
export CODEX_API_TOKEN="$(openssl rand -hex 32)"
./codexapi
```

在调用方安全配置同一个 token。默认服务监听 `127.0.0.1:8080`，可用 `-listen` 修改监听地址。

```sh
curl --fail-with-body --max-time 195 \
  -H "Authorization: Bearer ${CODEX_API_TOKEN}" \
  --json '{"prompt":"白底上的蓝色圆形，干净的矢量风格"}' \
  http://127.0.0.1:8080/v1/images/generations \
  --output image.png
```

成功响应为 `200` 和 `image/png`。错误响应为带 `error` 字段的 JSON。

需要下载链接时，请传入 `{"prompt":"白底上的蓝色圆形","response_format":"url"}`。成功响应为 JSON，包含 `url` 和 UTC 格式的 `expires_at`。链接有效期为 15 分钟，可直接使用 HTTPS GET 下载。单张请求省略 `response_format` 或传入 `png` 时直接返回 PNG。

传入 `n` 可请求最多 4 张成品图。批量请求返回任务 ID，完成后通过查询任务获取下载链接。每次最多可上传或引用 5 张参考图。示例见 [使用文档](USAGE.md)。

| 状态码 | 含义 |
| --- | --- |
| `400` | 请求 JSON 或提示词无效 |
| `401` | 缺少有效的 Bearer token |
| `413` | 请求体或参考图超过大小限制 |
| `415` | 请求类型应为 `application/json` 或 `multipart/form-data` |
| `429` | 已有生图任务正在运行 |
| `502` | Codex 生图、对象存储读写或签名失败 |
| `503` | 请求的模式依赖未配置的对象存储能力 |
| `504` | 生图、上传或读取参考图超时 |

## 部署到 Linux

在服务器构建，或在开发机交叉编译。以下以 Linux x86-64 为例，ARM64 服务器使用 `GOARCH=arm64`。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o codexapi .
```

将二进制安装到 `/usr/local/bin/codexapi`，并在服务用户的 `PATH` 中安装 Codex CLI。使用专用系统用户 `codexapi`，确保该用户有可写的 home 目录，再以该用户登录 Codex。无图形界面的服务器可以执行 `codex login --device-auth`。服务默认从该用户的 `~/.codex` 读取 Codex 登录状态，也可通过绝对路径 `CODEX_HOME` 指定目录。

创建仅 root 可读的 `/etc/codexapi.env`（权限 `0600`），写入一行 `CODEX_API_TOKEN=<openssl rand -hex 32 的输出>`。此 token 只用于 HTTP 鉴权，在用量表中以 `default` 记录。更新文件后重启服务即可更换 token。

将以下配置保存为 `/etc/systemd/system/codexapi.service`，并确保 `PATH` 包含 Codex CLI 的安装目录。

```ini
[Unit]
Description=Codex image generation API
After=network-online.target
Wants=network-online.target

[Service]
User=codexapi
Environment="PATH=/usr/local/bin:/usr/bin:/bin"
EnvironmentFile=/etc/codexapi.env
ExecStart=/usr/local/bin/codexapi
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now codexapi.service
```

从外部网络调用时，通过 HTTPS 反向代理访问 `127.0.0.1:8080`。代理需转发 `Authorization`，允许至少 31 MiB 的表单请求，并为带参考图的同步请求留出最多 270 秒的代理超时。

### 配置对象存储

每个服务实例选用一个存储后端。将配置放到仅 root 可读的 `EnvironmentFile`，再重启服务。没有存储配置时仍可直接返回单张 PNG。

| 后端 | 配置 |
| --- | --- |
| 阿里云 OSS | `CODEX_STORAGE_PROVIDER=oss`，添加 `CODEX_OSS_BUCKET`、`CODEX_OSS_REGION`、`CODEX_OSS_DOWNLOAD_HOST`、`OSS_ACCESS_KEY_ID` 和 `OSS_ACCESS_KEY_SECRET`。已有 OSS 配置可省略 `CODEX_STORAGE_PROVIDER`。 |
| 腾讯云 COS | `CODEX_STORAGE_PROVIDER=cos`，添加 `CODEX_COS_BUCKET_URL`、`COS_SECRET_ID` 和 `COS_SECRET_KEY`。桶地址使用 `https://<bucket-appid>.cos.<region>.myqcloud.com`。使用临时凭据时再设置 `COS_SESSION_TOKEN`，并在凭据过期前轮换。 |

两种后端都使用私有桶。服务凭据需要 `generated/*` 的上传和读取权限，为该前缀配置生命周期以清理过期图片。OSS 下载域名经 ESA 回源时使用 OSS 桶域名作为回源 Host，保留全部签名查询参数，并配置绕过缓存。COS 签名链接使用配置的桶地址。

从桶读取参考图需配置 `CODEX_REFERENCE_PREFIX`，例如 `references/`，并为服务凭据授予该前缀的读取权限。客户端传入当前配置桶中的完整对象键。两种后端都可通过同一个 JSON 字段 `reference_objects` 接收对象键。

## 代码目录与扩展方式

| 位置 | 职责 |
| --- | --- |
| `main.go` | 读取启动配置，组装依赖并启动 HTTP 服务。 |
| `internal/httpapi` | 校验 Bearer token、解析请求、整理参考图和写 HTTP 响应。 |
| `internal/imagegen` | 调用生成器、管理批量任务进度、协调图片保存和签名。定义生成器及存储接口。 |
| `internal/codex` | 调用 Codex CLI、传递参考图、读取生成的 PNG。 |
| `internal/storage` | OSS 和 COS 适配器，以及按配置选择提供方、限制参考图读取前缀。 |

新增响应格式时，在 `httpapi` 增加格式选择和对应的响应函数。新增存储时，实现 `imagegen.ImageStore`，再在启动配置中注册；支持从存储读取参考图时，再实现 `imagegen.ReferenceReader`。

## 多 Key 与用量记录

可通过 `CODEX_API_KEYS_FILE` 加载多枚 HTTP Key。文件由服务用户读取，建议权限为 `0600`。以下格式中的 token 均为占位符，每个调用方使用独立的随机 token。

```json
{
  "team-a": "replace-with-the-team-a-token",
  "team-b": "replace-with-the-team-b-token"
}
```

可同时配置原有 `CODEX_API_TOKEN`。每个 Key 有稳定的 `key_id`，轮换 token 时保留 ID 可继续按原 ID 汇总。配置在服务启动时加载。批量任务可由提交任务的 Key ID 查询。

用量库默认是工作目录下的 `codexapi-usage.db`，可用 `CODEX_USAGE_DB_PATH` 指定持久化路径。SQLite 记录已鉴权的生图提交，包括忙时被拒的请求。处理完毕后更新最终状态。服务重启时，未写入最终状态的记录会标记为 `interrupted`。一个数据库文件由一个服务实例使用。

记录包含请求时间、完成时间、Key ID、客户端和直连 IP、User-Agent、提示词、参考图张数或对象键、请求张数、实际生成张数、已交付张数、HTTP 状态、任务 ID、错误及图片元数据。存储图片记录对象键和去掉签名参数的 URL。直接返回的 PNG 有张数和大小。用量以生图请求和图片为单位。

服务默认根据直连地址记录客户端 IP。部署在反向代理后时，`CODEX_TRUSTED_PROXY_CIDRS` 可配置可信代理网段，多个 CIDR 用逗号分隔。代理链应由可信代理正确追加或覆盖 `X-Forwarded-For`。

用 `sqlite3` 按 Key 汇总，或者按请求号查看单条记录。

```sql
SELECT key_id,
       COUNT(*) AS requests,
       COALESCE(SUM(requested_count), 0) AS requested,
       COALESCE(SUM(generated_count), 0) AS generated,
       COALESCE(SUM(delivered_count), 0) AS delivered
FROM generation_requests
GROUP BY key_id;

SELECT key_id, client_ip, prompt, status, images_json
FROM generation_requests
WHERE id = 123;
```

用量库包含提示词和 IP，备份及访问权限按业务需要管理。下载签名及 Authorization 请求头不进入用量表。

### 只读管理 API

在服务的 `EnvironmentFile` 中配置独立的 `CODEX_ADMIN_TOKEN` 后重启服务。可用 `openssl rand -hex 32` 生成 token。使用 `Authorization: Bearer <管理员 token>` 调用下列接口。

| 接口 | 返回内容 |
| --- | --- |
| `GET /v1/admin/keys` | 当前配置的 Key ID 列表。 |
| `GET /v1/admin/usage` | 按 Key 汇总请求状态、请求张数、生成张数和交付张数。支持 `key_id` 筛选。 |
| `GET /v1/admin/requests` | 最近的请求明细，包含 IP、提示词、参考图数量、任务状态及图片记录。支持 `key_id` 筛选。 |

用量汇总包含已经移除的 Key 的历史记录。明细按请求 ID 从新到旧返回，`limit` 默认 20，最大 50。响应含 `next_before` 时，把其值作为下一页的 `before` 参数。

```sh
curl --fail --silent --show-error \
  -H "Authorization: Bearer ${CODEX_ADMIN_TOKEN:?请先配置管理员 token}" \
  'http://127.0.0.1:8080/v1/admin/requests?key_id=default&limit=10'
```

### 本机管理 CLI

安装 Go 1.22 或更新版本后，可以直接从 GitHub 安装 `hca`。以下命令将它放入用户级命令目录。

```sh
mkdir -p "$HOME/.local/bin"
GOBIN="$HOME/.local/bin" go install github.com/lmwacn/CodexApi/cmd/hca@main
export PATH="$HOME/.local/bin:$PATH"
hca --help
```

如果已经克隆仓库，也可以从仓库根目录安装当前检出的版本。

```sh
GOBIN="$HOME/.local/bin" go install ./cmd/hca
```

在调用环境中注入独立的 `CODEX_ADMIN_TOKEN`。要查询远程服务，将 `CODEX_API_BASE_URL` 设为部署方提供的 HTTPS 地址。CLI 默认连接 `http://127.0.0.1:8080`。

```sh
hca keys
hca usage -k default
hca req -k default -n 10
hca req -k default -n 10 -before 123
```

分页时，用上次响应的 `next_before` 替换示例中的 `123`。命令输出 JSON，可在脚本中使用。
