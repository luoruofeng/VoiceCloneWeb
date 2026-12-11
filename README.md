# Voice Clone Web

APP 声音克隆的最小后端：**一个 Go 进程**，上传参考音频 → 提交一组文本 → 拿回一组音频。
单机、单模型（Qwen3-TTS 0.6B Base）、SQLite + 本地目录，不需要 PostgreSQL / Redis / NATS / 对象存储。

## 架构

```text
APP ──multipart──► POST /v1/voices      ──► data/voices/<id>/reference.wav
    ──JSON──────► POST /v1/jobs        ──► SQLite (jobs/job_items) + 内存队列
    ──轮询──────► GET  /v1/jobs/{id}   ──► items[]（含短时 audio_url）
    ──GET──────► GET  /v1/audio/{token} ──► 流式返回 WAV，下载后按宽限期删文件
                                                    │
                                   worker goroutine ─┴─ gRPC ──► Qwen3-TTS worker
```

- **HTTP 从不阻塞在 GPU 上**：提交只写库 + 入队，立刻返回 `202`。
- **GPU 串行**：一个 worker，job 内逐条处理，第 1 条完成即可下载。
- **崩溃可恢复**：启动时把所有 `running` 重置为 `queued` 并重新入队。
- **大文件不进内存**：上传边读边落盘，下载流式 `io.Copy`。

## 启动项目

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

下载好后直接 `make up` 即可；本机启动 worker 则用 `WORKER_MODEL_PATH="$PWD/weights"`
（见方式二）。模型版本必须与 `WORKER_MODEL_VERSION=Qwen3-TTS-12Hz-0.6B-Base` 一致。

### 方式一：本机起 API（mock 推理，最快跑通）

```bash
cp .env.example .env          # 各变量都有开发默认值，可先不改
set -a && . ./.env && set +a  # 导出给当前 shell
make run                      # 等价于 go run ./cmd/server
```

默认 `VC_INFERENCE_MODE=mock`，合成结果是正弦测试音，不需要 GPU 和 worker。启动后另开终端确认：

```bash
curl -sS localhost:8080/health/live   # {"status":"ok"}
```

服务监听 `:8080`，数据写到 `./data`；`Ctrl-C` 会优雅关闭，数据保留，下次启动继续用。

手动走一遍完整链路（需要 `ffprobe` 和一段 5–15 秒录音）：

```bash
# 1. 上传参考音频（需要 ffprobe）
curl -sS -X POST localhost:8080/v1/voices \
  -H "X-Api-Key: dev-only-insecure-key-change-me" \
  -F "file=@voice.wav" -F "name=我的声音" -F "transcript=参考音频的文字"

# 2. 提交三条文本
curl -sS -X POST localhost:8080/v1/jobs \
  -H "X-Api-Key: dev-only-insecure-key-change-me" \
  -H "Content-Type: application/json" \
  -d '{"voice_id":"v_...","texts":["第一段","第二段","第三段"]}'

# 3. 轮询
curl -sS localhost:8080/v1/jobs/j_... -H "X-Api-Key: dev-only-insecure-key-change-me"

# 4. 下载 audio_url 指向的文件
curl -sS localhost:8080/v1/audio/<token> -H "X-Api-Key: dev-only-insecure-key-change-me" -o out.wav
```

### 方式二：本机起 API + Python worker（gRPC 链路）

需要两个终端。先起 worker（mock 模式，CPU 即可）：

```bash
cd model_workers
python3 -m venv .venv && . .venv/bin/activate
pip install -r requirements-common.txt
WORKER_MODEL_MODE=mock WORKER_DEVICE=cpu WORKER_LISTEN_ADDR=127.0.0.1:50051 \
  python -m qwen3_tts_worker.server
```

另一个终端让 API 走 gRPC 而不是内置 mock：

```bash
VC_INFERENCE_MODE=grpc VC_INFERENCE_QWEN3_ADDR=127.0.0.1:50051 make run
```

验证 Go 与 worker 的 gRPC 契约：

```bash
WORKER_ADDR=host:port make worker-check   # 不传时默认连 127.0.0.1:50051
```

真实模型需要 GPU、`pip install -r requirements-qwen3.txt`（torch / qwen-tts）和权重目录，
然后以 `WORKER_MODEL_MODE=real WORKER_MODEL_PATH=/path/to/weights` 启动 worker。
权重与 `WORKER_MODEL_VERSION` 不符、或 `WORKER_WEIGHTS_SHA256` 校验失败时，worker 会拒绝启动。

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
`make smoke BASE_URL=http://host:8080 API_KEY=...` 覆盖。

### 停止与清理

```bash
# 本机：Ctrl-C 结束 make run
make down                 # 容器停止并移除，保留数据卷
docker compose down -v    # 连数据卷一起删（容器方式）
make reset-data           # 清空本机 ./data（SQLite + 音频）
make clean                # 删除 bin/ 与覆盖率文件
```

## 接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/v1/voices` | multipart 上传参考音频，校验通过立即 `ready` |
| `GET` | `/v1/voices` | 列出音色 |
| `DELETE` | `/v1/voices/{voiceId}` | 删除音色与参考音频 |
| `POST` | `/v1/jobs` | 提交 `texts[]`，返回 `202 + job_id` |
| `GET` | `/v1/jobs/{jobId}` | 进度与结果，`items` 与输入等长 |
| `GET` | `/v1/audio/{token}` | 下载一段音频（HMAC token，15 分钟） |
| `GET` | `/health/live` | 存活检查（无需鉴权） |

完整契约见 `docs/openapi.yaml`，APP 接入示例见 `docs/app-integration.md`。

## 数据布局

```text
data/
├── app.db                          SQLite（WAL）
├── voices/<voice_id>/reference.wav     参考音频（24 kHz 单声道），删除音色时清理
└── out/<job_id>/<index>.wav           合成结果，下载后过期删除
```

保留策略：结果下载后保留 `VC_OUTPUT_GRACE`（默认 10 分钟）再删；未下载的结果保留
`VC_OUTPUT_TTL`（默认 1 小时）；job 结束 `VC_JOB_TTL`（默认 1 小时）后连行带文本一起删。
过期后 `GET /v1/audio/...` 返回 `410`，需要重新提交该条文本。

## 配置

全部有开发默认值，只有需要覆盖时才设置（完整清单见 `.env.example`）。

### API 进程

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `VC_ENV` | `development` | `production` 时校验 API Key 强度 |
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
| `WORKER_TLS_CERT` / `_KEY` / `_CA` | 空 | 与 API 不共机时启用 mTLS |

## 耗时与容量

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

## 冒烟与验收

启动服务后先跑 `make smoke`（见「启动项目」与「测试」两节），确认链路可用并记录单条耗时 T，
再按下表逐项验收：

验收清单（对应 `VOICE_CLONE_TODO.md` 第 9 节）逐条验证方式：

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

## 失败排查

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| 启动即退出，日志 `load config` | 生产环境 API Key 太短或仍是占位值 | `VC_API_KEY` 换成 ≥32 位随机串，或 `VC_ENV=development` |
| 上传一律 `422 unsupported_format` | 容器里没有 `ffprobe` | 用官方镜像（已装 ffmpeg），本机 `brew install ffmpeg` / `apt install ffmpeg` |
| 上传 `422 too_short` / `too_much_silence` | 参考音频 <3 s 或静音过多 | 重新录 5–15 秒清晰人声，别用带长前奏的音乐 |
| 上传 `413` | 文件 >20 MiB | 压缩到 24 kHz 单声道 WAV，或调大 `VC_STORAGE_MAX_UPLOAD_MB` |
| 提交 `503 QUEUE_FULL` | 队列里已有 `VC_QUEUE_SIZE` 个 job | 按 `Retry-After` 重试；持续出现说明 GPU 不够，先扩卡再加队列 |
| 提交 `503 MODEL_UNAVAILABLE` | worker 未就绪、gRPC 连不上或正在熔断（30 s） | 看 worker 日志与 `docker compose ps` 健康状态；熔断会自动恢复 |
| item `TIMEOUT` | 单条超过 `VC_INFERENCE_REQUEST_TIMEOUT` | 拆短文本；确认 GPU 没有被其他进程占用 |
| item `MODEL_ERROR` + 日志 `CUDA out of memory` | 显存不足 | 降低并发（固定 1）、缩短文本、换更大显存或 `WORKER_DTYPE=float16` |
| item `OUTPUT_INVALID` | worker 返回空/不可解码文件 | 查 worker 日志；权重摘要不匹配时 worker 会拒绝启动而不是产出坏文件 |
| 下载 `410 GONE` | 已过 `VC_DOWNLOAD_TTL`，或已下载并过了宽限期 | 重新提交该条文本，不要重试同一 URL |
| 下载 `401` | 漏带 `X-Api-Key` | 所有 `/v1/*` 接口都要带（`/health/live` 除外） |
| 日志 `database is locked` | 外部进程同时写 SQLite | 只让一个 API 进程写；必要时停掉 `sqlite3` 手工会话 |
| 提交 `500` 且日志 `insufficient disk` | 剩余空间低于 `VC_MIN_FREE_DISK_MB` | 清理 `data/out` 或调低水位 |
| 容器里 `/data` 不可写 | 卷属主不是 uid 10001 | 用官方镜像（已 `chown`），或 `docker compose down -v` 重建卷 |

## 测试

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

CI（`.github/workflows/ci.yml`）在每次 push / PR 上执行的就是这套：`gofmt` 检查、`go vet`、
`go test -race ./...`、`go build`，以及 Python 3.12 下的 `unittest`。提交前本地跑一遍
`make fmt-check vet test-race py-test` 即可对齐 CI。
