#!/usr/bin/env bash
# 冒烟脚本：对一个运行中的服务跑完整链路，并打印单条合成耗时 T。
#
#   ./scripts/smoke.sh [BASE_URL] [API_KEY]
#   REF=/path/to/10s.wav ./scripts/smoke.sh          # 用真实录音当参考音频
#
# 不提供 REF 时用 python3 生成一段 10 秒双音正弦 WAV 当占位参考音频：
# 它能通过时长/采样率/静音校验，但不是语音，只用于验证链路与测 T。
# 真实 GPU 冒烟需要人工听 3 个输出音频（见 README「冒烟与容量」）。
set -euo pipefail

BASE_URL=${1:-http://127.0.0.1:8080}
API_KEY=${2:-dev-only-insecure-key-change-me}
OUT_DIR=${OUT_DIR:-./tmp/smoke}
REF=${REF:-}

command -v curl >/dev/null 2>&1 || { echo "需要 curl" >&2; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "需要 python3（JSON 解析与生成参考音频）" >&2; exit 1; }

now() { python3 -c 'import time; print(f"{time.time():.3f}")'; }
# 从 stdin 的 JSON 里取一个顶层字段
jfield() { python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }
# 从 stdin 的 JSON 里取指定状态的 item 序号，空格分隔
jindices() {
  python3 -c 'import json,sys; print(" ".join(str(i["index"]) for i in json.load(sys.stdin)["items"] if i["status"]==sys.argv[1]))' "$1"
}
# 从 stdin 的 JSON 里取某个 item 的 audio_url
jurl() {
  python3 -c 'import json,sys; d=json.load(sys.stdin); print(next(i["audio_url"] for i in d["items"] if i["index"]==int(sys.argv[1])))' "$1"
}

mkdir -p "$OUT_DIR"

if [ -z "$REF" ]; then
  REF="$OUT_DIR/reference.wav"
  python3 - "$REF" <<'PY'
import math, struct, sys, wave

path = sys.argv[1]
rate, seconds = 24000, 10
with wave.open(path, "wb") as out:
    out.setnchannels(1)
    out.setsampwidth(2)
    out.setframerate(rate)
    frames = bytearray()
    for i in range(rate * seconds):
        value = 0.3 * math.sin(2 * math.pi * 220 * i / rate) \
              + 0.15 * math.sin(2 * math.pi * 440 * i / rate)
        frames += struct.pack("<h", int(value * 32767))
    out.writeframes(bytes(frames))
PY
  echo "生成占位参考音频: ${REF}（真实冒烟请用 REF=你的录音.wav 覆盖）"
fi

echo "==> 1/4 上传参考音频"
voice_json=$(curl -sS -X POST "$BASE_URL/v1/voices" \
  -H "X-Api-Key: $API_KEY" \
  -F "file=@$REF" \
  -F "name=smoke" \
  -F "transcript=这是一段用于验证链路的参考音频。")
voice_id=$(printf '%s' "$voice_json" | jfield voice_id)
echo "    voice_id=$voice_id"

echo "==> 2/4 提交 3 条中文文本"
submit_at=$(now)
job_json=$(curl -sS -X POST "$BASE_URL/v1/jobs" \
  -H "X-Api-Key: $API_KEY" -H "Content-Type: application/json" \
  -d "{\"voice_id\":\"$voice_id\",\"texts\":[\"欢迎使用语音克隆服务。\",\"这是第二段测试文本。\",\"这是第三段测试文本。\"]}")
job_id=$(printf '%s' "$job_json" | jfield job_id)
total=$(printf '%s' "$job_json" | jfield total)
echo "    job_id=$job_id total=$total"

echo "==> 3/4 轮询"
declare -a seen=()
last_at=$submit_at
deadline=$(( $(date +%s) + 300 ))
while :; do
  job=$(curl -sS -H "X-Api-Key: $API_KEY" "$BASE_URL/v1/jobs/$job_id")
  status=$(printf '%s' "$job" | jfield status)
  for idx in $(printf '%s' "$job" | jindices succeeded); do
    case " ${seen[*]-} " in
      *" $idx "*) continue ;;
    esac
    seen+=("$idx")
    last_at=$(now)
    python3 -c "print(f'    item $idx 完成，累计 {${last_at} - $submit_at:.2f}s')"
  done
  case "$status" in
    succeeded|partial|failed|expired) break ;;
  esac
  if [ "$(date +%s)" -gt "$deadline" ]; then
    echo "轮询超时（300s），最后状态 $status" >&2
    exit 1
  fi
  sleep 0.5
done
echo "    job 状态=$status"

echo "==> 4/4 下载并校验 WAV 头"
downloaded=0
for idx in $(printf '%s' "$job" | jindices succeeded); do
  url=$(printf '%s' "$job" | jurl "$idx")
  file="$OUT_DIR/$job_id-$idx.wav"
  curl -sS -H "X-Api-Key: $API_KEY" "$BASE_URL$url" -o "$file"
  header=$(head -c 4 "$file")
  size=$(wc -c < "$file" | tr -d ' ')
  if [ "$header" != "RIFF" ] || [ "$size" -lt 44 ]; then
    echo "    item $idx 不是合法 WAV（header=$header size=${size}）" >&2
    exit 1
  fi
  downloaded=$((downloaded + 1))
  echo "    item $idx -> $file ($size bytes)"
done

if [ "$downloaded" -eq 0 ]; then
  echo "没有成功项，job 状态 $status" >&2
  exit 1
fi

python3 -c "print(f'\n单条平均耗时 T ≈ {($last_at - $submit_at) / $downloaded:.2f}s（$downloaded 条，job 状态 ${status}）')"
echo "结果目录: $OUT_DIR"
