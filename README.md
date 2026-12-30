# VoiceCloneWeb — 网页版视频语音转换器（VoiceClone Studio）

> **视频画面永不上传服务器 · 前端极重、后端极轻 · 浏览器端全链路原声克隆配音工作台**

**VoiceCloneWeb** 是一套高性能、低成本的浏览器端视频语音转换与原声克隆配音系统。视频文件与视频帧始终停留在用户本地浏览器中（OPFS + IndexedDB + WebCodecs + Web Audio + WebGL2），Go 后端仅作为极轻量的无状态/短 TTL AI 推理控制面，节省 **95%+ 服务器带宽与算力**，并内置**三层零残留垃圾清理机制**。

---

## 核心特性

- **零视频上传架构**：浏览器本地解复用视频，仅将 16kHz 压缩音频与 JSON 发送给后端，视频画面永不离开本地设备。
- **8 步向导式工作台（Liquid Glass UI）**：
  1. **原语言**：支持 19 种源语言 + ASR 自动语种探测。
  2. **翻译方式**：极速直译 / LLM 上下文精译 + 一键源字幕语法规整（多语种共享一次规整）。
  3. **目标语言**：多语言标签并发出片（自动排除源语言）。
  4. **配音音色**：支持「原声零样本克隆」与「内置预设音色」按语种独立切换；内置 60fps Canvas 波形裁剪器、VAD/SNR 智能 Top-3 参考人声推荐、本地即时试听与 1–4 说话人配置。
  5. **音频混合**：保留原声音量调节（0%–100%）+ AI 背景环境音/BGM 分离（互斥联动）。
  6. **字幕样式**：双轨开关（原语言上层 / 目标语言贴底）、字号/配色/毛玻璃胶囊，右侧所见即所得实时预览。
  7. **画面风格**：9 种 WebGL2 滤镜（原画、柔光、晶格、像素、水彩、水粉、日系清透、霓虹、复古胶片）+ 3 种作用范围（整帧 / 仅人物 / 仅背景）+ 长按即时对比原画。
  8. **复核与启动**：WebCodecs / WebGPU / COOP-COEP / OPFS 3× 存储空间预检。
- **断点续跑与本地存储**：工程清单存 IndexedDB（Dexie.js），大体积音视频流式存 OPFS（Dedicated Worker `FileSystemSyncAccessHandle`），刷新或中断后精准续跑，已合成配音句不重复请求后端。
- **浏览器端音频精调与零等待预览**：
  - 完整性校验 + 变速不变调（WSOLA ≤2.0×，50ms 容差，尾部静音裁切）。
  - 48kHz 离线多轨混音（重叠自动顺延 + 软限幅防爆音）。
  - 无需等待导出即可实时同步预览成片，支持多语种轨道秒切、长按听原声、在线字幕微调与单句重配。
- **极速本地视频融合导出**：
  - **无损直拷通道（Fast Mux）**：无字幕烧录/滤镜时直接拷贝原视频码流封装 MP4，秒级出片且 100% 无损。
  - **硬件加速渲染通道（WebCodecs + WebGL2 + OffscreenCanvas）**：支持 9 种滤镜、人物/背景范围蒙版与锐利毛玻璃双语字幕烧录，内置 Screen Wake Lock 防休眠与 AI 合成合规提示。
- **Go 极轻后端 + 三层零残留自动清理**：
  - **第一层（实时）**：上传中断/超限/校验失败 `defer` 秒删；ASR、人声分离、说话人分离的临时输入音频用完即焚；取消任务立即终止推理并删除半成品；下载完成后进入 5 分钟极短宽限期。
  - **第二层（定时）**：每 2 分钟巡检过期 `staging`、`asr`、`separate`、`out`、`voices`（24h 未使用自动清理）与 SQLite 终态行 + `PRAGMA incremental_vacuum`；定期扫描磁盘孤儿文件。
  - **第三层（兜底）**：启动前执行 `BootSweep` 清空崩溃残留；磁盘低于高水位阈值自动触发 `EmergencyReclaim`。

---

## 系统架构

```text
┌─────────────────────────── 浏览器端（React 19 + TS + Vite 6） ───────────────────────────┐
│  Liquid Glass UI (8 步向导 / 波形裁剪 / 双语字幕编辑 / 零等待预览 / 13 语种含 RTL)         │
│  状态与存储：Zustand + IndexedDB (Dexie) + OPFS Worker (SyncAccessHandle，防 OOM)         │
│  媒体引擎：本地音轨抽离 → VAD/SNR 筛选 → 词级断句/SRT → WSOLA 变速 → 48kHz 混音 → 封装导出  │
└──────────────────────────┬────────────────────────────────────────▲──────────────────────┘
                           │ 仅传输压缩音频 & JSON（零视频帧）         │ SSE 实时进度 + 压缩配音
                           ▼                                        │
┌──────────────────────── Go 单进程极轻控制面（HTTP/2 + chi + SQLite） ────────────────────┐
│  CORS + COOP/COEP + 匿名 HMAC 会话 Cookie / X-Api-Key + IP 限流 + 三层零残留 Cleaner       │
│   POST /v1/session        POST /v1/asr              POST /v1/translate                   │
│   POST /v1/voices         GET  /v1/preset-voices    POST /v1/audio/separate              │
│   POST /v1/jobs           GET  /v1/jobs/{id}/events POST /v1/diarize                     │
│   GET  /v1/audio/{token}  DELETE /v1/jobs/{id}                                           │
└──────────────────────────────────────────┬───────────────────────────────────────────────┘
                                           │ 共享本地卷（仅传路径）
                                           ▼
┌──────────────────────────────── Python AI 推理 Workers ──────────────────────────────────┐
│  qwen3_tts_worker (Qwen3-TTS 0.6B) │ asr_worker (Faster-Whisper) │ separate_worker       │
└──────────────────────────────────────────────────────────────────────────────────────────┘
```

---

## 目录结构

```text
VoiceCloneWeb/
├── cmd/server/              # Go 控制面入口（启动 BootSweep + Cleaner + HTTP 服务）
├── internal/
│   ├── asr/                 # 异步 ASR 任务管理（推理完立即删除输入音频）
│   ├── audio/               # ffprobe / ffmpeg 音频质量校验与 24kHz 标准化
│   ├── blobs/               # 磁盘存储、签名下载令牌、staging 与孤儿目录扫除
│   ├── cleaner/             # 三层零残留垃圾清理器与压测单测
│   ├── config/              # 环境变量配置与校验
│   ├── contract/            # OpenAPI 与 Router 强一致性契约测试
│   ├── diarize/             # 多说话人分离（S1–S4）
│   ├── domain/              # 领域模型与错误码
│   ├── httpapi/             # REST / SSE 处理器、CORS、COOP/COEP、会话鉴权
│   ├── security/            # API Key 校验 + HMAC 浏览器会话签发器
│   ├── separate/            # 人声 / 背景环境音分离任务管理
│   ├── store/               # SQLite WAL + Incremental Vacuum 持久化
│   ├── translate/           # 无状态批量翻译与源字幕语法规整（Mock / OpenAI 兼容）
│   ├── tts/                 # Qwen3-TTS gRPC 客户端（超时 + 熔断）与 Mock 引擎
│   └── worker/              # 单卡串行队列、任务取消与 SSE 事件发布中心
├── model_workers/
│   ├── qwen3_tts_worker/    # Qwen3-TTS 声音克隆推理 Worker
│   ├── asr_worker/          # Faster-Whisper / Mock 词级 ASR Worker
│   └── separate_worker/     # Demucs / Mock 人声与环境音分离 Worker
├── proto/                   # gRPC 契约（inference/v1、asr/v1）
├── docs/openapi.yaml        # 唯一 API 真源（自动生成前端 TypeScript 类型）
├── deployments/             # Dockerfile、Dockerfile.web、Caddyfile（COOP/COEP + SSE）
├── web/                     # React 19 + TypeScript + Vite 6 前端工作台
└── docker-compose.yml       # Caddy + Go API + GPU Worker 一键编排
```

---

## 快速开始

### 方式一：本地开发模式（推荐，无需 GPU，Mock AI + 真实浏览器音画处理）

需要环境：Go 1.24+、Node.js 20+。

```bash
# 1. 启动 Go 极轻后端（默认 mock 推理，监听 :8080）
make run

# 2. 新开终端，安装前端依赖并启动 Vite 工作台（监听 :5173，自动注入 COOP/COEP）
cd web && npm install
make web-dev
```

浏览器打开 `http://localhost:5173`，拖入任意本地视频即可体验完整的 8 步向导、波形筛选、字幕编辑、实时预览与本地导出。

### 方式二：Docker Compose 一键启动

```bash
# 无 GPU 本地体验模式（Caddy :3000 + Go API + Mock Worker）
docker compose -f docker-compose.yml -f docker-compose.cpu.yml up -d --build

# 生产 GPU 模式（需 nvidia-container-toolkit 与模型权重）
python3 scripts/download_weights.py
docker compose up -d --build
```

启动后访问 `http://localhost:3000`（由 Caddy 自动下发 `Cross-Origin-Opener-Policy: same-origin` 与 `Cross-Origin-Embedder-Policy: require-corp`，并对 `/v1/*` 关闭 SSE 缓冲）。

---

## 常用命令（Makefile）

| 命令 | 说明 |
| --- | --- |
| `make run` | 启动 Go 控制面（默认 Mock 推理） |
| `make web-dev` | 启动前端开发服务器（`:5173`） |
| `make web-build` | 构建前端生产静态包到 `web/dist` |
| `make gen-api-client` | 从 `docs/openapi.yaml` 一键生成 `web/src/api/schema.d.ts` |
| `make test-race` | 运行 Go 全量竞态测试（含 OpenAPI 契约与零残留清理测试） |
| `make web-test` | 运行前端 Vitest 单元测试 |
| `make test-all` | 运行 Go + Python + 前端全量测试 |

---

## API 概览

完整契约见 [docs/openapi.yaml](docs/openapi.yaml)（由 `internal/contract/openapi_test.go` 强制校验与路由一致）：

| 方法与路径 | 说明 |
| --- | --- |
| `GET /health/live` | 进程存活探针 |
| `POST /v1/session` | 签发浏览器匿名 HMAC 会话 Cookie 与令牌 |
| `POST /v1/voices` / `GET` / `DELETE` | 上传 3–30s 参考音频并标准化为 24kHz WAV |
| `GET /v1/preset-voices` | 获取内置高质量预设音色列表（支持 `?language=` 过滤） |
| `POST /v1/jobs` / `GET` / `DELETE` | 提交/查询/取消配音批次（支持 `clone`/`preset`、`language`、`opus`/`m4a`/`wav`） |
| `GET /v1/jobs/{jobId}/events` | SSE 实时推送逐句合成进度与短时下载链接 |
| `GET /v1/audio/{token}` | 流式下载单句配音（下载后进入 5 分钟宽限期自动清理） |
| `POST /v1/asr` / `GET` / `DELETE` | 异步词级语音识别与自动语种探测（推理完立即删输入音频） |
| `POST /v1/translate` | 无状态批量字幕翻译与源字幕语法规整 |
| `POST /v1/audio/separate` / `GET` / `ambient` | 人声与背景环境音分离并下载 `ambient.opus` |
| `POST /v1/diarize` | 多说话人分离（最多 4 位说话人 `S1`–`S4`） |

---

## 关键环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `VC_ENV` | `development` | `development` 或 `production` |
| `VC_API_KEY` | 开发占位符 | 生产环境必填（≥32 字符），用于程序鉴权与签名派生 |
| `VC_ALLOW_BROWSER_SESSION` | `true` | 允许浏览器通过 `/v1/session` 获取匿名 HMAC 会话 |
| `VC_CORS_ORIGINS` | `http://localhost:5173,...` | 允许跨域的前端源列表（逗号分隔） |
| `VC_COOP_COEP` | `true` | 下发跨源隔离头以启用 `SharedArrayBuffer` |
| `VC_INFERENCE_MODE` | `mock` | `mock` 或 `grpc` |
| `VC_TRANSLATE_API_URL` | 空（走 Mock） | 可选 OpenAI 兼容翻译接口地址（配合 `VC_TRANSLATE_API_KEY` / `VC_TRANSLATE_MODEL`） |
| `VC_OUTPUT_GRACE` / `VC_OUTPUT_TTL` | `5m` / `30m` | 配音片段下载后宽限期 / 未下载 TTL |
| `VC_VOICE_TTL` / `VC_STAGING_TTL` | `24h` / `10m` | 闲置参考音 TTL / 断连暂存文件 TTL |
| `VC_CLEANER_INTERVAL` | `2m` | 后台三层清理巡检间隔 |

---

## 上线部署与平台选型分析

### 1. 各模块第三方依赖与硬件需求

`VoiceCloneWeb` 虽然将视频解码、混音、滤镜与封装全部放在了浏览器端，但完整上线仍分为 3 层，对托管平台的要求差异很大：

| 模块 | 代码位置 | 必须安装的第三方工具 / 依赖 | 硬件需求 | 免费平台能否运行 |
| --- | --- | --- | --- | --- |
| **前端 UI** | `web/`、`deployments/Caddyfile` | 构建需 Node.js 22，上线后为纯静态包；需支持配置 `COOP/COEP` HTTP 响应头（用于开启 `SharedArrayBuffer` / WebCodecs） | 无（纯静态） | **完全免费**（Cloudflare Pages / Vercel / Netlify） |
| **Go 控制面后端** | `cmd/server/main.go`、`deployments/Dockerfile` | 必须安装系统级 **`ffmpeg` / `ffprobe`**（用于校验上传的参考音频，缺少会拒绝上传），内置 SQLite 无需外部数据库；需支持 SSE 长连接且禁缓冲 | 极低（1 核 512MB–1GB 内存即可） | **可免费/极低价跑**（Render 免费版 / 轻量 VPS） |
| **Python AI 推理层** | `model_workers/`、`scripts/download_weights.py` | **NVIDIA CUDA 12.4 + cuDNN**、Python 3.10+、**PyTorch 2.6**、`torchaudio`、`qwen-tts`、`ffmpeg`、约 **1.8GB+ 的 `Qwen3-TTS-12Hz-0.6B-Base` 模型权重**（以及可选的 `faster-whisper` / `demucs`） | **需要 NVIDIA GPU**（推荐 ≥ 8GB 显存，共享内存 `shm_size ≥ 2GB`） | **常规免费平台无法运行**（无 GPU 且 512MB–1GB 内存会直接 OOM） |

> **当前代码接入说明**：
> - **Qwen3-TTS 声音克隆**与 **OpenAI 兼容翻译**（`internal/translate/service.go`，配置 `VC_TRANSLATE_API_URL` 即可直连 DeepSeek / Gemini / 通义千问等外部 API，不占本地算力）均已完整接入。
> - **ASR 语音识别**（`cmd/server/main.go` 默认传 `nil` 走 `MockEngine`）与 **人声/背景音分离**（`internal/separate/service.go` 当前为文件拷贝占位）在主入口尚未默认挂载真实 `faster-whisper` / `demucs` Worker。
> - 仅启用 `docker-compose.cpu.yml` 的 `mock` 模式虽无需 GPU，但输出为正弦测试音而非人声，且 `VC_ENV=production` 会强制禁止使用 `mock`。

### 2. 为什么 GitHub Pages 与常规免费平台跑不动完整项目？

- **GitHub Pages**：仅支持静态 HTML/JS/CSS，无法运行 Go 服务、无法安装 `ffmpeg`、更无法运行 Python GPU 推理；且不支持自定义 HTTP 响应头（难以原生下发 `COOP/COEP`）。
- **Vercel / Netlify / Cloudflare Pages**：非常适用于托管前端静态包（且原生支持配置 `COOP/COEP` 响应头），但 Serverless 函数有体积与超时限制且无 GPU，无法容纳 PyTorch 与模型权重。
- **Render / Koyeb / Fly.io 免费版**：虽然支持 Docker（可装 `ffmpeg` 跑 Go 后端），但免费实例仅 512MB 左右内存且无 GPU，加载 PyTorch 与模型权重会直接 OOM；纯 CPU 推理速度亦无法满足在线使用。

### 3. 高性价比与免费上线方案对比

> **避坑提示**：个人或早期项目不建议直接租用包月传统 GPU 云服务器（单张 T4/A10 通常 ¥1,500–4,000/月，闲置成本极高）。建议按场景选择以下 4 种方案：

#### 方案一：接近 0 成本运行真实自托管模型（个人 / 低流量推荐）

采用**前后端 + Serverless GPU 拆分架构**：

- **前端**：托管于 **Cloudflare Pages** 或 **Vercel**（**永久免费**，自带全球 CDN、HTTPS 与自定义 `COOP/COEP` 响应头）。
- **Go 后端**：部署于 **Oracle Cloud 永久免费 ARM 实例**（4 核 24GB），或国内腾讯/阿里云轻量应用服务器（约 **¥30–60/年**），容器内安装 `ffmpeg` 与 SQLite。
- **AI 推理（TTS / ASR）**：部署至 **按秒计费 Serverless GPU 平台**（无请求时缩容至 0，不产生费用）：
  - **海外首选 Modal**：每月赠送 **$30 免费额度**，专为 Python + PyTorch + GPU 设计，个人低流量几乎零成本。
  - **国内备选**：**阿里云函数计算 FC（GPU 版）**，按调用时长秒级计费。
- **翻译**：通过 `VC_TRANSLATE_API_URL` 接入 DeepSeek / Gemini / 通义千问等按量 API。
- **架构注意**：当前 `docker-compose.yml` 中 Go API 与 Python Worker 通过共享本地 `/data` 卷传递文件路径；拆分跨机部署时，需调整为通过 gRPC/HTTP 直接传输音频字节流或短时下载链接。

#### 方案二：最省心、最适合正式运营（无 GPU 运维，纯接商用 API）

- **前端**：Cloudflare Pages（**免费**）。
- **Go 后端**：普通 CPU 轻量服务器（¥30–60/年，仅需安装 `ffmpeg`）。
- **AI 能力全部接入按量付费外部 API**：
  - 声音克隆 TTS：阿里云百炼（CosyVoice / Qwen-TTS API）、Fish Audio、MiniMax、ElevenLabs 等。
  - 语音识别 ASR：Groq Whisper（含免费额度）、阿里云百炼 Paraformer、OpenAI Whisper API。
  - 字幕翻译：DeepSeek / Gemini / 通义千问 API。
- **优势**：无需维护 CUDA / PyTorch / 权重校验与冷启动问题，按用量计费，低流量阶段月成本仅数元至数十元。

#### 方案三：完全免费演示 / 作品集展示

- **本地主机 + 内网穿透（¥0）**：在本地 Apple Silicon Mac 或 NVIDIA 显卡主机运行服务，通过 **Cloudflare Tunnel（免费）** 绑定公网域名对外访问（适合演示与小范围自用，关机即停）。
- **Hugging Face Spaces / 魔搭创空间**：Hugging Face Spaces 免费提供 **2 核 16GB 内存 + 50GB 磁盘**的 Docker 容器（可运行前端 + Go + Mock，或低速 CPU 演示；升级 Pro $9/月可使用共享 ZeroGPU；免费实例 48 小时无访问自动休眠）。

#### 方案四：`docker-compose.yml` 零改动直接上线（短期测试 / 演示）

- **国内**：**AutoDL / 恒源云** 按小时租用 RTX 3090 / 4090（约 **¥1.5–2.5/小时**），需要演示时开机，用完关机停费。
- **海外**：**RunPod / Vast.ai** 按小时租用 RTX 3090 / L4（约 **$0.2–$0.4/小时**）。

---

## 许可与合规说明

- 使用声音克隆导出的视频会展示清晰的 AI 合成提示，请确保拥有参考人声的合法授权并遵守当地 AI 生成内容标识规范。
