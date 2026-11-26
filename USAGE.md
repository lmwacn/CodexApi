# Codex 生图 API 使用文档

调用 `POST /v1/images/generations`，每次根据文字描述生成一张 PNG。国内调用建议用 `url` 模式，通过独立的下载域名获取图片。

## 鉴权和请求参数

将分配给你的 HTTP token 配置为环境变量 `CODEX_API_TOKEN`。生图请求使用 `Authorization: Bearer <token>` 和 `Content-Type: application/json`。

将 `CODEX_API_BASE_URL` 设为部署地址。本地默认地址为 `http://127.0.0.1:8080`，远程调用请使用部署方提供的 HTTPS 地址。以下命令在 Bash 和 Zsh 中可用。

```sh
CODEX_API_BASE_URL=http://127.0.0.1:8080
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `prompt` | 字符串，必填 | 描述想要的图片，例如主体、构图和风格。去除首尾空白后不能为空。 |
| `response_format` | 字符串，选填 | `url` 返回下载链接。`png` 返回 PNG 文件，也可省略该字段。 |

请求体上限为 16 KiB。每个请求只接收一个 JSON 对象。

## 获取链接并下载图片

用 `curl` 发起请求，用 `jq` 读取响应中的 `url`。成功下载后，图片保存在当前目录的 `image.png`。

```sh
result=$(curl --fail --silent --show-error --max-time 215 \
  -H "Authorization: Bearer ${CODEX_API_TOKEN:?请先配置 HTTP token}" \
  -H 'Content-Type: application/json' \
  --data '{"prompt":"湖边公园的春日插画，下午的暖光，画面中没有文字","response_format":"url"}' \
  "${CODEX_API_BASE_URL%/}/v1/images/generations") &&
image_url=$(printf '%s\n' "$result" | jq -er '.url | strings | select(startswith("https://"))') &&
curl --fail --silent --show-error --max-time 60 \
  "$image_url" --output image.png
```

生图成功后返回 `200 OK` 和 `application/json`，格式如下。示例链接只展示字段结构。

```json
{
  "url": "https://images.example.com/generated/example.png?x-oss-signature=example",
  "expires_at": "2026-11-27T08:15:00Z"
}
```

`expires_at` 为 UTC 时间。链接自签发起有效 **15 分钟**。使用完整 URL 发起 HTTPS GET，保留全部查询参数。下载请求无需携带生图 token。有效链接可由持有者使用，请避免将它写入日志或公开分享。

## 直接接收 PNG

```sh
curl --fail --silent --show-error --max-time 215 \
  -H "Authorization: Bearer ${CODEX_API_TOKEN:?请先配置 HTTP token}" \
  -H 'Content-Type: application/json' \
  --data '{"prompt":"白色背景上的蓝色圆形，简洁的矢量风格"}' \
  "${CODEX_API_BASE_URL%/}/v1/images/generations" \
  --output image.png
```

成功响应为 `200 OK`，`Content-Type` 是 `image/png`，响应体是 PNG 二进制。

## 超时和错误处理

接口会同步等待生图完成。建议将生图请求的客户端超时设为 **215 秒**。服务一次处理一个生图请求，忙时返回 `429`。链接模式下，如果只有下载失败，先在有效期内重试下载。

生图服务的错误响应包含 `error` 字段，例如 `{"error":"已有生图任务正在运行"}`。

| 状态码 | 处理方式 |
| --- | --- |
| `400` | 检查 JSON、`prompt` 和 `response_format`，并移除未定义字段。 |
| `401` | 检查生图 token 和 `Authorization` 请求头。 |
| `413` | 缩短请求体，使其低于 16 KiB。 |
| `415` | 将请求的 `Content-Type` 设为 `application/json`。 |
| `429` | 等当前任务结束后再试。程序并行调用时，可在调用侧排队。 |
| `502` | 生图或上传失败。稍后可重新发起生图请求。 |
| `503` | 当前服务未启用链接模式。可改用 `png`。 |
| `504` | 生图或上传超时。确认是否需要再生成一张图后重试。 |
| 下载时 `403` | 检查 URL 是否完整，以及是否超过 `expires_at`。链接过期后需要重新发起生图请求。 |
