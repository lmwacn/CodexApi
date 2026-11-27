# Codex 生图 API 使用文档

调用 `POST /v1/images/generations`，可根据文字和参考图生成一张或多张 PNG。国内调用建议用 `url` 模式，通过独立的下载域名获取图片。

## 鉴权和请求参数

将分配给你的 HTTP token 配置为环境变量 `CODEX_API_TOKEN`。提交生图和查询任务都需要 `Authorization: Bearer <token>`。纯文字请求使用 `application/json`，上传参考图使用 `multipart/form-data`。

部署方可为每个调用方发独立的 Key。批量任务需要用提交任务的 Key 查询。已纳入用量记录的生图请求会在响应头返回 `X-Request-ID`，可用它与部署方核对请求结果。

将 `CODEX_API_BASE_URL` 设为部署地址。本地默认地址为 `http://127.0.0.1:8080`，远程调用请使用部署方提供的 HTTPS 地址。以下命令在 Bash 和 Zsh 中可用。

```sh
CODEX_API_BASE_URL=http://127.0.0.1:8080
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `prompt` | 字符串，必填 | 描述想要的图片，例如主体、构图和风格。去除首尾空白后不能为空。 |
| `n` | 整数，选填 | 生成张数，可填 1 到 4，默认 1。 |
| `response_format` | 字符串，选填 | 单张默认返回 `png`，也可选 `url`。多张默认返回下载链接，使用 `url` 或省略该字段。 |
| `reference_images` | 文件，选填 | 仅用于表单。每张图使用一个同名字段，按提交顺序传给 Codex，最多 5 张。 |
| `reference_objects` | 字符串数组，选填 | 仅用于 JSON。填写已配置 OSS 或 COS 桶的对象键，按顺序传给 Codex，最多 5 个。 |

每个 JSON 请求接收一个对象，大小上限为 16 KiB。参考图支持 PNG 和 JPEG，每张最多 6 MiB，宽高各不超过 4096 像素。使用 `curl -F` 时由 curl 自动设置表单请求头。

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

## 使用多张参考图生成多张图片

一次提交两张参考图并生成两张成品。整批只启动一次 Codex 会话。Codex 先理解给定的提示词和参考图，再为各张成品选择相关参考图并逐张出图。若需要一一对应，请在提示词中明确给出对应关系。纯文字批量生成也可以使用 JSON，例如 `{"prompt":"两张风格不同的湖边公园插画","n":2}`。需要单张带参考图时，省略 `n` 或填写 `1`，服务会同步返回结果。

```sh
job=$(curl --fail --silent --show-error --max-time 75 \
  -H "Authorization: Bearer ${CODEX_API_TOKEN:?请先配置 HTTP token}" \
  --form-string 'prompt=参考第一张图的配色和第二张图的构图，生成白底海报' \
  --form-string 'n=2' \
  -F 'reference_images=@colors.png' \
  -F 'reference_images=@layout.jpg' \
  "${CODEX_API_BASE_URL%/}/v1/images/generations") &&
job_id=$(printf '%s\n' "$job" | jq -er '.id')
```

服务接收批量请求后立即返回 `202 Accepted`，响应体包含 `id`、`status`、`total` 和 `completed`。每隔几秒查询一次进度。

```sh
curl --fail --silent --show-error --max-time 15 \
  -H "Authorization: Bearer ${CODEX_API_TOKEN:?请先配置 HTTP token}" \
  "${CODEX_API_BASE_URL%/}/v1/images/jobs/${job_id:?请先提交任务}"
```

| `status` | 含义 |
| --- | --- |
| `running` | 正在生成或上传。`completed` 表示已上传的张数。Codex 会话结束后，服务开始上传。 |
| `succeeded` | 全部完成，按顺序读取 `images` 中的 `url` 和 `expires_at`。 |
| `partial` | 遇到错误后停止，`images` 包含已经成功的结果，`error` 说明失败原因。 |
| `failed` | 没有可下载的结果，查看 `error`。 |

任务结束后可在 15 分钟内查询结果并下载。任务状态保存在内存中，服务重启后需要重新提交尚未完成的任务。

## 使用对象存储里的参考图

由部署方配置参考图桶和允许的前缀后，可用 JSON 提交对象键。查询批量任务时仍使用上面的接口。

```json
{
  "prompt": "参考第一张图的配色和第二张图的构图，生成白底海报",
  "n": 2,
  "reference_objects": ["references/colors.png", "references/layout.jpg"]
}
```

对象图片和直接上传的文件适用相同的图片格式、大小和尺寸限制。超出配置前缀的对象键返回 `400`。

## 超时和错误处理

单张请求同步等待生图完成。纯文字单张请求建议使用 **215 秒**超时，上传参考图时建议使用 **275 秒**。服务一次处理一个生图请求或批量任务，忙时返回 `429`，此时仍可查询任务。链接模式下，如果只有下载失败，先在有效期内重试下载。

生图服务的错误响应包含 `error` 字段，例如 `{"error":"已有生图任务正在运行"}`。

| 状态码 | 处理方式 |
| --- | --- |
| `400` | 检查 JSON、`prompt` 和 `response_format`，并移除未定义字段。 |
| `401` | 检查生图 token 和 `Authorization` 请求头。 |
| 查询时 `404` | 检查任务 ID。任务可能已过期，或服务已重启。 |
| `413` | 缩短 JSON，或压缩参考图并检查上传数量。 |
| `415` | 使用 `application/json` 或 `multipart/form-data`。 |
| `429` | 等当前任务结束后再试。程序并行调用时，可在调用侧排队。 |
| `502` | 生图或上传失败。稍后可重新发起生图请求。 |
| `503` | 请确认当前服务已启用所需的存储功能。 |
| `504` | 生图、上传或读取参考图超时。确认是否需要重新提交后重试。 |
| 下载时 `403` | 检查 URL 是否完整，以及是否超过 `expires_at`。链接过期后需要重新发起生图请求。 |
