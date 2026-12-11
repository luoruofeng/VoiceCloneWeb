# Qwen3-TTS worker image. Weights never enter the image: they are mounted as a
# volume and their digest is verified at startup.
FROM nvidia/cuda:12.4.1-cudnn-runtime-ubuntu22.04

# Ubuntu 22.04 ships Python 3.10; pip installs the exact versions pinned in
# requirements-*.txt, so the interpreter and every wheel are reproducible.
ENV DEBIAN_FRONTEND=noninteractive \
    PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    WORKER_ENGINE=qwen3tts \
    WORKER_LISTEN_ADDR=0.0.0.0:50051

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        python3 python3-pip python3-venv ffmpeg ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY requirements-common.txt requirements-qwen3.txt ./
RUN pip3 install --no-cache-dir --upgrade pip \
    && pip3 install --no-cache-dir -r requirements-common.txt -r requirements-qwen3.txt

COPY . .
RUN chmod +x entrypoint.sh

# Pin the checkpoint this image is allowed to serve. The digest covers every
# file in the mounted weight directory (see common/weights.py); the worker
# refuses to start when it does not match. Pass an empty digest only for mock
# mode builds.
ARG WORKER_WEIGHTS_SHA256=""
ARG WORKER_MODEL_VERSION=Qwen3-TTS-12Hz-0.6B-Base
ENV WORKER_WEIGHTS_SHA256=${WORKER_WEIGHTS_SHA256} \
    WORKER_MODEL_VERSION=${WORKER_MODEL_VERSION} \
    WORKER_MODEL_PATH=/weights

EXPOSE 50051
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s --retries=3 \
    CMD python3 -m common.healthcheck || exit 1

ENTRYPOINT ["./entrypoint.sh"]
