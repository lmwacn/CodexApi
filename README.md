# CodexApi

线上接口的鉴权、请求参数和调用示例见 [使用文档](USAGE.md)。

通过 HTTP 调用 Codex CLI 的内置生图功能。服务一次处理一张图，也可以将图片上传到阿里云 OSS 并返回限时下载链接。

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

传入 `n` 可请求最多 4 张图。批量请求返回任务 ID，完成后通过查询任务获取下载链接。上传参考图使用 `multipart/form-data`，支持最多 4 张图。示例见 [使用文档](USAGE.md)。

| 状态码 | 含义 |
| --- | --- |
| `400` | 请求 JSON 或提示词无效 |
| `401` | 缺少有效的 Bearer token |
| `413` | 请求体或参考图超过大小限制 |
| `415` | 请求类型应为 `application/json` 或 `multipart/form-data` |
| `429` | 已有生图任务正在运行 |
| `502` | Codex 生图或 OSS 上传失败 |
| `503` | 请求链接模式，但服务未启用 OSS |
| `504` | 生图或上传超时 |

## 部署到 Linux

在服务器构建，或在开发机交叉编译。以下以 Linux x86-64 为例，ARM64 服务器使用 `GOARCH=arm64`。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o codexapi .
```

将二进制安装到 `/usr/local/bin/codexapi`，并在服务用户的 `PATH` 中安装 Codex CLI。使用专用系统用户 `codexapi`，确保该用户有可写的 home 目录，再以该用户登录 Codex。无图形界面的服务器可以执行 `codex login --device-auth`。服务默认从该用户的 `~/.codex` 读取 Codex 登录状态，也可通过绝对路径 `CODEX_HOME` 指定目录。

创建仅 root 可读的 `/etc/codexapi.env`（权限 `0600`），写入一行 `CODEX_API_TOKEN=<openssl rand -hex 32 的输出>`。此 token 只用于 HTTP 鉴权。更新文件后重启服务即可更换 token。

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

从外部网络调用时，通过 HTTPS 反向代理访问 `127.0.0.1:8080`。代理需转发 `Authorization`，允许约 25 MiB 的表单请求，并为带参考图的同步请求留出最多 270 秒的代理超时。

### 启用 OSS 下载链接

为服务配置 `CODEX_OSS_BUCKET`、`CODEX_OSS_REGION`、`CODEX_OSS_DOWNLOAD_HOST`、`OSS_ACCESS_KEY_ID` 和 `OSS_ACCESS_KEY_SECRET`。将配置放到仅 root 可读的 `EnvironmentFile`，再重启服务。OSS 密钥需要该私有桶 `generated/` 前缀下的 `oss:PutObject` 和 `oss:GetObject` 权限。

下载域名通过 ESA 的 HTTPS 回源指向 OSS 桶域名，回源 Host 使用 OSS 桶域名，保留签名查询参数。为该子域名配置绕过缓存，让每个请求都由 OSS 校验签名及有效期。为 `generated/` 配置生命周期以清理已过期的图片。
