# Voice Clone Web

APP 声音克隆的最小后端：**一个 Go 进程**，上传参考音频 → 提交一组文本 → 拿回一组音频。
单机、单模型（Qwen3-TTS 0.6B Base）、SQLite + 本地目录，不需要 PostgreSQL / Redis / NATS / 对象存储。

- **HTTP 从不阻塞在 GPU 上**：提交只写库 + 入队，立刻返回 `202`。
- **GPU 串行、逐条交付**：一个 worker 顺序处理，第 1 条完成即可下载，不必等整批结束。
- **崩溃可恢复**：重启时把 `running` 重置为 `queued` 并重新入队。
- **大文件不进内存**：上传边读边落盘，下载流式 `io.Copy`。
- **本地即可跑通**：默认 `mock` 推理不需要 GPU、权重和 worker。

## 目录

- [一、核心逻辑](#一核心逻辑)：系统怎么运转、每个状态代表什么
- [二、快速开始](#二快速开始)：三种启动方式与模型权重
- [三、使用指南](#三使用指南)：完整调用示例与接口一览
- [四、数据布局与保留策略](#四数据布局与保留策略)
- [五、配置](#五配置)
- [六、耗时与容量](#六耗时与容量)
- [七、测试与验收](#七测试与验收)
- [八、失败排查](#八失败排查)

---

## 一、核心逻辑

### 1.1 整体架构

```text
APP ──multipart──► POST /v1/voices      ──► data/voices/<id>/reference.wav
    ──JSON──────► POST /v1/jobs        ──► SQLite (jobs/job_items) + 内存队列
    ──轮询──────► GET  /v1/jobs/{id}   ──► items[]（含短时 audio_url）
    ──GET──────► GET  /v1/audio/{token} ──► 流式返回 WAV，下载后按宽限期删文件
                                                    │
                                   worker goroutine ─┴─ gRPC ──► Qwen3-TTS worker
                                                    │                （只传文件绝对路径）
                                   cleaner goroutine ──► 每 5 分钟清理过期结果与任务行
```

一个 Go 进程内包含四部分：

| 组件 | 职责 |
| --- | --- |
| HTTP API | 鉴权、限流、参数校验、上传/查询/下载 |
| 内存队列 + worker goroutine | 单个消费者顺序处理 job，每条文本单独落库 |
| 推理客户端 | `mock` 直接写测试音；`grpc` 调用 Python Qwen3-TTS worker（含超时与熔断） |
| SQLite + 本地目录 | 元数据存 `data/app.db`，音频存 `data/voices`、`data/out` |

API 与 worker 通过 **gRPC 只交换控制信息和绝对路径**，音频字节不经过网络：
本机运行时两边都能访问 `./data`；Docker Compose 下两边挂载同一个 `vc-data` 卷。
因此部署时 API 与 worker 必须共享同一个数据目录。

### 1.2 一次完整的业务流程

```text
1. POST /v1/voices          上传参考音频 → 校验、标准化 → 201 voice_id（立即可用，不占 GPU）
2. POST /v1/jobs            提交 voice_id + texts[] → 校验、写库、入队 → 202 job_id
3. GET  /v1/jobs/{job_id}   轮询 → items[] 与输入一一对应；成功项带 audio_url
4. GET  <audio_url>         下载 WAV；链接短时有效，下载后进入宽限期
```

**输入 N 条文本，就得到 N 个音频**，通过 `items[].index` 与提交顺序对应。
参考音频与文本都是一次性输入，服务端不保存“常用模板”，每次合成都是一次新的 job。

### 1.3 上传参考音频的逻辑

`POST /v1/voices` 的目标是**当场判断这段录音能不能用，并统一成模型需要的格式**：

1. **流式落盘**：multipart 的 `file` 部分边读边写到 `voices/<id>/reference.staging`，
   全程不缓存在内存；超过 `VC_STORAGE_MAX_UPLOAD_MB`（默认 20 MB）返回 `413`，并删掉半截文件。
2. **真实格式校验**：用 `ffprobe` 检测实际容器与编解码器，不信任客户端文件名。
   支持 PCM WAV / MP3 / AAC(M4A) / FLAC / Opus / Ogg Vorbis；其他格式返回
   `422`，`message` 含 `unsupported_format`。
3. **质量门槛**：任一项不满足即 `422 UNPROCESSABLE_AUDIO`，`message` 列出原因码：

   | 检查项 | 默认门槛 | 配置项 |
   | --- | --- | --- |
   | 时长 | 3–30 秒 | `VC_AUDIO_MIN_SECONDS` / `VC_AUDIO_MAX_SECONDS` |
   | 采样率 | ≥ 16 kHz | `VC_AUDIO_MIN_SAMPLE_RATE` |
   | 声道数 | ≤ 2 | `VC_AUDIO_MAX_CHANNELS` |
   | 静音占比 | ≤ 70% | `VC_AUDIO_MAX_SILENCE_RATIO` |
   | 削波占比 | ≤ 5% | `VC_AUDIO_MAX_CLIPPING_RATIO` |

4. **标准化**：校验通过后用 `ffmpeg` 统一转成 **24 kHz 单声道 WAV** 并裁掉首尾静音，
   命名为 `reference.wav` 提交；原始上传文件被丢弃。
5. **立即可用**：写入 `voices` 表后返回 `201 ready`。不调用模型，所以上传本身不占 GPU。

任何一步失败都会清理临时文件并返回错误，数据库里不会留下半成品音色。
`transcript` 是参考音频的文字内容，填了能明显提升克隆相似度。

### 1.4 提交与执行任务的逻辑

#### 提交：只做校验与入队，不碰 GPU

`POST /v1/jobs` 按固定顺序检查，**全部通过才写库**，被拒绝的请求不会留下任务：

1. **严格 JSON 解码**：未知字段直接 `400`（例如传 `speed` 不会被静默忽略）。
2. **文本限制**：1–20 条、单条 ≤ 500 字符、总计 ≤ 5000 字符、不允许空白文本。
3. **输出格式**：只接受 `wav`、`sample_rate` 为 `24000`（默认值即可）。
4. **音色存在**：`voice_id` 不存在或已删除返回 `404 NOT_FOUND`。
5. **模型可用**：`grpc` 模式下熔断器打开时直接返回 `503 MODEL_UNAVAILABLE` 和 `Retry-After`。
6. **容量准入**：队列已有 `VC_QUEUE_SIZE` 个 job 返回 `503 QUEUE_FULL`；
   磁盘剩余空间低于 `VC_MIN_FREE_DISK_MB` 也返回 `503 QUEUE_FULL`（`Retry-After: 30`）。

通过后在一个事务里写入 `jobs` 行和每个 `job_items` 行（状态 `queued`），
把 `job_id` 放入内存队列并立刻返回 `202`。入队是非阻塞的，队列满不会让请求挂起。

#### 执行：单消费者、串行、逐条落库

进程内固定 **1 个 worker goroutine**（一张 GPU 就是一条流水线，加并发只会互相抢显存）：

```text
取 job_id → 读 job 和音色 → 逐条处理状态为 queued 的 item：
  ClaimItem: queued → running（jobs.status → running）
  Synthesize(文本, 参考音频路径, transcript, 输出路径/24kHz/wav)  受单条超时约束
    ├─ 成功：确认输出文件存在且非空 → item=succeeded，记录 output_path/duration_ms，done+1
    └─ 失败：删除半截输出 → item=failed，记录 error_code
所有 item 处理完 → SettleJob：按各条结果计算 job 最终状态与 finished_at
```

- **逐条可下载**：每条 item 一完成就写库，APP 轮询时 `done` 会随条数增长，
  `items[i].audio_url` 立刻出现，无需等 job 结束。
- **单条失败不影响其他条**：失败项带稳定错误码：

  | 错误码 | 含义 |
  | --- | --- |
  | `TIMEOUT` | 单条超过 `VC_INFERENCE_REQUEST_TIMEOUT`（默认 120 s） |
  | `MODEL_ERROR` | worker 报错、不可用或返回空结果 |
  | `OUTPUT_INVALID` | worker 产出的文件缺失、为空、不可解码或时长异常 |
  | `INTERNAL` | 其他内部错误（如音色已删除、输出路径分配失败） |

- **重试策略**：失败项不会自动重试；APP 只把失败的那条文本重新提交成新 job 即可。

#### 状态机

```text
job:   queued ──► running ──► succeeded | partial | failed | expired
item:  queued ──► running ──► succeeded | failed | expired
```

job 的最终状态由 `SettleJob` 根据各 item 汇总：

| 结果 | job 状态 |
| --- | --- |
| 全部 `succeeded` | `succeeded` |
| 有成功也有失败/过期 | `partial` |
| 全部 `failed` | `failed` |
| 全部 `expired`（结果都过期被清理） | `expired` |

`done` = 已结束（成功 + 失败 + 过期）的 item 数；`items.length` 恒等于 `total`，
且按 `index` 排序，但客户端仍应以 `index` 为准做映射。

### 1.5 下载与过期清理的逻辑

- **下载凭证**：轮询返回的 `audio_url` 是 `/v1/audio/<token>`。token 由服务端用
  HMAC-SHA256 签发，内容只有 `job_id | index | 过期时间`，**不包含文件路径**；
  签名密钥由 `VC_API_KEY` 派生。每次轮询都会重新签发，有效期 `VC_DOWNLOAD_TTL`（默认 15 分钟）。
- **校验顺序**：校验签名与过期时间 → 查 job 与 item 状态 → 打开结果文件 → 流式返回。
  任一环节失败（伪造、过期、已清理）都返回 `410 GONE`，引导客户端重新提交该条文本。
- **下载标记**：只有 `io.Copy` 完整写出后才会记录 `downloaded_at`；
  连接中断不会消耗链接，宽限期内可以重试。
- **清理循环（cleaner）**：进程内后台每 **5 分钟**执行一轮，先改库再删文件
  （中途崩溃最多遗留孤立文件，不会出现“库里有记录、文件却没”的情况）：

  | 对象 | 清理条件 | 清理动作 |
  | --- | --- | --- |
  | 已下载的结果 | `downloaded_at` 超过 `VC_OUTPUT_GRACE`（默认 10 分钟） | item 记为 `expired`，删 WAV，重算 job 状态 |
  | 未下载的结果 | 自 job 创建起超过 `VC_OUTPUT_TTL`（默认 1 小时） | 同上 |
  | 已结束的 job | `finished_at` 超过 `VC_JOB_TTL`（默认 1 小时） | 删除 `jobs` / `job_items` 行和 `out/<job_id>/` 目录 |

  由于清理按 5 分钟周期执行，实际失效时间可能是 TTL/宽限期之后最多再晚一个周期。
  过期后 `GET /v1/audio/...` 返回 `410`，需要重新提交文本。

### 1.6 保护机制

| 保护 | 触发条件 | 表现 |
| --- | --- | --- |
| 鉴权 | `/v1/*` 缺少或错误的 `X-Api-Key`（也支持 `Authorization: Bearer`） | `401 UNAUTHENTICATED` |
| 限流 | `POST /v1/voices`、`POST /v1/jobs` 各 30 次/分钟（按路由计数） | `429 TOO_MANY_REQUESTS` + `Retry-After` |
| 队列背压 | 队列深度达到 `VC_QUEUE_SIZE`（默认 200 个 job） | `503 QUEUE_FULL` + `Retry-After: 5` |
| 模型熔断 | `grpc` 模式连续失败 `VC_INFERENCE_FAILURE_THRESHOLD`（3）次 | 冷却 `VC_INFERENCE_COOLDOWN`（30 s）内提交返回 `503 MODEL_UNAVAILABLE`，之后自动半开重试 |
| 磁盘水位 | 剩余空间 < `VC_MIN_FREE_DISK_MB`（默认 1024） | 提交返回 `503 QUEUE_FULL` + `Retry-After: 30`，避免产出写满磁盘 |
| 请求体上限 | JSON 超过 `VC_HTTP_MAX_BODY_BYTES`（1 MB），上传超过上限 | `413 PAYLOAD_TOO_LARGE` |
| 生产校验 | `VC_ENV=production` 时 API Key 不足 32 位、仍为占位值，或 `VC_INFERENCE_MODE=mock` | 进程启动失败 |

### 1.7 崩溃恢复与优雅关闭

- **异常重启**：启动时 `ResetRunning` 在一个事务里把所有 `running` 的 item 重置为 `queued`
  （清空错误信息），把 `running` 的 job 重置为 `queued`，再按创建时间把所有仍有 `queued`
  item 的 job 重新入队。已 `succeeded` 的条目不会重做。
- **优雅关闭**：收到 `SIGINT`/`SIGTERM` 后先停 HTTP 接收新请求，再等 worker 结束当前正在合成的
  item 并落库，然后退出；等待总时长受 `VC_HTTP_SHUTDOWN_TIMEOUT`（默认 25 s）约束。
  未处理完的队列随进程结束，下次启动按上面的恢复逻辑继续。

---

## 二、快速开始

### 前置条件

| 依赖 | 要求 | 何时需要 |
| --- | --- | --- |
| Go | 1.27.5+（与 `go.mod` 一致） | 本机运行 API、跑 Go 测试 |
| `ffmpeg` / `ffprobe` | 在 `PATH` 中；用于校验并把参考音频转成 24 kHz 单声道 WAV | 本机运行 API（容器镜像已自带） |
| Docker + Compose v2 | `docker compose version` 可用 | 用容器方式启动 |
| Python | 3.10+（CI 在 3.12 上验证）；mock 推理只需通用依赖 | 本机运行 worker、跑 Python 测试 |

```bash
go version
ffprobe -version
docker compose version
```

缺少 `ffprobe` 时服务仍能启动，但上传参考音频会一律返回 `422 unsupported_format`。

下面用到的命令都封装在 `Makefile` 里，`make help` 可查看完整清单。

### 模型权重（仅真实推理需要）

`mock` 模式（方式一、`make up-cpu`）不需要任何权重。只有 `WORKER_MODEL_MODE=real` 才需要
Qwen3-TTS 0.6B Base，默认放在项目根目录的 `weights/`，容器内挂载为 `/weights`。

```bash
mkdir -p weights

# 推荐：仓库自带的下载脚本（ModelScope 源，纯标准库，可断点续传 + 逐文件校验 SHA256）
make weights          # 等价于 python3 scripts/download_weights.py

# 或者用官方 CLI
pip install -U modelscope
modelscope download --model Qwen/Qwen3-TTS-12Hz-0.6B-Base --local_dir ./weights

# Hugging Face（模型约 2.5 GB）
pip install -U "huggingface_hub[cli]"
hf download Qwen/Qwen3-TTS-12Hz-0.6B-Base --local-dir ./weights
```

下载完成后，`weights/` 根下应直接是模型文件（`Qwen/Qwen3-TTS-12Hz-0.6B-Base` 全仓库，共 14 个文件、约 2.5 GB）：

```text
weights/
├── config.json                      # 4.4 KB，Qwen3TTSForConditionalGeneration
├── generation_config.json           # 采样/生成默认参数
├── preprocessor_config.json         # 音频特征提取配置
├── tokenizer_config.json            # 文本 tokenizer
├── vocab.json                       # 2.7 MB
├── merges.txt                       # 1.6 MB
├── model.safetensors                # 1.83 GB，bf16 主权重
├── configuration.json               # ModelScope 元数据
├── .gitattributes
├── README.md                        # 官方模型卡
└── speech_tokenizer/                # 内置 12 Hz 语音 tokenizer
    ├── config.json
    ├── configuration.json
    ├── preprocessor_config.json
    └── model.safetensors            # 682 MB
```

`make weights-check` 只比对文件是否齐全（不联网），可比对每个文件的实际大小与仓库清单。

注意：

- 如果下载后多出一层 `weights/Qwen3-TTS-12Hz-0.6B-Base/`，要么把内容上移到 `weights/`，
  要么把 `WORKER_MODEL_PATH` 指到那一层；`from_pretrained` 只认带 `config.json` 的那一级目录。
- `weights/` 已写入 `.gitignore`（`/weights/`、`model_workers/weights/`），不会被提交；
  `.dockerignore` 也会把它排除在镜像构建上下文之外。
- 国内下载慢时，Hugging Face 可加镜像：`HF_ENDPOINT=https://hf-mirror.com hf download ...`。
- 想固定权重版本时，把目录摘要填进 `WORKER_WEIGHTS_SHA256`（为空则跳过校验）：
  ```bash
  cd model_workers
  python3 -c "from common.weights import directory_digest; print(directory_digest('../weights'))"
  ```
  摘要覆盖目录下所有文件（含相对路径）；混入 `.DS_Store` 等无关文件会导致校验失败。
  按本页命令从 `master` 下载得到的目录摘要为
  `e300f49ecc74438b711aeebc02f0114d85c523e4f596beddc92e1eb46f08eabf`，可直接用它固定版本
  （上游换了 revision 后摘要会变，填之前先用上面的命令复核）。
  Compose 方式下该变量作为镜像构建参数写入镜像，`WORKER_WEIGHTS_SHA256=<摘要> make up` 即可启用。

下载好后直接 `make up` 即可；本机启动 worker 则用 `WORKER_MODEL_PATH="$PWD/weights"`
（见方式二）。模型版本必须与 `WORKER_MODEL_VERSION=Qwen3-TTS-12Hz-0.6B-Base` 一致。

### 方式一：本机起 API（mock 推理，最快跑通）

```bash
cp .env.example .env          # 各变量都有开发默认值，可先不改
set -a && . ./.env && set +a  # 导出给当前 shell
make run                      # 等价于 go run ./cmd/server
```

默认 `VC_INFERENCE_MODE=mock`，合成结果是正弦测试音，不需要 GPU 和 worker。
服务监听 `:8080`，数据写到 `./data`；`Ctrl-C` 会优雅关闭，数据保留，下次启动继续用。

启动后另开终端确认，并跑一遍完整链路（需要 `ffprobe`）：

```bash
curl -sS localhost:8080/health/live   # {"status":"ok"}
make smoke                            # 上传 → 提交 → 轮询 → 下载 → 校验 WAV
```

`make smoke` 不带 `REF` 时会自动生成一段 10 秒双音正弦 WAV 作为占位参考音频，
它只能用来验证链路；测真实音色时传自己的录音：`REF=/path/to/10s.wav make smoke`。

### 方式二：本机起 API + Python worker（gRPC 链路）

需要两个终端，且两边都能访问同一个数据目录。

终端 A，启动 worker（mock 模式，CPU 即可）：

```bash
cd model_workers
python3 -m venv .venv && . .venv/bin/activate
pip install -r requirements-common.txt
WORKER_MODEL_MODE=mock WORKER_DEVICE=cpu WORKER_LISTEN_ADDR=127.0.0.1:50051 \
  python -m qwen3_tts_worker.server
```

终端 B，让 API 走 gRPC 而不是内置 mock：

```bash
set -a && . ./.env && set +a
VC_INFERENCE_MODE=grpc VC_INFERENCE_QWEN3_ADDR=127.0.0.1:50051 make run
```

验证 Go 与 worker 的 gRPC 契约（worker 运行中）：

```bash
WORKER_ADDR=host:port make worker-check   # 不传时默认连 127.0.0.1:50051
```

真实模型需要 GPU、`pip install -r requirements-qwen3.txt`（torch / qwen-tts）和权重目录，
然后以 `WORKER_MODEL_MODE=real WORKER_MODEL_PATH="$PWD/../weights"` 启动 worker
（在 `model_workers/` 目录下运行）。权重与 `WORKER_MODEL_VERSION` 不符、或
`WORKER_WEIGHTS_SHA256` 校验失败时，worker 会拒绝启动，而不是返回坏音频。

### 方式三：Docker Compose（一条命令）

```bash
# GPU + 真实模型（需要 nvidia-container-toolkit，权重放 ./weights）
make up

# 无 GPU：worker 用 mock 推理，CPU 即可跑通全链路
make up-cpu

make logs      # 或 docker compose logs -f api
```

`docker compose up -d` 会等 worker 的 gRPC 健康检查通过后再起 API；两者共享 `vc-data` 卷，
音频以绝对路径在容器间传递，不走 base64。

### 启动后自检

```bash
curl -sS localhost:8080/health/live    # {"status":"ok"}
make smoke                             # 上传 → 提交 → 轮询 → 下载 → 校验 WAV
```

`make smoke` 默认通过 `127.0.0.1:8080` + 开发 API Key 访问，可用
`make smoke BASE_URL=http://host:8080 API_KEY=...` 覆盖，产物落在 `./tmp/smoke/`。

### 停止与清理

```bash
# 本机：Ctrl-C 结束 make run
make down                 # 容器停止并移除，保留数据卷
docker compose down -v    # 连数据卷一起删（容器方式）
make reset-data           # 清空本机 ./data（SQLite + 音频）
make clean                # 删除 bin/ 与覆盖率文件
```

---

## 三、使用指南

默认地址 `http://127.0.0.1:8080`，所有 `/v1/*` 请求都要带 API Key
（`X-Api-Key: <VC_API_KEY>`，开发默认值为 `dev-only-insecure-key-change-me`）。
先设置两个 shell 变量，后续命令可直接复制：

```bash
export BASE=http://127.0.0.1:8080
export API_KEY=dev-only-insecure-key-change-me
```

### 3.1 上传参考音频，创建音色

```bash
curl -sS -X POST "$BASE/v1/voices" \
  -H "X-Api-Key: $API_KEY" \
  -F "file=@voice.wav" \
  -F "name=我的声音" \
  -F "transcript=参考音频里说的文字内容"
```

响应 `201`，`voice_id` 立即可用于提交任务：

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

- 文件：WAV / MP3 / M4A / FLAC / OGG / Opus，≤ 20 MB，3–30 秒，采样率 ≥ 16 kHz，声道 ≤ 2，
  静音占比 ≤ 70%，不能明显削波。
- 不合格返回 `422 UNPROCESSABLE_AUDIO`，看 `message` 里的原因码（如 `audio_too_short`、
  `too_much_silence`、`sample_rate_too_low`、`unsupported_format`），应提示用户重录，
  而不是重试同一个文件。
- APP 不需要自己转码：服务端会统一转成 24 kHz 单声道 WAV 并裁掉首尾静音。

查看与删除音色：

```bash
curl -sS "$BASE/v1/voices" -H "X-Api-Key: $API_KEY"        # {"items":[...]}，最多最近 100 个
curl -sS -X DELETE "$BASE/v1/voices/<voice_id>" -H "X-Api-Key: $API_KEY"   # 204；参考音频一并删除
```

删除后再用该 `voice_id` 提交任务返回 `404 NOT_FOUND`。若删除时仍有未完成的 job，
尚未开始的 item 会以 `INTERNAL` 失败（`voice is no longer available`），正在处理的条目
也可能因参考音频已被删除而失败，需要重新上传音色并提交新任务。

### 3.2 提交一组文本

```bash
curl -sS -X POST "$BASE/v1/jobs" \
  -H "X-Api-Key: $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "voice_id": "v_01J9Z8K2ABCDEF",
    "texts": ["第一段文本。", "第二段文本。", "第三段文本。"]
  }'
```

响应 `202`，立即返回，不等 GPU：

```json
{
  "job_id": "j_01J9Z9ABCDEF",
  "status": "queued",
  "total": 3,
  "poll_url": "/v1/jobs/j_01J9Z9ABCDEF",
  "created_at": "2026-12-11T10:01:00Z"
}
```

限制：1–20 条，单条 ≤ 500 字符，总计 ≤ 5000 字符；只需传 `voice_id` 和 `texts`，
可选 `format` 仅支持 `wav`，其他未知字段会被 `400` 拒绝。

### 3.3 轮询进度与结果

```bash
curl -sS "$BASE/v1/jobs/<job_id>" -H "X-Api-Key: $API_KEY"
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
      "audio_url": "/v1/audio/eyJqb2JfaWQiOi...",
      "expires_at": "2026-12-11T10:16:00Z"
    },
    { "index": 1, "status": "running" },
    { "index": 2, "status": "queued" }
  ]
}
```

- `items` 长度恒等于 `total`，**按 `index` 对应提交顺序**，不要依赖返回顺序。
- 建议 1–2 秒轮询一次；`done` 递增表示已有条目结束，第 1 条成功后即可下载，无需等 job 结束。
- 失败项形如 `{"index": 1, "status": "failed", "error_code": "TIMEOUT", "error_message": "synthesis failed"}`。

### 3.4 下载合成音频

拿到 `audio_url` 后拼接 `$BASE` 下载（路径本身已含 token，仍要带 API Key）：

```bash
curl -sS "$BASE/v1/audio/<token>" -H "X-Api-Key: $API_KEY" -o out-0.wav
```

- 链接有效期默认 15 分钟；每次轮询都会生成新的 `audio_url`。
- 下载完成后服务端记录时间，宽限期（默认 10 分钟）后清理文件；再访问返回 `410 GONE`。
- 下载中断不消耗链接，可在有效期内重试。
- 返回 `410` 时不要重试同一个 URL，应重新提交那条文本。

### 3.5 完整脚本示例

```bash
# 一键跑完整链路并打印单条平均耗时 T
REF=/path/to/10s.wav make smoke
```

脚本依次执行：上传参考音频 → 提交 3 条文本 → 轮询直到 job 结束 → 下载所有成功项并校验 RIFF 头，
输出保存在 `./tmp/smoke/`。也可以直接照抄上面的 `curl` 命令手动完成同样流程。

### 接口一览

| 方法 | 路径 | 说明 | 限流 |
| --- | --- | --- | --- |
| `POST` | `/v1/voices` | multipart 上传参考音频，校验通过立即 `ready` | 30 次/分钟 |
| `GET` | `/v1/voices` | 列出未删除的音色（最近 100 个） | - |
| `DELETE` | `/v1/voices/{voiceId}` | 删除音色与参考音频 | - |
| `POST` | `/v1/jobs` | 提交 `texts[]`，返回 `202 + job_id` | 30 次/分钟 |
| `GET` | `/v1/jobs/{jobId}` | 进度与结果，`items` 与输入等长 | - |
| `GET` | `/v1/audio/{token}` | 下载一段音频（HMAC token，默认 15 分钟） | - |
| `GET` | `/health/live` | 存活检查（无需鉴权） | - |

错误响应统一为 `{"error":{"code":"...","message":"...","request_id":"..."}}`；
可选的 `X-Request-Id`（8–64 位字母数字/`-`/`_`）会回显并写入日志，便于排障。

完整契约见 `docs/openapi.yaml`，APP 接入示例见 `docs/app-integration.md`。

---

## 四、数据布局与保留策略

```text
data/
├── app.db                              SQLite（WAL），voices / jobs / job_items
├── voices/<voice_id>/reference.wav     参考音频（24 kHz 单声道），删除音色时清理
└── out/<job_id>/<index>.wav            合成结果，过期后由 cleaner 清理
```

保留策略汇总（cleaner 每 5 分钟执行一轮）：

| 数据 | 保留时长 | 配置项 |
| --- | --- | --- |
| `audio_url` 可访问 | 从签发起 15 分钟 | `VC_DOWNLOAD_TTL` |
| 已下载的结果文件 | 下载后 10 分钟 | `VC_OUTPUT_GRACE` |
| 未下载的结果文件 | 自 job 创建起 1 小时 | `VC_OUTPUT_TTL` |
| 已结束的 job 行与文本 | 结束起 1 小时 | `VC_JOB_TTL` |

过期后 `GET /v1/audio/...` 返回 `410`，需要重新提交该条文本。

---

## 五、配置

全部有开发默认值，只有需要覆盖时才设置（完整清单见 `.env.example`）。

### API 进程

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `VC_ENV` | `development` | `production` 时校验 API Key 强度，且禁止 `mock` |
| `VC_API_KEY` | 开发占位值 | 唯一凭据；生产必须 ≥32 字符且非占位值 |
| `VC_HTTP_ADDR` | `:8080` | 监听地址 |
| `VC_HTTP_READ_HEADER_TIMEOUT` | `5s` | 读请求头超时 |
| `VC_HTTP_READ_TIMEOUT` | `15s` | 读请求体超时 |
| `VC_HTTP_WRITE_TIMEOUT` | `30s` | 写响应超时 |
| `VC_HTTP_IDLE_TIMEOUT` | `90s` | keep-alive 空闲超时 |
| `VC_HTTP_SHUTDOWN_TIMEOUT` | `25s` | 优雅关闭上限（等当前 item 结束） |
| `VC_HTTP_MAX_BODY_BYTES` | `1048576` | JSON 请求体上限 |
| `VC_DATA_DIR` | `./data` | SQLite 与音频目录 |
| `VC_STORAGE_MAX_UPLOAD_MB` | `20` | 参考音频上限，超限 `413` |
| `VC_AUDIO_MIN_SECONDS` | `3` | 参考音频最短时长 |
| `VC_AUDIO_MAX_SECONDS` | `30` | 参考音频最长时长 |
| `VC_AUDIO_MIN_SAMPLE_RATE` | `16000` | 最低采样率 |
| `VC_AUDIO_MAX_CHANNELS` | `2` | 最大声道数 |
| `VC_AUDIO_MAX_SILENCE_RATIO` | `0.7` | 静音占比上限 |
| `VC_AUDIO_MAX_CLIPPING_RATIO` | `0.05` | 削波占比上限 |
| `VC_INFERENCE_MODE` | `mock` | `mock` 生成测试音，`grpc` 调真实 worker |
| `VC_INFERENCE_QWEN3_ADDR` | `127.0.0.1:50051` | worker gRPC 地址 |
| `VC_INFERENCE_MODEL_VERSION` | `Qwen3-TTS-12Hz-0.6B-Base` | 期望的模型版本 |
| `VC_INFERENCE_REQUEST_TIMEOUT` | `120s` | 单条合成超时 |
| `VC_INFERENCE_FAILURE_THRESHOLD` | `3` | 连续失败几次进入熔断 |
| `VC_INFERENCE_COOLDOWN` | `30s` | 熔断时长，期间返回 `503 MODEL_UNAVAILABLE` |
| `VC_INFERENCE_CA_FILE` / `_CERT_FILE` / `_KEY_FILE` | 空 | 与 worker 不共机时启用 mTLS |
| `VC_MAX_TEXTS` | `20` | 单次提交条数上限 |
| `VC_MAX_CHARS_PER_TEXT` | `500` | 单条字符上限 |
| `VC_MAX_TOTAL_CHARS` | `5000` | 单次总字符上限 |
| `VC_QUEUE_SIZE` | `200` | 队列深度，满了返回 `503 QUEUE_FULL` |
| `VC_JOB_TTL` | `1h` | job 结束到删行的时长 |
| `VC_OUTPUT_TTL` | `1h` | 未下载结果的保留时长 |
| `VC_OUTPUT_GRACE` | `10m` | 下载后的宽限期 |
| `VC_DOWNLOAD_TTL` | `15m` | `audio_url` 有效期（≤1h） |
| `VC_MIN_FREE_DISK_MB` | `1024` | 磁盘水位，低于此值拒新 job |
| `VC_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |

### Worker 进程

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `WORKER_MODEL_MODE` | `real` | `real` 加载权重，`mock` 生成测试音 |
| `WORKER_MODEL_PATH` | 空 | 权重目录（镜像内固定 `/weights`） |
| `WORKER_MODEL_VERSION` | `Qwen3-TTS-12Hz-0.6B-Base` | 必须与 API 期望一致 |
| `WORKER_WEIGHTS_SHA256` | 空 | 权重目录摘要；非空时启动前校验，不匹配拒绝启动 |
| `WORKER_DEVICE` | `cuda:0` | 推理设备 |
| `WORKER_DTYPE` | `bfloat16` | 权重精度 |
| `WORKER_MAX_CONCURRENCY` | `1` | 单卡保持 1 |
| `WORKER_LISTEN_ADDR` | `0.0.0.0:50051` | gRPC 监听地址 |
| `WORKER_METRICS_PORT` | `9100` | Prometheus 指标端口 |
| `WORKER_MAX_TEXT_CHARS` | `2000` | 单条文本上限（比 API 的 500 更宽松） |
| `WORKER_MAX_OUTPUT_SECONDS` | `600` | 单条输出音频最长秒数（与 API 请求取较小值） |
| `WORKER_WATERMARK_TEXT` | `AI-generated synthetic speech` | 写入 WAV 注释字段的水印文本 |
| `WORKER_MODEL_REVISION` | 空 | 传给 `from_pretrained` 的 revision |
| `WORKER_LOG_LEVEL` | `info` | worker 日志级别 |
| `WORKER_TLS_CERT` / `_KEY` / `_CA` | 空 | 与 API 不共机时启用 mTLS |

---

## 六、耗时与容量

单卡串行，令**单条文本合成墙钟时间**为 `T`：

```text
单个 job 耗时   = N × T
排队等待        ≈ 队列中 job 数 × N_avg × T
吞吐            ≈ 1 / T 条每秒
```

`T` 的实测方法（必须有 GPU 与真实权重）：

```bash
make up                                   # 或 docker compose up -d
REF=/path/to/10s-中文录音.wav make smoke    # 上传 1 个音色 + 3 条文本，打印平均 T
```

`make smoke` 会把 3 个 WAV 落到 `./tmp/smoke/`，**必须人工听一遍**确认是目标音色、无杂音，
然后把实测值填进下表。当前仓库尚未在 GPU 机器上跑过真实模型，因此下表是待填状态，
不要用设计估算值对外承诺延迟。

| 环境 | GPU | `T`（单条） | 吞吐（条/秒） | 测量日期 |
| --- | --- | --- | --- | --- |
| 目标部署机 | 待填 | 待填 | `1/T` | 待填 |

容量上限由三件事共同决定，取最小值：

| 限制 | 数值 | 超出时 |
| --- | --- | --- |
| 队列深度 | `VC_QUEUE_SIZE=200` 个 job | `503 QUEUE_FULL` + `Retry-After: 5` |
| 单 job 条数 | 20 条 | `400 INVALID_ARGUMENT` |
| 结果有效期 | 15 分钟下载 / 10 分钟宽限 | `410 GONE` |

例：`T = 3s`、平均每 job 5 条 → 单卡约 **0.33 条/秒**（每分钟 20 条、每小时 1200 条），
队列打满时最长排队约 `200 × 5 × 3s ≈ 50 分钟`，仍在 `VC_JOB_TTL` 内。

---

## 七、测试与验收

### 一次跑完

```bash
make test        # Go 单元 + 契约 + e2e（内置 mock，无需 GPU/ffmpeg）
make test-race   # 同上，加竞态检测
make vet fmt-check
make py-test     # Python worker 单元测试（无需 GPU）
```

### 分项测试

| 命令 | 覆盖范围 | 前置条件 | 通过标准 |
| --- | --- | --- | --- |
| `make test` | Go 单元、OpenAPI 契约、进程内 e2e | Go 1.27.5+ | 全部 `PASS` |
| `make e2e` | 上传 → 3 条文本 → 轮询 → 下载 → 校验 WAV → 验证文件过期被删 | 无 | `internal/e2e` 全绿 |
| `make test-race` | `make test` 的全部用例 + `-race` | 无 | 无 data race |
| `make py-test` | Python worker 的配置、音频、存储、权重、gRPC server | `pip install -r requirements-common.txt -r requirements-dev.txt` | unittest 全绿 |
| `make worker-check` | Go ↔ Python worker 的 gRPC 契约（需先启动 worker） | worker 在 `127.0.0.1:50051` | 契约用例通过 |
| `make cover` | 覆盖率 | 无 | 输出 `total:` 覆盖率 |
| `make smoke` | 对运行中的服务跑真实 HTTP 全链路，并打印单条耗时 T | API 已启动且能用 `ffprobe`、`curl`、`python3` | 3 个输出均为合法 WAV |
| `make up-cpu` + `make smoke` | 容器方式的完整验收 | Docker | 同上 |

Python 依赖装在虚拟环境里，避免污染系统环境：

```bash
cd model_workers
python3 -m venv .venv && . .venv/bin/activate
pip install -r requirements-common.txt -r requirements-dev.txt
python -m unittest discover -s tests -t . -v   # 等价于 make py-test
```

`internal/contract` 会校验 `docs/openapi.yaml` 与真实路由完全一致：文档里写了但没实现，
或实现了但没写文档，都会让测试失败。

### 验收清单

启动服务后先跑 `make smoke`（见「快速开始」与「测试」两节），确认链路可用并记录单条耗时 T，
再按下表逐项验收（对应 `VOICE_CLONE_TODO.md` 第 9 节）：

| 验收项 | 验证方式 |
| --- | --- |
| 完整流程 5 分钟内跑通 | `make up-cpu`（或 `make up`）后执行 `make smoke` |
| 上传后立即合成，无需等待 | 上传返回 `201 ready`，紧接着 `POST /v1/jobs` 应返回 `202` |
| `items` 长度恒等于 `texts` | `GET /v1/jobs/{id}` 的 `items.length == total`，`index` 连续 |
| 第 1 条完成即可下载 | 轮询时 `done=1` 就能下载 `items[0].audio_url` |
| 下载后 10 分钟内文件消失并 `410` | `internal/e2e` 的 `TestDownloadedOutputIsDeletedAfterGrace` |
| `kill -9` 后重启继续 | 跑 job 时 `kill -9`，重启后 `ResetRunning` 把 `running` 重置为 `queued` 并重新入队 |
| 队列打满返回 `503` 而非 OOM | `TestQueueFullReturns503` |
| 100 MB 上传被 `413` 拒绝且不留半截文件 | `curl -F file=@100mb.bin`，然后检查 `data/voices/<id>/` 为空 |
| 无 GPU 返回 `503 MODEL_UNAVAILABLE` | `VC_INFERENCE_MODE=grpc` 且 worker 未启动时提交 job |

CI（`.github/workflows/ci.yml`）在每次 push / PR 上执行同一套检查：`gofmt` 检查、`go vet`、
`go test -race ./...`、`go build`，以及 Python 3.12 下的 `unittest`。提交前本地跑一遍
`make fmt-check vet test-race py-test` 即可对齐 CI。

---

## 八、失败排查

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| 启动即退出，日志 `load config` | 生产环境 API Key 太短/仍是占位值，或开了 `mock` | `VC_API_KEY` 换成 ≥32 位随机串、`VC_INFERENCE_MODE=grpc`，或 `VC_ENV=development` |
| 上传一律 `422 unsupported_format` | 机器上没有 `ffprobe`，或音频编码不在支持列表 | 用官方镜像（已装 ffmpeg），本机 `brew install ffmpeg` / `apt install ffmpeg` |
| 上传 `422` 且 `message` 含 `audio_too_short` / `too_much_silence` | 参考音频 <3 s 或静音过多 | 重新录 5–15 秒清晰人声，别用带长前奏的音乐 |
| 上传 `422` 且 `message` 含 `clipping_detected` / `sample_rate_too_low` | 音量爆音或采样率过低 | 降低录音增益，重采样到 ≥16 kHz |
| 上传 `413` | 文件超过 20 MB | 压缩到 24 kHz 单声道 WAV，或调大 `VC_STORAGE_MAX_UPLOAD_MB` |
| 提交 `400` 且提示未知字段 | 请求体含 `speed` 等未声明字段 | 只传 `voice_id`、`texts`（可选 `format: wav`） |
| 提交 `404 NOT_FOUND` | `voice_id` 不存在或已被删除 | 重新上传音色 |
| 提交 `429` | 同路由超过 30 次/分钟 | 按 `Retry-After` 退避 |
| 提交 `503 QUEUE_FULL` | 队列已满，或剩余磁盘低于 `VC_MIN_FREE_DISK_MB` | 按 `Retry-After` 重试；区分办法看 `message`（`queue is full` / `server storage is full`）。队列满说明 GPU 不够，先扩卡再加队列；磁盘满则清理 `data/out` 或调低水位 |
| 提交 `503 MODEL_UNAVAILABLE` | worker 未就绪、gRPC 连不上或正在熔断（30 s） | 看 worker 日志与 `docker compose ps` 健康状态；熔断会自动恢复 |
| item `TIMEOUT` | 单条超过 `VC_INFERENCE_REQUEST_TIMEOUT` | 拆短文本；确认 GPU 没有被其他进程占用 |
| item `MODEL_ERROR` + 日志 `CUDA out of memory` | 显存不足 | 降低并发（固定 1）、缩短文本、换更大显存或 `WORKER_DTYPE=float16` |
| item `OUTPUT_INVALID` | worker 返回空/不可解码/时长异常的文件 | 查 worker 日志；权重摘要不匹配时 worker 会拒绝启动而不是产出坏文件 |
| item `INTERNAL` + `voice is no longer available` | 任务尚未完成时音色被删除 | 重新上传音色并提交新任务 |
| 下载 `410 GONE` | 已过 `VC_DOWNLOAD_TTL`，或已下载并过了宽限期，或 job 已过期清理 | 重新提交该条文本，不要重试同一 URL |
| 下载 `401` | 漏带 `X-Api-Key` | 所有 `/v1/*` 接口都要带（`/health/live` 除外） |
| 日志 `database is locked` | 外部进程同时写 SQLite | 只让一个 API 进程写；必要时停掉 `sqlite3` 手工会话 |
| 容器里 `/data` 不可写 | 卷属主不是 uid 10001 | 用官方镜像（已 `chown`），或 `docker compose down -v` 重建卷 |
| 本机 gRPC 模式每条都失败 | API 与 worker 看到的 `./data` 不是同一个目录 | 让两边使用同一个绝对路径的 `VC_DATA_DIR`，或改用 Compose 共享卷 |
