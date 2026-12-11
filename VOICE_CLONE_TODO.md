# VoiceCloneWeb 最小实现方案（v3）

> 目标：一个单进程 Go 服务，完成"APP 上传声音 demo → 提交一组文本 → 拿回一组音频"。
>
> 定位：**最小可用**。单机、单进程、单模型、SQLite + 本地目录，没有任何需要单独部署的中间件。
>
> 评审日期：2026-12-11

## 0. 结论先说

```text
APP ──multipart──► POST /v1/voices      → 存 demo 音频，返回 voice_id
   ──JSON──────► POST /v1/jobs        → 提交 texts[]，返回 job_id（202）
   ──轮询──────► GET  /v1/jobs/{id}   → 逐条返回进度和 audio_url
   ──GET──────► GET  /v1/audio/{token} → 下载音频（下载完即删）
```

一个 `go run` 起的进程里包含：HTTP 服务 + 任务队列（内存 channel）+ GPU 调用（gRPC）+ 输出清理。
外部只依赖 **SQLite 文件**、**一个本地目录**、**一个 Python 推理进程（Qwen3-TTS 0.6B Base）**。

### 0.1 相对 v2 砍掉了什么

| v2 有 | v3 处理 | 理由 |
| --- | --- | --- |
| PostgreSQL + Redis + NATS + S3 | SQLite + 本地目录 + 内存队列 | 单机不需要多进程解耦，也不需要跨实例共享状态 |
| 租户 / 用户 / 角色 | 单个静态 API Key | 不做账号体系，也不做多租户隔离 |
| 配额账户 + 流水 + 预扣退款 + 对账 | 全删 | 不做计费 |
| 审计日志 / 回调 / 幂等键 / 死信队列 | 全删 | 不做合规与重放治理 |
| 双引擎（Qwen3-TTS + Fun-CosyVoice）+ 能力矩阵 + 跨引擎禁降级 | 只接 Qwen3-TTS 0.6B Base | 一套依赖、一套 worker、一个镜像 |
| 音色 `uploading/preparing/ready` 三态 + binding | 上传完成即 `ready` | 零样本克隆不需要预先抽 embedding |
| 任务状态机（9 态 + 租约 + 心跳 + Reaper） | job/item 两态机（6 态），重启统一重置 | 单进程，进程活着就等于持有任务 |
| 批量合成 / 流式合成 / Admin API | 全删 | 不在最小范围内 |
| Outbox / Orchestrator | 进程内 goroutine | 一个进程不需要跨进程投递 |

**保留的少数工程措施**（都很轻，但不做会直接出线上事故）：静态 API Key、ffprobe 校验、
单条文本长度上限、队列上限、下载签名 token、重启后任务状态自愈、下载完删文件。

## 1. 系统形态

```text
┌─────────────────────────── 一个 Go 进程 ───────────────────────────┐
│                                                                    │
│  HTTP (net/http + chi)                                             │
│    POST /v1/voices        ─┐                                       │
│    POST /v1/jobs           │                                       │
│    GET  /v1/jobs/{id}      ├──► service ──► SQLite (data/app.db)   │
│    GET  /v1/audio/{token}  │        │                              │
│                            │        └──► data/voices/<id>/ref.wav  │
│                            │             data/out/<job>/<n>.wav   │
│                            ▼                                       │
│                    内存队列 chan jobID (容量 VC_MAX_QUEUE)          │
│                            │                                       │
│                            ▼                                       │
│                     worker goroutine × 1（GPU 串行）               │
│                            │ gRPC                                   │
└────────────────────────────┼───────────────────────────────────────┘
                             ▼
                 Python qwen3_tts_worker（Qwen3-TTS 0.6B Base）
```

关键约束：

- **HTTP 请求永远不阻塞在 GPU 上**。提交 job 只写库 + 塞队列，立刻返回 `202`。
- **一个 GPU、一条流水线**。默认并发 1，job 内部逐条串行合成，所以第 1 段好了 APP 就能先下载。
- **进程重启不等于任务丢失**。启动时把所有 `running` 的 item 重置为 `queued` 并重新入队，这是唯一的"崩溃恢复"，5 行 SQL。
- **大文件不进内存堆**。上传是 `multipart` 直接落盘（边读边写，超过上限立即中断）；下载是流式 `io.Copy`。20 MiB × N 个并发不能常驻内存。

### 1.1 技术选型

| 维度 | 选择 | 说明 |
| --- | --- | --- |
| HTTP | `net/http` + `chi` | 已有 |
| 存储 | **SQLite**（`modernc.org/sqlite`，纯 Go 无需 cgo） | `SetMaxOpenConns(1)` + `journal_mode=WAL` + `busy_timeout=5000`，彻底避免 `database is locked` |
| 文件 | 本地目录 `data/` | 元数据进库，字节进目录 |
| 队列 | 进程内 `chan string` | 不需要 broker |
| 推理 | gRPC（已有 proto） + Python worker | 只加载 `Qwen3-TTS-12Hz-0.6B-Base` |
| 鉴权 | 单个静态 Key（`X-Api-Key`） | 防止 GPU 被白嫖，10 行代码 |
| 日志 | `log/slog` JSON | 已有 |

## 2. API 契约（4 个接口）

所有接口除 `GET /health/live` 外都要带 `X-Api-Key: <VC_API_KEY>`，缺失或错误返回 `401`。

### 2.1 创建音色

```http
POST /v1/voices
Content-Type: multipart/form-data

file=<音频二进制>          必填，wav/mp3/m4a/flac/ogg，3–30 秒，≤20 MiB，采样率 ≥16 kHz
name=我的声音              可选，≤64 字符
transcript=参考音频的文字   可选，能明显提升克隆相似度
```

响应 `201`：

```json
{
  "voice_id": "v_01J9Z8K2",
  "status": "ready",
  "duration_ms": 8420,
  "sample_rate": 24000,
  "created_at": "2026-12-11T10:00:00Z"
}
```

行为：

- 落盘到 `data/voices/<voice_id>/reference.wav`，同时记录 SHA-256。
- 同步跑 ffprobe 校验容器/编码/时长/采样率/声道；再重采样到模型要求的采样率、裁掉首尾静音。
- **同步就绪，不跑 GPU**。Qwen3-TTS 是零样本克隆，参考音频在每次合成时使用，不需要预计算 embedding。
- 不合格返回 `422`：`too_short` / `too_long` / `too_much_silence` / `unsupported_format` / `sample_rate_too_low`，APP 应提示重录。
- 去重：同一 SHA-256 复用同一个 voice_id（可选，P1）。

### 2.2 提交合成

```http
POST /v1/jobs
Content-Type: application/json

{
  "voice_id": "v_01J9Z8K2",
  "texts": ["第一段话。", "第二段话。", "第三段话。"],
  "format": "wav",
  "speed": 1.0
}
```

响应 `202`：

```json
{
  "job_id": "j_01J9Z9AB",
  "status": "queued",
  "total": 3,
  "poll_url": "/v1/jobs/j_01J9Z9AB",
  "created_at": "2026-12-11T10:01:00Z"
}
```

限制（超限 `400` / `413`）：

| 项 | 上限 |
| --- | --- |
| `texts` 条数 | 1–20 |
| 单条字符数 | ≤ 500 |
| 总字符数 | ≤ 5000 |
| `format` | `wav` / `mp3`（不支持则 400，不静默降级） |
| 队列深度 | `VC_MAX_QUEUE`（默认 200），满了返回 `503 QUEUE_FULL` + `Retry-After` |

### 2.3 查询进度

```http
GET /v1/jobs/{job_id}
```

```json
{
  "job_id": "j_01J9Z9AB",
  "status": "running",
  "total": 3,
  "done": 1,
  "items": [
    {
      "index": 0,
      "status": "succeeded",
      "duration_ms": 3120,
      "audio_url": "/v1/audio/eyJqb2JfaWQiOiJqXzAx...",
      "expires_at": "2026-12-11T11:01:00Z"
    },
    { "index": 1, "status": "running" },
    { "index": 2, "status": "queued" }
  ]
}
```

- `items` 长度恒等于提交时的 `total`，顺序与 `texts` 一一对应。**APP 用 `index` 回填，不要依赖返回顺序。**
- job 状态：`queued` → `running` → `succeeded` | `partial` | `failed` | `expired`。
- item 状态：`queued` → `running` → `succeeded` | `failed` | `expired`。
- 单条失败不影响其他条；失败项带稳定错误码，APP 只重发失败的那条文本（新建一个 job），**不提供单条重试接口**。
- 轮询建议 1–2 秒一次；整个 job 的生命周期上限 `VC_JOB_TTL`（默认 1 小时）。

### 2.4 下载音频

```http
GET /v1/audio/{token}
```

- `token` 是服务端签发的 HMAC token（`base64url(payload).sig`），payload 只含 `job_id`、`index`、`exp`，**不签文件路径**，避免被改造成任意文件读取。
- 校验签名和过期时间 → 查库拿 `output_path` → 流式返回，`Content-Type: audio/wav`。
- **传输完成后删文件**（`io.Copy` 成功、无写错误才删），并记 `downloaded_at`。
- 保留 `VC_OUTPUT_GRACE`（默认 10 分钟）再物理删除。立即删的话，客户端解码失败或网络重试就再也拿不到了，只能重跑一遍 GPU —— 这是唯一一处"妥协"。
- 文件已删/已过期返回 `410 GONE`，`message` 提示"结果已过期，请重新提交该段文本"。
- 未被下载的结果按 `VC_OUTPUT_TTL`（默认 1 小时）由后台 goroutine 清理。

### 2.5 可选接口（P1，不做也能跑）

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| `GET` | `/v1/voices` | 列出已上传音色 |
| `DELETE` | `/v1/voices/{voice_id}` | 删除音色和 demo 文件 |
| `GET` | `/health/live` | 存活检查（不查依赖） |

### 2.6 一次完整调用的时序

```text
APP                                  服务                             Python worker
 │  POST /v1/voices (multipart)  ────►  落盘 + ffprobe + 重采样
 │  ◄──── 201 {voice_id}                 写 voices 表
 │
 │  POST /v1/jobs {texts[3]}    ────►  写 jobs/job_items, 塞队列
 │  ◄──── 202 {job_id, total:3}
 │
 │                                     worker 取 job
 │                                      ├─ item0 ──gRPC──►  合成
 │                                      ├─ 写 out/job/0.wav
 │  GET /v1/jobs/{id}          ────►   ◄── 返回 item0.audio_url
 │  GET /v1/audio/{token}      ────►   流式返回 + 标记下载
 │                                      ├─ item1 ...
 │  GET /v1/jobs/{id}          ────►   status=partial/succeeded
```

## 3. 数据模型

### 3.1 SQLite 表（3 张）

```sql
CREATE TABLE voices (
  id            TEXT PRIMARY KEY,
  name          TEXT NOT NULL DEFAULT '',
  transcript    TEXT NOT NULL DEFAULT '',
  sample_path   TEXT NOT NULL,
  sample_sha256 TEXT NOT NULL,
  duration_ms   INTEGER NOT NULL,
  sample_rate   INTEGER NOT NULL,
  created_at    TEXT NOT NULL
);

CREATE TABLE jobs (
  id          TEXT PRIMARY KEY,
  voice_id    TEXT NOT NULL REFERENCES voices(id),
  status      TEXT NOT NULL,
  total       INTEGER NOT NULL,
  done        INTEGER NOT NULL DEFAULT 0,
  created_at  TEXT NOT NULL,
  finished_at TEXT
);
CREATE INDEX idx_jobs_status ON jobs(status, created_at);

CREATE TABLE job_items (
  job_id        TEXT NOT NULL REFERENCES jobs(id),
  idx           INTEGER NOT NULL,
  text          TEXT NOT NULL,
  status        TEXT NOT NULL,
  output_path   TEXT,
  duration_ms   INTEGER,
  error_code    TEXT,
  error_message TEXT,
  downloaded_at TEXT,
  PRIMARY KEY (job_id, idx)
);
CREATE INDEX idx_items_status ON job_items(status, job_id);
```

不需要的表：`tenants`、`users`、`quota_*`、`idempotency_keys`、`outbox_events`、`audit_logs`、`callback_endpoints`、`voice_model_bindings`。

### 3.2 目录布局

```text
data/
├── app.db                          SQLite（WAL 模式，app.db-wal / app.db-shm 同目录）
├── voices/<voice_id>/reference.wav 音色 demo，永久保留（直到删除音色）
└── out/<job_id>/<idx>.wav          合成结果，临时
```

### 3.3 保留策略

| 数据 | 保留 | 清理方式 |
| --- | --- | --- |
| 音色 demo | 永久 | 仅 `DELETE /v1/voices` 时删 |
| 合成结果音频 | 下载后 grace 10 分钟 / 未下载 1 小时 | 后台 goroutine 每 5 分钟扫一次 |
| `jobs` / `job_items` 行 | job 结束后 1 小时 | 同上，随文件一起删（`text` 也一并清除） |

> 文本是用户隐私，只在 job 生命周期内落库，随 job 一起删。日志只记字符数和哈希，不记原文。

## 4. 运行机制

### 4.1 队列与并发

- 队列就是一个 `chan string`（jobID），容量 `VC_MAX_QUEUE`；满了 `POST /v1/jobs` 直接 `503`，不要无界增长。
- `VC_GPU_CONCURRENCY` 默认 1。多开只会让显存不稳、延迟抖动，单卡串行吞吐最高。
- job 内部逐条串行：`items[0]` 完成即可下载，不必等整个 job。
- 每个 job 只用 1 个 goroutine，`select` 监听 `ctx.Done()` 以便优雅退出。

### 4.2 崩溃恢复

启动时执行：

```sql
UPDATE job_items SET status='queued' WHERE status='running';
UPDATE jobs SET status='queued' WHERE status='running';
```

然后把所有 `queued` 的 job 重新塞进队列。因为单进程单 GPU，进程活着就等于持有任务，不需要租约/心跳/Reaper。

### 4.3 超时

| 环节 | 超时 | 超时后的处理 |
| --- | --- | --- |
| HTTP 读请求体 | 30 s | 中断上传 |
| 单条 gRPC 合成 | 120 s | item 标 `failed`，`error_code=TIMEOUT` |
| 下载响应 | 300 s | 关连接，**不删文件**（没传完） |
| 优雅关闭 | 25 s | 停止收新请求，等当前 item 结束 |

### 4.4 容量估算

单卡串行，令单条文本合成墙钟时间为 `T`（实测，0.6B 模型通常 1–4 秒/句）：

```text
单个 job 耗时      = N × T
整体排队等待        ≈ 队列中 job 数 × N_avg × T
每秒可处理条数      ≈ 1 / T
```

举例：`T = 3 s`、平均每 job 5 条 → 单卡约 **0.33 条/秒**，即每分钟 20 条、每小时 1200 条。
这个数字就是全部容量，**不需要压测平台，只需要实测一次 `T`**。

### 4.5 日志与指标（最小集）

- 每个 job 一行：`job_id`、`voice_id`、`total`、`ok`、`failed`、`elapsed_ms`。
- 每个 item 失败一行：`job_id`、`idx`、`error_code`、`elapsed_ms`。
- 一个 `/metrics`（Prometheus 文本）：队列深度、GPU 忙/闲、job 成功率、item P95 耗时。可选，不接也不影响功能。

## 5. 错误码

统一响应体：

```json
{ "error": { "code": "INVALID_ARGUMENT", "message": "texts[2] 超过 500 字符" } }
```

| HTTP | code | 场景 |
| --- | --- | --- |
| 400 | `INVALID_ARGUMENT` | 参数缺失、超长、`texts` 为空、`voice_id` 格式错 |
| 401 | `UNAUTHENTICATED` | `X-Api-Key` 缺失或错误 |
| 404 | `NOT_FOUND` | voice / job 不存在 |
| 410 | `GONE` | 音频已过期或已删除 |
| 413 | `PAYLOAD_TOO_LARGE` | 上传超过 20 MiB |
| 422 | `UNPROCESSABLE_AUDIO` | 格式不支持、时长不符、静音过多、采样率过低 |
| 429 | `TOO_MANY_REQUESTS` | 触发限流（按 Key 计数，进程内） |
| 503 | `QUEUE_FULL` | 队列已满 |
| 503 | `MODEL_UNAVAILABLE` | gRPC 连不上 worker 或熔断中 |
| 500 | `INTERNAL` | 其他，内部细节只进日志 |

item 级错误码（出现在 `items[].error_code`）：`TIMEOUT`、`MODEL_ERROR`、`OUTPUT_INVALID`、`INTERNAL`。

## 6. 目标目录结构

```text
VoiceCloneWeb/
├── cmd/server/main.go              # 唯一入口：API + worker + cleaner
├── internal/
│   ├── config/config.go            # 环境变量
│   ├── httpapi/                    # 路由、中间件、4 个 handler、DTO
│   ├── store/                      # sqlite.go（voices/jobs/items）+ migrate.sql
│   ├── blobs/                      # 本地目录读写、路径生成、签名 token
│   ├── tts/                        # gRPC client + 熔断 + 参考音频缓存
│   ├── worker/                     # 队列消费、item 循环、状态更新
│   └── audio/                      # ffprobe 探测 + 重采样
├── proto/tts.proto
├── model_workers/qwen3_tts_worker/ # FastAPI/gRPC server + Dockerfile
├── data/                           # 运行时生成，gitignore
├── deployments/Dockerfile
├── Makefile
├── .env.example
└── README.md
```

## 7. 现有代码怎么收敛

代码已经比 v2 少了一部分复杂度，但仍有大量未用到的抽象。按下面处理：

| 现有包 | 处理 | 说明 |
| --- | --- | --- |
| `internal/domain` | **精简保留** | 只留 `Voice`、`Job`、`JobItem`、`Error`；删 `quota`、`audit`、`outbox`、`callback`、`cursor`、`engine` 能力矩阵 |
| `internal/repository/memory` | **改造** | 直接换成 `internal/store/sqlite.go`；保留一个内存实现供单测 |
| `internal/repository/postgres` | **删除** | |
| `internal/queue/nats.go` | **删除** | |
| `internal/queue/memory.go` | 保留思路，简化 | 去掉 ack/dlq 语义，只留 `chan string` |
| `internal/ratelimit/redis.go` | **删除** | 留进程内计数 |
| `internal/storage/s3.go` | **删除** | 换成 `internal/blobs`（本地目录 + HMAC token） |
| `internal/security/jwt.go`、`ssrf.go`、`signature.go` | **删除** | 只留静态 Key 比对 + 下载 token 的 HMAC |
| `internal/security/box.go` | **删除** | 不再加密文本以外的字段；如需加密可保留 |
| `internal/service/*` | **合并** | `upload/voice/synthesis/quota/callback/moderation` → 一个 `service` 包（2 个文件） |
| `internal/orchestrator/` | **删除** | 进程内不需要 |
| `internal/inference/{registry,engine,mock}.go` | **精简** | 只留一个 client + 熔断；删多引擎路由和多版本 |
| `internal/worker/runner.go` | **重写** | 514 行的租约/心跳/重试逻辑 → 约 120 行的"取 job 逐条跑" |
| `internal/observability` | 保留 | logger + metrics，够用 |
| `internal/migrate` | **删除** | 建表语句直接内嵌，启动时 `CREATE TABLE IF NOT EXISTS` |
| `migrations/*.sql` | **删除** | 同上 |
| `model_workers/fun_cosyvoice_worker` | **删除** | |
| `proto/` | **精简** | 只留 `Synthesize` 和 `Health` |
| `test/e2e` | 保留并改写 | mock 推理跑全链路 |
| `docs/` | **大部分删除** | 只留 `openapi.yaml` 和 `app-integration.md`，按新契约重写 |

## 8. 任务清单

> 完成定义（全局）：`go vet` + `go test -race ./...` 通过；新接口更新 `docs/openapi.yaml`；改动涉及状态机/清理的补一致性测试。

### T01 冻结最小契约

- [x] T01.1 写 `docs/openapi.yaml`：4 个接口 + 10 个错误码 + 全部上限值。
- [x] T01.2 确定 `format`、`speed` 是否进 MVP（建议：`format` 要，`speed` 先不要）。
- [x] T01.3 确定音频参数：输出 24 kHz 单声道 WAV（与模型原生输出一致，避免额外转码）。
- [x] T01.4 定稿 `.env.example`，所有上限值都可配。
- [x] T01.5 在 `docs/app-integration.md` 写清楚：轮询间隔、`index` 回填、`410` 后重发。

### T02 单进程骨架

- [x] T02.1 `cmd/server/main.go` 依次装配：config → logger → sqlite → blobs → tts client → worker goroutine → cleaner goroutine → HTTP server。
- [x] T02.2 任一依赖初始化失败直接退出，不进入半可用状态。
- [x] T02.3 `SIGTERM` 优雅关闭：停止收新请求 → 关闭队列 → 等当前 item → 关 DB。
- [x] T02.4 HTTP 硬化：`ReadHeaderTimeout`、`ReadTimeout`、`WriteTimeout`、`IdleTimeout`、`MaxHeaderBytes`。
- [x] T02.5 中间件顺序：`recover → requestID → auth → rateLimit → bodyLimit`。
- [x] T02.6 `panic` 恢复：记堆栈进日志，对外只返回 `500 INTERNAL`。

### T03 SQLite + 本地文件

- [x] T03.1 用 `modernc.org/sqlite`，`SetMaxOpenConns(1)`，`journal_mode=WAL`，`busy_timeout=5000`。
- [x] T03.2 启动执行建表 SQL（`CREATE TABLE IF NOT EXISTS` + 索引）。
- [x] T03.3 实现 `CreateVoice / GetVoice / CreateJob / GetJob / UpdateItem / ResetRunning / PurgeExpired`。
- [x] T03.4 所有状态更新带 `WHERE status=?` 条件，避免重复处理（例如 item 从 `queued` 才能进 `running`）。
- [x] T03.5 目录初始化时 `MkdirAll`，权限 `0750`；文件名由服务端生成，不接受用户输入路径。
- [x] T03.6 磁盘空间检查：剩余不足 `VC_MIN_FREE_DISK`（默认 1 GiB）时拒新 job。

### T04 音色上传与校验

- [x] T04.1 `POST /v1/voices` 用 `http.MaxBytesReader` + `multipart.Reader` 边读边写盘，超限立即中断并删除半截文件。
- [x] T04.2 ffprobe 在受限子进程里跑（`exec.CommandContext`，超时 10 s，限制输出大小），不信任客户端声明的 Content-Type。
- [x] T04.3 校验：时长 3–30 s、采样率 ≥16 kHz、声道 ≤2、静音占比 ≤70%、非削波。
- [x] T04.4 重采样到 24 kHz 单声道、裁首尾静音，写入 `data/voices/<id>/reference.wav`；记录 SHA-256。
- [x] T04.5 不合格返回 `422` + 具体原因码，APP 直接提示重录。
- [x] T04.6 单测：伪造容器头、超长音频、全静音、立体声、8 kHz 各类负向用例。

### T05 异步 job 与崩溃恢复

- [x] T05.1 `POST /v1/jobs`：校验 voice 存在、长度上限、`format` 合法 → 一个事务里写 `jobs` + 全部 `job_items`（`queued`）。
- [x] T05.2 队列满（`len(chan) == cap` 或计数器超限）返回 `503 QUEUE_FULL` + `Retry-After: 5`。
- [x] T05.3 入队用非阻塞 `select` + `default`，满了要回滚刚写的 job 状态为 `failed`（或直接先判队列再写库）。
- [x] T05.4 启动时 `ResetRunning` 并把所有 `queued` job 重新入队。
- [x] T05.5 并发测试：20 个 job 同时提交，验证每个 item 只被合成一次、状态不串。
- [x] T05.6 进程被 `kill -9` 后重启，验证 `running` 任务自动恢复。

### T06 接入 Qwen3-TTS

- [x] T06.1 `proto/tts.proto` 精简为 `Synthesize(stream? no)`：`{voice_ref_path 或 audio_bytes, transcript, text, format, sample_rate}` → `{audio_bytes | output_path, duration_ms}`。
- [x] T06.2 音频传递走**共享本地目录**（worker 与 API 同机时最简单）或 gRPC 流；不要传 base64。
- [x] T06.3 `internal/tts`：连接池 1 条连接、单条 120 s 超时、连续 3 次失败进入 30 s 熔断（返回 `MODEL_UNAVAILABLE`）。
- [x] T06.4 worker 侧**参考音频缓存**：以 `voice_id + sha256` 为 key 做 LRU（容量 8），避免每句都重新编码参考音频。
- [x] T06.5 Python worker 加载 `Qwen3-TTS-12Hz-0.6B-Base`，启动预热一次，暴露 `/health`。
- [x] T06.6 输出校验：能被解码、时长 > 0、不是全静音；不合格返回 `OUTPUT_INVALID` 并删文件。
- [x] T06.7 显存不足（OOM）返回 `MODEL_ERROR`，进程按 supervisor 策略重启，不静默返回空文件。

### T07 API、下载与清理

- [x] T07.1 `GET /v1/jobs/{id}`：返回 `items[]` 完整占位，`succeeded` 项现签 `audio_url`。
- [x] T07.2 下载 token：`HMAC-SHA256(secret, job_id|idx|exp)`，`exp` 取 `min(文件TTL, now+15m)`；token 无状态，不查表校验。
- [x] T07.3 `GET /v1/audio/{token}`：验签 → 查库 → `io.Copy` 流式返回；**写成功后才**标记 `downloaded_at`。
- [x] T07.4 已删/过期返回 `410 GONE`，不返回空文件。
- [x] T07.5 cleaner goroutine 每 5 分钟：删 `downloaded_at + grace` 已过的文件、删 `created_at + ttl` 已过的文件、把超期 job 标 `expired`、删除过期 `jobs/job_items` 行。
- [x] T07.6 job 全部 item 结束后计算 `succeeded` / `partial` / `failed` 并写 `finished_at`。
- [x] T07.7 `DELETE /v1/voices/{id}`：删 demo 文件 + 标记音色删除；已有 job 不受影响。
- [x] T07.8 测试：token 篡改、token 过期、重复下载、下载中途断开（不应删文件）。

### T08 部署与验收

- [x] T08.1 多阶段 Dockerfile：静态编译，非 root，`data/` 挂卷，镜像里不含模型权重。
- [x] T08.2 `model_workers/qwen3_tts_worker/Dockerfile`：CUDA 基础镜像，锁定 Python/PyTorch 版本与权重 SHA-256。
- [x] T08.3 `docker-compose.yml`：`api` + `qwen3-tts`（GPU）+ 一个共享 volume，一条命令起来。
- [x] T08.4 `make run` / `make test` / `make test-race` / `make e2e` / `make docker`。
- [x] T08.5 e2e（mock 推理，无需 GPU）：上传 → 3 条文本 → 轮询 → 下载 3 个文件 → 校验 WAV 头 → 验证文件被删。
- [ ] T08.6 真实 GPU 冒烟：1 个音色 + 3 条中文文本，人工听 3 个音频，记录单条耗时 `T`。
- [x] T08.7 README 写清楚：环境变量表、启动步骤、`T` 的实测值、容量上限、失败排查。

## 9. 验收清单

- [ ] 新机器上 `git clone` → 配好 `.env` → `docker compose up` → 5 分钟内跑通完整流程。
- [x] 上传一段 10 秒录音，能拿到 `voice_id` 并立刻用于合成，无需等待。
- [x] 提交 3 条文本，`items` 长度恒为 3，`index` 与输入顺序一一对应。
- [x] 第 1 条完成时就能下载，不必等第 3 条。
- [x] 下载成功后 10 分钟内文件消失，再访问返回 `410`。
- [x] `kill -9` 后重启，正在跑的 job 能继续，不出现永久 `running`。
- [x] 队列打满时返回 `503` 而不是 OOM。
- [x] 上传 100 MB 文件被 `413` 拒绝，且不留半截文件。
- [x] 无 GPU 时返回 `503 MODEL_UNAVAILABLE`，不是 `500`。

## 10. 明确不做

以下能力**不在本项目范围内**，需要时另立项目或加装外部服务：

- 账号、登录、Token 签发与刷新（APP 自己的身份服务负责）
- 计费、配额、退款、对账、账单
- 审计、合规、AI 内容标识、水印、授权撤销流程
- 回调 / Webhook / 消息推送
- 多租户隔离、多用户权限
- 批量管理后台、Admin API
- 流式合成、实时对话
- 第二个模型（Fun-CosyVoice）、模型路由、跨引擎切换
- 多实例部署、水平扩容、异地容灾
- 内容审核与文本脱敏（仅做长度和字符校验）

## 11. 风险与取舍

| 取舍 | 代价 | 缓解 |
| --- | --- | --- |
| 单进程、单实例 | 不能水平扩容，重启有短暂不可用 | 单卡本身就是瓶颈，扩 API 副本无意义；重启 < 5 秒 |
| SQLite 单写者 | 写并发上限约几百 TPS | 瓶颈在 GPU，不在 DB；`SetMaxOpenConns(1)` 消除锁冲突 |
| GPU 串行 | 长 job 会拖慢后面的 job | 限制每 job ≤20 条；队列满返回 `503` 让客户端稍后重试 |
| 下载后删文件 | 客户端重下会 `410` | 保留 10 分钟宽限；`410` 时重发该条文本 |
| 不加幂等键 | 客户端重试可能重复合成 | 只浪费 GPU，不涉及扣费；APP 侧用 `request_id` 自行去重 |
| 不加密文本 | 明文存 SQLite | 只在 job 生命周期内存在，随 job 删除；DB 文件权限 `0600` |
| 静态 API Key | 泄露即全部暴露 | 单 Key 可随时轮换；部署在内网/反代后 |

## 12. 修订记录

- 2026-12-11（v3）：按"最小可用"重写。砍掉 PostgreSQL/Redis/NATS/S3、租户与配额、退款对账审计、回调幂等、双引擎、任务租约与死信；改为单进程 + SQLite + 本地目录 + 单模型 + 异步 job 轮询 + 下载后删除。
- 2026-12-11（v2）：完成原评审，修正自建鉴权、Redis 配额主账本、跨模型自动降级、回调 SSRF 等问题。已被 v3 取代。
