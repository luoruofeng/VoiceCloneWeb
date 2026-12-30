# VoiceClone Studio — Web Frontend

基于 **React 19 + TypeScript 5 (strict) + Vite 6 + Tailwind CSS v4** 的浏览器端视频语音转换工作台。

## 核心技术与模块

- **存储与断点续跑 (`src/core/storage/`)**
  - `opfs.ts` + `opfs.worker.ts`：基于 OPFS Dedicated Worker (`FileSystemSyncAccessHandle`) 流式读写本地视频、音轨与配音片段，支持 3× 存储空间预检。
  - `db.ts`：基于 Dexie.js (IndexedDB) 的工程清单与阶段状态机（`imported → configured → transcribed → translated → voiced → aligned → mixed → exported`）。
- **浏览器端媒体引擎 (`src/core/media/`, `src/core/audio/`, `src/core/subtitles/`)**
  - `probe.ts` & `audioExtractor.ts`：本地视频探针、WebP 封面与主色调提取、48kHz 本地音轨与 16kHz 上传音轨抽离。
  - `referencePicker.ts`：能量 VAD、自适应噪声底、SNR 评分与削波检测，自动推荐 Top-3 干净参考人声片段。
  - `wordTimeline.ts`、`sentenceSegmenter.ts`、`srtCodec.ts`：词级时间轴归一化、4 级优先级智能断句与无 BOM SRT 编解码。
  - `stretcher.ts` & `mixer.ts`：音频完整性校验、WSOLA 变速不变调对齐（≤2.0×）、48kHz 离线多轨混音与软限幅防爆音。
  - `webglFilters.ts` & `exporter.ts`：9 种 WebGL2 滤镜着色器、双语毛玻璃字幕绘制、无损直拷（Fast Mux）与 WebCodecs 硬件加速导出 + Screen Wake Lock。
- **Liquid Glass UI (`src/design-system/`, `src/components/`)**
  - `HomeWorkspace.tsx`：工程大厅、磁吸拖拽上传、OPFS 空间占用与一键清理。
  - `SetupWizard.tsx`：8 步向导式配置、波形裁剪试听器、所见即所得字幕与 9 种滤镜实时预览。
  - `ProcessingView.tsx` & `PreviewPlayer.tsx`：平滑进度环、SSE 流式编排、零等待多语种同步预览与单句重配。
  - `i18n.ts`：内置 13 种界面语言（含阿拉伯语 RTL 布局自动切换）。

## 开发命令

```bash
npm install          # 安装依赖
npm run gen:api      # 从 ../docs/openapi.yaml 生成 src/api/schema.d.ts
npm run dev          # 启动开发服务器（http://localhost:5173，含 COOP/COEP 头）
npm run test         # 运行 Vitest 单元测试
npm run build        # TypeScript 严格检查 + Vite 生产打包
npm run lint         # Biome 代码检查
npm run test:e2e     # Playwright 端到端测试
```
