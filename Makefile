SHELL := /bin/bash
GO ?= go
BIN := bin/voice-clone
DATA_DIR ?= ./data
BASE_URL ?= http://127.0.0.1:8080
API_KEY ?= dev-only-insecure-key-change-me
COMPOSE ?= docker compose

.PHONY: help run build test test-race test-all e2e smoke worker-check vet fmt fmt-check cover clean reset-data py-test weights weights-check docker up up-cpu down logs web-dev web-build web-test gen-api-client

help:
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

run: ## 启动服务（默认 mock 推理，无需 GPU）
	$(GO) run ./cmd/server

build: ## 编译单二进制到 bin/
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -o $(BIN) ./cmd/server

test: ## 运行全部测试
	$(GO) test ./...

test-race: ## 竞态检测
	$(GO) test -race ./...

e2e: ## 端到端链路（上传 → 提交 → 轮询 → 下载 → 清理）
	$(GO) test -v ./internal/e2e/...

smoke: ## 对运行中的服务跑一次真实 HTTP 冒烟并打印单条耗时 T
	./scripts/smoke.sh $(BASE_URL) $(API_KEY)

worker-check: ## 对运行中的 Python worker 验证 Go↔worker 的 gRPC 契约
	VC_TEST_WORKER_ADDR=$${WORKER_ADDR:-127.0.0.1:50051} $(GO) test -run TestWorkerContractAgainstRunningWorker -v ./internal/tts/

vet: ## 静态检查
	$(GO) vet ./...

fmt: ## 格式化
	@files="$$(find . -name '*.go' -not -path './.git/*')"; \
	if [ -n "$$files" ]; then gofmt -w $$files; fi

fmt-check: ## 检查格式
	@test -z "$$(gofmt -l .)" || (echo "需要 gofmt: $$(gofmt -l .)"; exit 1)

cover: ## 覆盖率报告
	$(GO) test -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out | tail -1

clean: ## 清理构建产物
	rm -rf bin coverage.out

reset-data: ## 清空本地数据（SQLite + 音频）
	rm -rf $(DATA_DIR)
	@echo "清空 $(DATA_DIR)"

py-test: ## Python worker 单元测试（无需 GPU）
	cd model_workers && python3 -m unittest discover -s tests -t . -v

weights: ## 从 ModelScope 下载真实模型权重到 ./weights（约 2.5 GB，可断点续传并校验 SHA256）
	python3 scripts/download_weights.py

weights-check: ## 只校验 ./weights 是否齐全，不联网下载
	python3 scripts/download_weights.py --check

docker: ## 构建镜像
	docker build -f deployments/Dockerfile -t voice-clone:dev .

up: ## docker compose 启动（GPU + 真实模型）
	$(COMPOSE) up -d --build

up-cpu: ## 无 GPU 启动（worker 用 mock 推理）
	$(COMPOSE) -f docker-compose.yml -f docker-compose.cpu.yml up -d --build

down: ## 停止并移除容器（保留数据卷）
	$(COMPOSE) down

logs: ## 跟踪容器日志
	$(COMPOSE) logs -f

web-dev: ## 启动前端开发服务器 (Vite + COOP/COEP)
	cd web && npm run dev

web-build: ## 构建前端生产静态包到 web/dist
	cd web && npm run build

web-test: ## 运行前端单元测试 (Vitest)
	cd web && npm test

gen-api-client: ## 从 docs/openapi.yaml 生成前端强类型 API 客户端
	cd web && npm run gen:api

test-all: ## 运行 Go + Python + 前端全量测试
	$(GO) test -race ./...
	cd model_workers && python3 -m unittest discover -s tests -t . -v
	cd web && npm test
