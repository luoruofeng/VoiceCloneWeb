# APP 接入文档

## 1. 基础约定

- Base URL：`https://api.example.com`
- 鉴权：所有请求带 `X-Api-Key: <VC_API_KEY>`，缺失或错误返回 `401 UNAUTHENTICATED`。
- JSON 请求/响应使用 UTF-8；时间均为 UTC RFC3339。
- 可选请求头 `X-Request-Id`（8–64 位字母数字/`-`/`_`），响应会回显，便于排障。
- 限流：创建音色与提交任务各 30 次/分钟，按路由计数；触发返回 `429` 与 `Retry-After`。

### 1.1 MVP 契约决策

- `format` 保留在契约内，但 MVP 只接受 `wav`（服务端统一输出 24 kHz 单声道 WAV）。
  传 `mp3` 会返回 `400 INVALID_ARGUMENT`，不做静默降级。
- `speed` 不进入 MVP：请求体不接受该字段，发了会按未知字段返回 `400`。
  需要变速请在 APP 侧处理。
- 请求体严格解码：任何未声明的字段都会被拒绝，避免"看起来生效其实被忽略"。

## 2. 完整流程

```text
1. POST /v1/voices            上传参考音频（multipart）→ voice_id（立即可用）
2. POST /v1/jobs              提交 texts[] → 202 + job_id
3. GET  /v1/jobs/{job_id}     轮询 → items[]，成功项带 audio_url
4. GET  <audio_url>           下载 WAV（15 分钟内有效）
```

参考音频与文本是一次性的输入，音频按段返回：**提交 N 条文本，就得到 N 个音频**，
用 `items[].index` 与之对应。

### 2.1 上传参考音频

```bash
curl -sS -X POST https://api.example.com/v1/voices \
  -H "X-Api-Key: $API_KEY" \
  -F "file=@reference.wav" \
  -F "name=我的声音" \
  -F "transcript=参考音频的文字内容"
```

响应 `201`：

```json
{
  "voice_id": "v_01J9Z8K2ABCDEF",
  "name": "我的声音",
  "status": "ready",
  "duration_ms": 8420,
  "sample_rate": 24000,
  "created_at": "2026-12-11T10:00:00Z"
}
```

要求：WAV / MP3 / M4A / FLAC / OGG，≤20 MiB，3–30 秒，采样率 ≥16 kHz，声道 ≤2，
静音占比 ≤70%，不能削波。不合格返回 `422 UNPROCESSABLE_AUDIO`，`message` 里是原因码
（如 `audio_too_short,too_much_silence`、`sample_rate_too_low`、`unsupported_format`），
应提示用户重录，而不是重试同一个文件。

服务端会把通过校验的音频统一转成 **24 kHz 单声道 WAV**、裁掉首尾静音后保存为
`data/voices/<voice_id>/reference.wav`，因此 APP 不需要自行转码，上传原始录音即可。

`transcript` 是参考音频的文字内容，填了能明显提升克隆相似度。

### 2.2 提交文本数组

```bash
curl -sS -X POST https://api.example.com/v1/jobs \
  -H "X-Api-Key: $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "voice_id": "v_01J9Z8K2ABCDEF",
    "texts": ["欢迎使用语音克隆服务。", "这是第二段。", "这是第三段。"]
  }'
```

响应 `202`：

```json
{
  "job_id": "j_01J9Z9ABCDEF",
  "status": "queued",
  "total": 3,
  "poll_url": "/v1/jobs/j_01J9Z9ABCDEF",
  "created_at": "2026-12-11T10:01:00Z"
}
```

限制：1–20 条，单条 ≤500 字符，总计 ≤5000 字符；`format` 只支持 `wav`（24 kHz 单声道）。
超限返回 `400 INVALID_ARGUMENT`；队列满返回 `503 QUEUE_FULL`，按 `Retry-After` 稍后重试。

### 2.3 轮询

```bash
curl -sS https://api.example.com/v1/jobs/$JOB_ID -H "X-Api-Key: $API_KEY"
```

```json
{
  "job_id": "j_01J9Z9ABCDEF",
  "status": "running",
  "total": 3,
  "done": 1,
  "created_at": "2026-12-11T10:01:00Z",
  "items": [
    {
      "index": 0,
      "status": "succeeded",
      "duration_ms": 3120,
      "audio_url": "/v1/audio/eyJqb2JfaWQiOiJqXzAxSjlaO...",
      "expires_at": "2026-12-11T10:16:00Z"
    },
    { "index": 1, "status": "running" },
    { "index": 2, "status": "queued" }
  ]
}
```

- `items` 长度恒等于 `total`，`index` 与提交顺序一一对应，**不要依赖返回顺序**。
- job 状态：`queued` → `running` → `succeeded` | `partial` | `failed` | `expired`。
- item 状态：`queued` → `running` → `succeeded` | `failed` | `expired`。
- **逐条返回**：第 1 条成功时就能下载，不必等整个 job 结束。
- 轮询间隔建议 1–2 秒；单条失败不影响其他条。

item 失败时带稳定错误码：`TIMEOUT`（超过 120 秒）、`MODEL_ERROR`（worker 故障）、
`OUTPUT_INVALID`（输出无效）、`INTERNAL`。失败项只重发该条文本（新建一个 job）。

### 2.4 下载

```bash
curl -sS https://api.example.com/v1/audio/<token> -H "X-Api-Key: $API_KEY" -o out-0.wav
```

- `audio_url` 15 分钟内有效，可重复下载；过期或已清理返回 `410 GONE`。
- 服务端记录下载时间后，文件在宽限期（默认 10 分钟）后删除；返回 `410` 时重新提交该条文本。
- 下载中断（连接断开）不会消耗链接，可重试。

### 2.5 删除音色

```bash
curl -sS -X DELETE https://api.example.com/v1/voices/$VOICE_ID -H "X-Api-Key: $API_KEY"
```

返回 `204`。删除后该音色不能再用于新任务，已提交的任务不受影响。

## 3. 错误码

| HTTP | code | 场景 |
| --- | --- | --- |
| 400 | `INVALID_ARGUMENT` | 参数缺失、超长、格式不支持、`texts` 为空 |
| 401 | `UNAUTHENTICATED` | `X-Api-Key` 缺失或错误 |
| 404 | `NOT_FOUND` | voice / job 不存在 |
| 410 | `GONE` | 音频过期或已删除 |
| 413 | `PAYLOAD_TOO_LARGE` | 上传超过 20 MiB |
| 422 | `UNPROCESSABLE_AUDIO` | 音频格式、时长、采样率、静音或削波不合格 |
| 429 | `TOO_MANY_REQUESTS` | 触发限流 |
| 503 | `QUEUE_FULL` | 队列已满 |
| 503 | `MODEL_UNAVAILABLE` | worker 不可用或熔断中 |
| 500 | `INTERNAL` | 其他，内部细节只进日志 |

统一响应体：

```json
{ "error": { "code": "INVALID_ARGUMENT", "message": "texts[2] exceeds 500 characters", "request_id": "..." } }
```

## 4. 客户端建议

- 上传前在本地压缩到 24 kHz 单声道 WAV，3–30 秒，可显著减少传输时间与拒收率。
- 一次最多 20 条：长文请拆成多批，按 `index` 拼回顺序。
- 排队时长 ≈ `串行耗时 T × 队列中待处理条数`；`T` 由部署方实测给出，高峰期应容忍数十秒。
- 对 `503`、`429` 使用指数退避；对 `410` 重新提交该条文本，不要重试同一个 URL。
