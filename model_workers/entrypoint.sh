#!/bin/sh
# Select the worker module from WORKER_MODULE. Using exec keeps SIGTERM flowing
# to Python so the gRPC server can drain gracefully.
set -eu

case "${WORKER_MODULE:-}" in
  ""|qwen3|qwen3tts)
    MODULE="qwen3_tts_worker.server"
    ;;
  *.*)
    MODULE="${WORKER_MODULE}"
    ;;
  *)
    echo "unknown WORKER_MODULE: ${WORKER_MODULE}" >&2
    exit 2
    ;;
esac

exec python -u -m "${MODULE}"
