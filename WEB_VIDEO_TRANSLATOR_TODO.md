# VoiceCloneWeb — 网页版视频语音转换器完整开发蓝图与 TODO 清单

> **产品定位**：在浏览器端 100% 复刻 [VideoTranslatorIOS](../README.md) 的核心体验——上传本地视频 → 浏览器抽离音频 → 极轻后端仅做 AI 音频处理（识别 / 翻译 / 原声克隆与配音）→ 浏览器端完成变速对齐、混音、实时预览、字幕/滤镜渲染与极速本地视频封装下载。
>
> **核心架构原则**：
> 1. **视频画面永不上传服务器**：服务器端永远不接触视频文件与视频帧，节省 95%+ 服务器带宽与算力。
> 2. **前端极重、后端极轻**：工程状态、断点续跑、波形筛选、智能断句、SRT 编解码、变速对齐、多轨混音、实时预览与视频融合全部下沉到浏览器（Web Workers + WebCodecs + Web Audio + OPFS + IndexedDB）；Go 后端只做**极简无状态/短 TTL 的 AI 推理调度网关**。
> 3. **性能最优、代码最优雅**：强类型端到端契约（OpenAPI → TypeScript）、流式零拷贝架构、Apple 级 Liquid Glass 视觉与物理弹簧动效。

---

## 一、整体架构与前后端职责划分

```text
┌──────────────────────────────── 浏览器端（重逻辑 / 零服务器视频流量） ────────────────────────────────┐
│                                                                                                     │
│  [React 19 + TypeScript + Tailwind v4 + Motion UI]                                                  │
│    ├─ 8 步向导配置 / 波形参考音裁剪 / 双语字幕编辑器 / 零等待同步预览器                              │
│    └─ 本地状态机：Zustand + IndexedDB (Dexie.js) + OPFS (大文件流式存储，防 OOM，刷新断点续跑)       │
│                                                                                                     │
│  [Web Worker 多线程媒体引擎（主线程保持 60fps 流畅动画）]                                            │
│    ├─ 1. 音轨分离与压缩：Mediabunny/WebCodecs (降级 ffmpeg.wasm) → 16kHz Opus (2–3MB) 用于上传      │
│    ├─ 2. 本地 VAD/SNR 分析：自动筛选 3–10s 干净参考人声片段                                          │
│    ├─ 3. 智能字幕引擎：词级时间轴 → 行级断句 (SentenceSegmenter) → 双语 SRT 编解码                  │
│    ├─ 4. 音频对齐与混音：Signalsmith Stretch WASM (≤2.0× 变速不变调) + OfflineAudioContext 混音     │
│    └─ 5. 视频封装导出：                                                                              │
│          ├─ 无烧录/滤镜：Mediabunny/MP4Box `-c:v copy` 无损直拷（10分钟1080p 仅 1–3 秒）             │
│          └─ 有烧录/滤镜：WebCodecs 硬件编解码 + WebGL2 9种滤镜 + WebGPU 人物分割 + OffscreenCanvas   │
└──────────────────────────┬─────────────────────────────────────────────▲────────────────────────────┘
                           │ 仅传输压缩音频 & JSON（无视频帧）            │ SSE 进度 + 压缩配音片段
                           ▼                                             │
┌─────────────────────────── Go 单进程极轻控制面（沿用并演进 VoiceCloneWeb） ──────────────────────────┐
│  HTTP/2 + chi + CORS + COOP/COEP + SSE + 限流 + 磁盘水位保护 + 自动清理 (短 TTL，不存用户工程)       │
│    ├─ POST /v1/asr              接收 16kHz Opus → 返回词级时间轴 JSON + 自动语种探测（用完即删）     │
│    ├─ POST /v1/translate        批量翻译 + 可选 LLM 语法规整（纯 JSON，无状态）                      │
│    ├─ POST /v1/voices           上传 3–10s 参考人声 → 标准化 24kHz WAV（短 TTL）                     │
│    ├─ GET  /v1/preset-voices    返回内置预设音色列表                                                 │
│    ├─ POST /v1/jobs             提交分片配音任务（支持 language、克隆/预设音色、输出 Opus/M4A）      │
│    ├─ GET  /v1/jobs/{id}/events SSE 实时推送逐句合成进度（替代高频轮询）                             │
│    ├─ GET  /v1/audio/{token}    流式下载压缩配音片段（下载后宽限期自动清理）                         │
│    └─ POST /v1/audio/separate   (可选) 人声/BGM 分离，返回压缩 ambient.opus 供浏览器混音             │
└──────────────────────────────────────────────┬──────────────────────────────────────────────────────┘
                                               │ 内部 gRPC（共享本地卷，仅传路径）
                                               ▼
┌──────────────────────────────────── Python AI 推理 Workers ─────────────────────────────────────────┐
│  ├─ qwen3_tts_worker  （已有：Qwen3-TTS 0.6B Base 零样本声音克隆，补齐 language 透传与预设音色）    │
│  ├─ asr_worker        （新增：Faster-Whisper / Qwen3-ASR，输出词级时间戳 + 语种检测）               │
│  ├─ translate_worker  （新增：对接 LLM API / 本地开源翻译模型，支持规整与多语种翻译）               │
│  └─ separate_worker   （可选：轻量 MDX-Net / Demucs，分离人声与背景环境音）                         │
└─────────────────────────────────────────────────────────────────────────────────────────────────────┘
```

### 为什么这套架构性能最优、后端压力最小？
1. **上传体积减少 95%+**：浏览器端先剥离视频画面并将音频压为 16kHz 单声道 Opus（10 分钟仅 ~2.5MB），后端不再承受大文件上传压力。
2. **下载体积减少 85%+**：后端合成音频输出 24kHz Opus/M4A（单句 3 秒仅 ~12KB，150 句总计不到 2MB），通过 HTTP/2 多路复用并发拉取，且下载后自动销毁。
3. **零后端数据库膨胀**：用户工程列表、视频缩略图、字幕编辑记录、中断进度全存在浏览器的 **IndexedDB + OPFS**，服务器无需维护持久化用户工程表与对象存储。
4. **零服务器视频渲染成本**：本地预览无需等待导出；导出时无滤镜走 `-c:v copy` 秒出片，有滤镜/字幕走 **WebCodecs 硬件加速**，比 `ffmpeg.wasm` 软编码快 10–30 倍且极低内存占用。

---

## 二、前端技术栈选型推荐

### 推荐首选：**React 19 + TypeScript 5（严格模式）+ Vite 6**

| 方案 | 适用度 | 优缺点对比 |
| --- | --- | --- |
| **Vite 6 + React 19 + TypeScript（强烈推荐）** | ⭐⭐⭐⭐⭐ | **最契合 Go 后端架构**。打包为纯静态资源，可由 Caddy/Nginx 或 Go 直接托管，无需额外维护 Node.js SSR 服务；对 Web Workers、WASM、WebCodecs、OPFS、严格 `COOP/COEP` 响应头支持最干净、构建与热更新极快。 |
| Next.js 15 (App Router) | ⭐⭐⭐☆ | 适合需要 SEO 的官网/博客/营销落地页；但对于重媒体工作台，SSR/RSC 反而会与浏览器专有 API（WebCodecs/OPFS/AudioContext）频繁冲突，需要大量 `'use client'` 规避，且多出一层 Node 服务运维。**建议：工作台用 Vite + React SPA；未来若做 SEO 官网，再单独用 Next.js/Astro 挂在根域名，工作台放 `/studio` 或 `app.` 子域名。** |
| Vue 3 / SvelteKit | ⭐⭐⭐⭐ | 生态优秀，但音视频工具类组件（高级动画库 Motion、Radix 无头组件、WebGL/Canvas 工具链）在 React + TS 生态中最成熟、招聘与 AI 协作质量最高。 |

### 完整前端技术选型清单
- **核心框架**：`React 19` + `TypeScript 5.x (strict: true)` + `Vite 6`
- **样式与设计系统**：`Tailwind CSS v4` + `Radix UI`（无障碍无头组件）+ `lucide-react` 图标；视觉风格对齐 **macOS / iOS 26 Liquid Glass**（柔和半透明毛玻璃层次、细腻高光描边、动态微光渐变、自适应深色/浅色模式）
- **高级动画引擎**：
  - `motion`（原 Framer Motion）：弹簧物理动效、8 步向导共享元素过渡（`layoutId`）、卡片微交互、平滑数字与进度环动画
  - `Canvas 2D / WebGL2`：60fps 音频波形拖拽选区、实时滤镜渲染、双语毛玻璃字幕实时预览
- **状态管理与本地存储**：
  - `Zustand`（轻量响应式状态机，细粒度订阅避免重渲染）
  - `Dexie.js`（IndexedDB 封装，存工程清单、字幕与配置，支持刷新/关闭后断点续跑）
  - **OPFS（Origin Private File System）**（浏览器原生高性能沙盒文件系统，流式读写 GB 级本地视频与音轨，绝不 OOM）
- **浏览器端媒体核心**：
  - `mediabunny`（现代 TypeScript WebCodecs 封装/解封装库，支持 MP4/MOV/WebM/AAC/Opus，支持流式写入 OPFS）
  - **WebCodecs API**（`VideoDecoder` / `VideoEncoder` / `AudioDecoder` / `AudioEncoder` 硬件加速）
  - `@ffmpeg/ffmpeg`（`ffmpeg.wasm` 多线程版，作为 MKV/AVI 等冷门容器格式的自动兜底）
  - **Signalsmith Stretch (WASM)** + `Web Audio API`（工作室级「变速不变调」音频时长对齐与多轨混音）
  - `@mediapipe/tasks-vision`（浏览器端 WebGPU/WASM 人物分割，复刻 iOS 的「仅人物 / 仅背景」滤镜范围）
- **工程化与类型安全**：
  - `openapi-typescript` + `openapi-fetch`（从后端 `docs/openapi.yaml` 自动生成强类型 API 客户端）
  - `Vitest`（核心算法单测）+ `Playwright`（端到端浏览器媒体流程测试）+ `Biome`（极速 Lint & Format）

---

## 三、完整开发流程与详细 TODO 清单

---

### Phase 0：架构底座、工程初始化与跨端契约

- [x] **0.1 规划目录结构与 Monorepo 协作方式**
  - [x] 保持 `VoiceCloneWeb/` 独立运行，在其下新增 `web/` 目录存放前端工程，形成清晰分层：
    - `cmd/` & `internal/`：Go 极轻控制面
    - `model_workers/`：Python AI 推理 Workers
    - `docs/openapi.yaml`：唯一接口真源（Single Source of Truth）
    - `web/`：React 19 + TypeScript + Vite 前端工作台
  - [x] 在根目录 `Makefile` 中增加统一命令：`make web-dev`、`make web-build`、`make gen-api-client`、`make test-all`。

- [x] **0.2 初始化前端工程 (`web/`)**
  - [x] 使用 Vite 6 初始化 React 19 + TypeScript (`strict: true`, `noUncheckedIndexedAccess: true`)。
  - [x] 配置 `Tailwind CSS v4`、`Radix UI`、`motion`、`zustand`、`dexie`、`lucide-react`、`i18next`。
  - [x] 配置 `Biome`（代码检查与格式化）、`Vitest`、路径别名 `@/*`。
  - [x] 在 `vite.config.ts` 中配置开发期代理（`/v1` → `http://localhost:8080`）与**必需的跨源隔离响应头**：
    - `Cross-Origin-Opener-Policy: same-origin`
    - `Cross-Origin-Embedder-Policy: require-corp`
    - （确保开发和生产环境都能开启 `SharedArrayBuffer`，支撑多线程 WASM 与高性能 Worker 通信）

- [x] **0.3 Go 后端 Web 基础设施适配**
  - [x] 在 [internal/httpapi/middleware.go](internal/httpapi/middleware.go) 中新增可配置的 **CORS 中间件**（允许前端域名、预检 `OPTIONS`、暴露 `Retry-After` 与 `X-Request-Id`）。
  - [x] 新增 **COOP/COEP 安全头中间件**（当 Go 直接托管前端静态资源或同域反代时自动下发）。
  - [x] 升级鉴权策略（[internal/security/principal.go](internal/security/principal.go)）：保留 `X-Api-Key` 给程序调用，同时支持面向浏览器的**无感匿名会话 Cookie / HMAC 签名 Token + IP 级令牌桶限流**，避免在前端代码中硬编码静态密钥。
  - [x] 扩展 [docs/openapi.yaml](docs/openapi.yaml) 并接入 `openapi-typescript`，保证后续每新增一个 API，前端一键生成零误差 TypeScript 类型。

---

### Phase 1：Go 极轻后端 API 升级（纯 AI 推理控制面）

> **核心原则**：后端不保存长期工程、不碰视频帧、不做重音频拼接；所有上传的临时音频和生成的配音片段均带短 TTL，下载或推理完成后由现有 `cleaner` 自动清理。

- [x] **1.1 升级现有 TTS / 声音克隆接口（兼容并增强 `/v1/voices` & `/v1/jobs`）**
  - [x] **修复 `language` 透传缺失**：在 [internal/httpapi/jobs.go](internal/httpapi/jobs.go) 的 `createJobRequest` 与 `domain.Job` 中增加 `language` 字段（支持 10 种克隆语言 + `auto`），透传到 [internal/tts/grpc.go](internal/tts/grpc.go) 与 `inference.proto`。
  - [x] **支持压缩音频输出**：扩展 `format` 支持 `opus` / `m4a`（默认 `opus`，兼容 `wav`），在 Go 侧或 Worker 侧将 24kHz 输出压缩为 48kbps Opus，单句体积缩小 ~8–10 倍，大幅降低服务器出口带宽。
  - [x] **支持预设音色与统一合成入口**：
    - 新增 `GET /v1/preset-voices`（按语言返回后端支持的非克隆高质量预设音色列表，复刻 iOS 系统音色兜底能力）。
    - `POST /v1/jobs` 支持 `voice_type: "clone" | "preset"`；当为 `preset` 时使用 `preset_voice_id`，无需上传参考音频。
  - [x] **放宽或优化分批限额**：支持单次 job 最多 50 条文本（前端对超长视频自动按 30–50 句切分批次提交，避免单任务长时间独占队列）。
  - [x] **新增 SSE 实时进度流**：`GET /v1/jobs/{jobId}/events`（`text/event-stream`），每合成完 1 句立即推送 `{index, status, duration_ms, audio_url}`，前端立刻开始并行拉取音频，彻底替代轮询。

- [x] **1.2 新增轻量化语音识别接口（`POST /v1/asr`）**
  - [x] 定义 gRPC 契约 `proto/asr/v1/asr.proto`（`Transcribe(audio_path, language_hint)` → 返回 `detected_language` + `words: [{text, start_ms, end_ms, confidence}]`）。
  - [x] 新增 `model_workers/asr_worker/`（支持 `mock` 模式与真实 `faster-whisper` / `Qwen3-ASR` 后端，输出精准词级时间戳）。
  - [x] Go 侧实现 `POST /v1/asr`（流式落盘 16kHz Opus/M4A/WAV，上限如 50MB/2小时音频）→ 异步入队返回 `202 {task_id}` → 通过 `GET /v1/asr/{taskId}` 或 SSE 返回词级时间轴 JSON。
  - [x] **零残留清理**：ASR 完成后立即删除临时上传的音频文件，只保留极小的 JSON 结果直至前端拉取后过期清理。

- [x] **1.3 新增轻量化翻译与字幕规整接口（`POST /v1/translate`）**
  - [x] 定义接口接收 `{source_lang, target_langs[], lines: [{index, text}], normalize_source: bool, mode: "fast" | "llm"}`。
  - [x] 实现字幕语法规整（补标点、去口癖，多目标语言共享一次规整结果）与批量上下文感知翻译（严格保证输出行数与 `index` 一一对应，统计空译数）。
  - [x] 后端通过可插拔 Provider 抽象（支持 `mock`、OpenAI-compatible LLM API、或本地开源翻译模型），保持纯无状态 HTTP 处理，不落盘、不占 GPU 队列。

- [x] **1.4（可选增强）人声 / 环境音分离接口（`POST /v1/audio/separate`）**
  - [x] 新增轻量 `separate_worker`（MDX-Net / Demucs），仅当用户勾选「保留背景环境音」时触发。
  - [x] 输入浏览器上传的压缩音轨，分离出 `vocals.opus`（可选用于提升 ASR 与克隆参考音纯净度）和 `ambient.opus`（返回给浏览器端做本地混音）。
  - [x] 不依赖任何特定硬件（突破 iOS 仅支持 iPhone 16 空间音频的限制，让所有普通电脑视频都能保留 BGM）。

- [x] **1.5（可选增强）多说话人分离接口（`POST /v1/diarize`）**
  - [x] 复刻 iOS 最多 4 位说话人（S1–S4）能力：接收音频与字幕时间段，通过轻量化 ECAPA-TDNN / pyannote 聚类返回每句对应的 `speaker_id` 与置信度。
  - [x] 前端拿到 `speaker_id` 映射后，在本地分别裁出 S1–S4 的参考音并上传 `/v1/voices`，后端无需管理复杂的多人工程状态。

- [x] **1.6 后端全链路「实时 + 定时 + 兜底」垃圾清理与零残留保障（升级 [internal/cleaner/cleaner.go](internal/cleaner/cleaner.go)）**
  - > 现状缺口：当前 `cleaner.go` 只清理过期 `job_items` 输出与 `jobs` 行，**不清理 `voices/` 过期参考音、不扫描磁盘孤儿文件、未处理新增 ASR/人声分离临时文件，也没有启动自检与异常断连回收**。必须升级为「三层防线」确保后端永不堆积垃圾文件：
  - [x] **第一层：实时触发清理（事件驱动，不等定时轮询）**
    - [x] **上传中断 / 校验失败秒删**：所有上传接口（`/v1/voices`、`/v1/asr`、`/v1/audio/separate`）先写入带 `.staging` 后缀的临时目录；监听 `r.Context().Done()`、连接断开、超时、`413` 超大或 `ffprobe` 校验失败时，通过 `defer` 立即删除半截文件与空目录。
    - [x] **一次性中间输入用完即焚**：ASR 识别完成（无论成功或失败）、人声分离完成、或任务被用户取消（`DELETE /v1/jobs/{id}` / `DELETE /v1/asr/{id}`）时，Worker 在 `defer` 中**立即删除原始上传音频**，仅保留极小的结果 JSON 或待下载的压缩输出。
    - [x] **客户端断连 / 放弃任务感知**：当用户主动取消或关闭页面并调用取消接口（前端 `navigator.sendBeacon` / `keepalive` 通知）时，立即从队列摘除未开始任务、向推理 Worker 发送 gRPC Cancel 信号，并删除已生成的半成品输出。
    - [x] **下载完成进入极短宽限期**：音频片段（`/v1/audio/{token}`）或分离环境音被完整流式下载后，立即标记 `downloaded_at`；仅保留极短重试宽限期（如 `5m`），到期立即物理删除。
  - [x] **第二层：精细化定时巡检清理（升级 `Cleaner` 后台循环，默认每 `1–2m` 执行轻量扫描）**
    - [x] 统一制定全类别文件生命周期（TTL，全部支持环境变量配置）：
      | 文件/数据类别 | 存储路径 | 默认 TTL / 策略 | 清理方式 |
      | --- | --- | --- | --- |
      | 上传暂存文件（断连残余） | `data/staging/*` | 超过 `10m` 未提交即视为僵尸文件 | 定时扫描直接删除 |
      | ASR 上传音轨 & 结果 | `data/asr/<id>/` | 音轨推理完**立即删**；结果 JSON `30m` | 实时 + 定时删除 |
      | 人声/环境音分离产物 | `data/separate/<id>/` | 原输入处理完**立即删**；`ambient.opus` 下载后 `5m` / 未下载 `30m` | 实时 + 定时删除 |
      | 合成配音片段 | `data/out/<jobId>/*` | 下载后 `5m` 宽限期；未下载 `30m` | 标记 `expired` 后删文件 |
      | 克隆参考音频 | `data/voices/<voiceId>/` | **新增 TTL**：超过 `24h` 未被新任务引用（更新 `last_used_at`）自动过期 | 软删/删库并删除 `reference.wav` |
      | 终态任务元数据行 | SQLite (`jobs`/`asr_tasks`) | `24h` 后清理记录，定期执行 `PRAGMA incremental_vacuum` | 定时清理防止 DB 膨胀 |
    - [x] **磁盘孤儿文件扫除器（Orphan Reaper）**：每 `15m` 对比磁盘目录（`data/voices/`、`data/out/`、`data/asr/`、`data/separate/`、`data/staging/`）与 SQLite 活跃记录；凡是数据库无对应记录且 `mtime > 15m` 的孤儿文件/空目录（如进程曾被 `SIGKILL`/OOM 强杀导致库删文件未删），全部强制删除，彻底堵死磁盘泄漏漏洞。
  - [x] **第三层：启动自愈 + 磁盘高水位紧急回收**
    - [x] **服务启动立即巡检（Boot Sweep）**：`cmd/server/main.go` 启动监听前先执行一次全量 `staging` 清理与孤儿文件回收，把上次异常崩溃遗留的垃圾一次性清空。
    - [x] **磁盘水位联动紧急清理**：当 `Blobs.FreeBytes()` 低于预警阈值（如 `VC_MIN_FREE_DISK_MB * 2`）时，自动触发一次**紧急提前清理**（优先回收已下载仍在宽限期的文件与最久未使用的 `voices`），在拒绝新请求（`503`）前主动腾出空间。
    - [x] **Python Worker 临时文件隔离**：Worker 仅写入 Go 指定的输出路径，禁止在 `/tmp` 或容器层遗留未清理的缓存音频；配置临时目录上限与启动清理脚本。
    - [x] **可观测性指标与日志**：`Cleaner` 每次巡检输出结构化日志（`staging_removed`、`outputs_removed`、`voices_removed`、`orphans_removed`、`bytes_reclaimed`、`disk_free_mb`），方便运维一眼确认无文件泄漏。

---

### Phase 2：浏览器端本地存储与工程状态机（100% 复刻断点续跑）

> **核心目标**：把 iOS 的 `ProjectStore` + `ProjectManifest` 完整搬进浏览器，实现刷新页面、关闭浏览器甚至断网重连后从断点精确恢复，服务器零存储负担。

- [x] **2.1 OPFS（Origin Private File System）大文件存储引擎 (`web/src/core/storage/opfs.ts`)**
  - [x] 封装基于 `navigator.storage.getDirectory()` 的目录管理器，复刻 iOS `ProjectPaths` 结构：
    ```text
    projects/<projectId>/
      ├─ source/original.<ext>       # 用户导入的源视频（流式写入，不进 JS 堆内存）
      ├─ audio/source_48k.pcm|m4a    # 浏览器提取的原音轨（用于本地混音与参考音裁剪）
      ├─ audio/upload_16k.opus       # 压缩后的上传音轨（ASR 用完可删）
      ├─ audio/ambient.opus          # 可选：分离出的背景环境音
      ├─ tts/<lang>/0001.opus        # 从后端拉取并缓存的逐句配音
      ├─ aligned/<lang>/0001.wav     # 本地变速对齐后的片段
      ├─ mixed/<lang>.m4a            # 本地混音完成的完整目标音轨
      └─ output/<name>-<lang>.mp4    # 本地封装/渲染完成的最终成片
    ```
  - [x] 全部大文件读写在 **Dedicated Worker** 中使用 `FileSystemSyncAccessHandle`（同步句柄性能接近原生磁盘 IO）。
  - [x] 实现存储配额检查 `checkStorageQuota(videoBytes)`（调用 `navigator.storage.estimate()`，复刻 iOS 3× 空间预检）与工程一键删除/缓存清理。

- [x] **2.2 IndexedDB 工程清单与状态机 (`web/src/core/storage/db.ts`)**
  - [x] 使用 `Dexie.js` 建立 `projects` 表，TypeScript 类型完整对齐 iOS `ProjectManifest` 与 `TargetLanguagePlan`：
    - 状态枚举：`imported → configured → transcribed → translated → voiced → aligned → mixed → exported`
    - 多目标语言计划：每种语言独立记录 `stage`、所选音色（克隆/预设）、完成句数、空译数、变速/裁剪统计。
  - [x] 每完成一个阶段原子更新 IndexedDB；页面重启时自动恢复未完成工程并提示「从断点继续」。

---

### Phase 3：浏览器端音频提取、参考音筛选与智能字幕引擎

- [x] **3.1 极速音轨分离与视频探针 (`web/src/core/media/probe.ts` & `audioExtractor.ts`)**
  - [x] 使用 `mediabunny` 在 Worker 中解析本地视频元信息（时长、分辨率、帧率、编码格式、文件大小）并截取高质量封面缩略图（WebP）。
  - [x] 音轨分离双引擎策略：
    - **主通道（极速）**：`mediabunny` + WebCodecs `AudioDecoder` 解复用并编码为 16kHz 单声道 Opus（上传用）+ 48kHz 本地音轨（混音用），全程不解码视频帧。
    - **兜底通道**：遇到 MKV/AVI/AC3 等 WebCodecs 不支持的格式时，按需懒加载 `@ffmpeg/ffmpeg`（WASM MT）完成抽离。

- [x] **3.2 浏览器端智能参考人声筛选器 (`web/src/core/audio/referencePicker.ts`)**
  - [x] 复刻 iOS 的能量 VAD、自适应噪声底、SNR（信噪比）与削波检测算法（纯 TypeScript，运行在 Worker 中）。
  - [x] 自动从本地原音轨中评分并推荐 Top-3 段最干净的 3–10 秒人声片段（支持多说话人按 S1–S4 分别推荐）。
  - [x] 提供可视化波形裁剪工具：用户可在波形上拖拽调整起止点、即时本地试听、编辑参考文本，确认后在浏览器端裁出 WAV 再上传 `POST /v1/voices`。

- [x] **3.3 复刻智能字幕断句与 SRT 编解码 (`web/src/core/subtitles/`)**
  - [x] 将 iOS 的 `WordTimeline`、`SentenceSegmenter`、`SRTCodec` 完整移植为纯 TypeScript 模块（零外部依赖 + 完整 Vitest 单元测试）：
    - 词级时间轴归一化（拉丁语按词、CJK 按字）。
    - 4 级优先级断句规则：句末标点 > 长静音停顿 > 显示长度与时长上限 > 合并过短行。
    - 标准 UTF-8 无 BOM SRT 导入/导出。
  - [x] 支持用户在网页端直接编辑源字幕/译文字幕、调整时间轴、改派说话人，并一键导出 `.srt`。

---

### Phase 4：高级 UI 设计系统与 8 步向导式交互体验

> **设计目标**：打造媲美 Apple 原生应用与 Linear/Raycast 级别的高级桌面 Web 工作台，细节精致、动效丝滑、信息层级清晰。

- [x] **4.1 Liquid Glass 设计系统与动效规范 (`web/src/design-system/`)**
  - [x] **视觉语言**：
    - 自适应深色（默认影视工作台氛围）与浅色双主题。
    - **Liquid Glass 毛玻璃卡片**：多层 `backdrop-filter: blur(24px) saturate(180%)` + 1px 半透明高光渐变描边 + 极微弱环境色光晕（根据当前视频封面主色调动态提取，Ambient Glow）。
    - 精致排版：中文使用系统无衬线 + 英文/时间码使用 `tabular-nums` 等宽数字，时间跳动绝不抖动。
  - [x] **动效体系（Motion 弹簧物理）**：
    - 统一物理弹簧预设（`stiffness: 380, damping: 32, mass: 0.8`），杜绝生硬线性动画。
    - 顶部 8 步向导指示器使用 `layoutId` 共享液态滑块过渡；步骤切换支持方向感知的弹性位移 + 透明渐变。
    - 拖拽上传区支持磁吸边框光效与文件悬停粒子反馈；处理页配备平滑插值总进度环（复刻 iOS `SmoothProgress`）与微动效阶段时间线。
  - [x] **多语言界面（i18n）**：复用 iOS 项目的 13 种界面语言文案（含阿拉伯语 RTL 布局适配）。

- [x] **4.2 工程大厅（Home Workspace）**
  - [x] 超大拖拽/点击视频导入区 + 工程卡片网格（展示封面缩略图、时长/分辨率徽标、目标语言标签、当前阶段进度条）。
  - [x] 顶部集成 OPFS 本地空间占用指示器与一键清理工具；支持单工程删除与断点续跑一键进入。

- [x] **4.3 复刻 8 步向导式配置流（Setup Wizard）**
  - [x] **Step 1 原语言**：展示视频信息卡片、自动语种探测结果徽标、19 种源语言选择器。
  - [x] **Step 2 翻译方式**：快速翻译 / LLM 上下文翻译切换、一键规整源字幕语法开关。
  - [x] **Step 3 目标语言**：多语言标签选择器（支持一次选多种目标语言批量出片、自动排除源语言）。
  - [x] **Step 4 配音音色**：每种目标语言独立选择「原声克隆」或「预设音色」；内置波形参考音挑选器、说话人配置（自动/1–4人）与**即时试听**播放器。
  - [x] **Step 5 音频混合**：保留原声音量滑块（0%–100%）+ 保留背景环境音开关（含互斥联动提示）。
  - [x] **Step 6 字幕样式**：双轨开关（源语言上层 / 目标语言贴底）、字号/文字颜色/底色/**毛玻璃胶囊开关**，右侧内置**真实视频帧所见即所得实时预览**。
  - [x] **Step 7 画面风格**：复刻 iOS 全部 9 种滤镜（原画、柔光、晶格、像素、水彩、水粉、日系清透、霓虹、复古胶片）+ 3 种作用范围（整帧 / 仅人物 / 仅背景），支持**长按画面即时对比原画**。
  - [x] **Step 8 复核与启动**：汇总全部配置卡片、浏览器能力与存储空间预检（WebCodecs / WebGPU / OPFS 空间）、一键开始处理。

---

### Phase 5：浏览器端并发编排、变速对齐、混音与零等待实时预览

- [x] **5.1 前端流水线编排器 (`web/src/core/pipeline/orchestrator.ts`)**
  - [x] 按 `transcribed → translated → voiced → aligned → mixed → exported` 顺序驱动执行，支持随时暂停、取消、断点续跑。
  - [x] 针对超长视频字幕自动分片提交 `POST /v1/jobs`，订阅 SSE 事件流，每收到一条 `audio_url` 立即并发下载并写入 OPFS `tts/<lang>/NNNN.opus`。
  - [x] 支持单句失败自动重试（最多 3 次，克隆模式不静默切预设音色）及实测速率驱动的剩余时间（ETA）估算。

- [x] **5.2 浏览器端完整性校验与「变速不变调」时长对齐 (`web/src/core/audio/stretcher.ts`)**
  - [x] 复刻 `AudioIntegrityValidator`：逐句校验文件非空、时长 ≥ 0.05s，缺失/损坏自动请求后端单句补录。
  - [x] 复刻 `AudioRateCalculator`：计算 `target = max(cueDuration, 0.3s)`、`raw = audioDuration / target × 1.03`、上限 `2.0×`、50ms 容差。
  - [x] 在 Worker 中集成 **Signalsmith Stretch (WASM)** 执行高质量离线变速不变调（不变声、无电音感），尾部静音自动裁切，确保绝不叠音串句。

- [x] **5.3 浏览器端多轨离线混音 (`web/src/core/audio/mixer.ts`)**
  - [x] 使用 `OfflineAudioContext`（48kHz）在浏览器端合成最终音轨：
    - 按翻译 SRT 时间戳精确放置各句对齐后的配音（遇轻微重叠自动顺延起点并记录警告）。
    - 按设定音量混入本地原音轨或分离出的 `ambient.opus` 背景音（保留原声时自动去重不叠加环境音）。
    - 加轻量软限幅（Soft Limiter / DynamicsCompressor）防止爆音。
  - [x] 将混好的完整音轨编码为 48kHz AAC/M4A（或 Opus）落盘 OPFS，供预览与导出复用。

- [x] **5.4 零等待在线预览播放器 (`web/src/components/PreviewPlayer.tsx`)**
  - [x] **无需等视频导出即可立刻播放成片效果**：
    - `<video muted>` 直接播放 OPFS 中的本地原视频；
    - `Web Audio API` 精准时钟同步播放混好的目标语言音轨（支持无缝切换不同目标语言轨道与「长按听原声」对比）；
    - 叠加层实时渲染双语毛玻璃字幕与 WebGL2 画面滤镜，拖动进度条毫秒级响应。
  - [x] 支持在预览页直接点选某句字幕微调文案并触发「单句重配」，几秒内局部更新音轨。

---

### Phase 6：浏览器端极速视频融合与本地下载导出

- [x] **6.1 极速无损通道（Fast Mux Path）**
  - [x] 当用户**未开启**字幕烧录与画面滤镜时：
    - 使用 `mediabunny` 在 Worker 中直接拷贝原视频压缩码流（`-c:v copy`，不解码、不重编码）并与本地混好的 AAC 音轨重新封装为 MP4，流式写入 OPFS。
    - 10 分钟 1080p 视频仅需 **1–3 秒**，画质 100% 无损，立即触发浏览器本地下载（支持 File System Access API `showSaveFilePicker` 直接存盘或标准 `<a download>`）。

- [x] **6.2 硬件加速渲染通道（WebCodecs Render Path）**
  - [x] 当用户开启**双语字幕烧录**或**9 种画面风格**时：
    - 在 Worker 中搭建流式流水线：`mediabunny` 解封装 → `VideoDecoder` 硬件解码逐帧 `VideoFrame` → 渲染管线 → `VideoEncoder` 硬件编码 H.264/HEVC → `mediabunny` 流式封装写入 OPFS（严格背压控制 `encodeQueueSize`，确保内存恒定在 ~150MB 以内）。
    - **渲染顺序严格对齐 iOS**：
      1. **画面滤镜（WebGL2 Fragment Shaders）**：实现全部 9 种风格（柔光、晶格、像素、水彩、水粉、日系清透、霓虹、复古胶片）。
      2. **人物/背景范围蒙版**：当范围为 `personOnly` 或 `backgroundOnly` 时，使用 `@mediapipe/tasks-vision`（WebGPU 加速）生成实时平滑人物分割蒙版，在 Shader 中混合原画与滤镜画。
      3. **双语毛玻璃字幕烧录**：在滤镜之后通过 `OffscreenCanvas` 绘制毛玻璃模糊胶囊底板与高清文字（按分辨率自适应排版，字幕始终锐利不被滤镜模糊）。
    - 使用完每一帧立刻调用 `frame.close()`，彻底杜绝显存/内存泄漏。

- [x] **6.3 兼容降级、防休眠与合规标识**
  - [x] 浏览器不支持 WebCodecs 时，自动提示并降级到 `ffmpeg.wasm` 渲染通道。
  - [x] 导出期间调用 **Screen Wake Lock API**（`navigator.wakeLock.request('screen')`）复刻 iOS 防熄屏守卫。
  - [x] 若使用了声音克隆，在输出 MP4 元数据写入 AI 合成标识，并在下载完成页展示清晰的 AI 配音提示与「下载视频 / 下载双语 SRT / 批量打包下载多语言成片」按钮。

---

### Phase 7：性能压测、质量保障与生产部署

- [x] **7.1 自动化测试覆盖**
  - [x] **后端**：`go test -race ./...` 覆盖新增的 `/v1/asr`、`/v1/translate`、`/v1/preset-voices`、SSE 流、Opus 编码、错误边界，以及**垃圾清理专项单测**（模拟上传中途断连、`ffprobe` 失败、任务取消、下载宽限期到期、`voices` 过期、磁盘孤儿文件与崩溃启动自愈，断言 `data/` 目录零残留）。
  - [x] **前端单测（Vitest）**：覆盖 `SentenceSegmenter`、`SRTCodec`、`AudioRateCalculator`、VAD/SNR 参考音评分算法、状态机断点恢复逻辑。
  - [x] **端到端测试（Playwright）**：在 Mock 后端模式下，自动执行「导入测试 MP4 → 抽音 → 识别 → 翻译 → 克隆配音 → 对齐混音 → 无损/烧录导出 MP4 → 校验导出文件音画轨完整」。

- [x] **7.2 性能、内存与零残留基准验证**
  - [x] 压测场景 1：1080p / 10 分钟视频无滤镜换声 → 验证上传体积 < 5MB、本地无损封装耗时 < 5s、峰值内存 < 300MB。
  - [x] 压测场景 2：1080p / 5 分钟视频开启「双语毛玻璃字幕 + 仅背景滤镜」→ 验证 WebCodecs 背压稳定、无 `VideoFrame` 泄漏、无主线程掉帧。
  - [x] 压测场景 3：中途强制刷新浏览器 → 验证 IndexedDB + OPFS 精准从断点续跑，已合成配音句不重复请求后端。
  - [x] 压测场景 4：批量模拟并发上传中途断开连接 + 取消任务 + TTL 到期 → 验证 `data/staging`、`data/asr`、`data/out`、`data/voices` 在巡检后全部归零，磁盘空间 100% 回收。

- [x] **7.3 一键生产部署**
  - [x] 更新 `docker-compose.yml` 与 `deployments/`：
    - `caddy`（或 `nginx`）：自动 HTTPS、HTTP/2、下发 `COOP/COEP` 头、托管 `web/dist` 静态资源、反代 `/v1/*` 到 Go API（SSE 关闭缓冲 `proxy_buffering off`）。
    - `api`：Go 单进程极轻控制面（挂载共享 `vc-data` 卷）。
    - `qwen3-tts-worker` & `asr-worker`：Python GPU 推理容器（按需启停或 `mock` 模式 CPU 运行）。
  - [x] 完善 `README.md` 与 `docs/app-integration.md`，提供一行 `docker compose up` 本地体验模式（Mock AI + 完整真实浏览器端音画处理）。
