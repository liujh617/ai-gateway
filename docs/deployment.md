# Deployment

本文记录 `open-ai-gateway` 的基础部署方式。标准验证环境仍是 WSL `Ubuntu-24.04`。

## 一键安装（Docker Compose）

从 GitHub Release 下载 `open-ai-gateway-deploy_<version>.tar.gz`（版本化部署包同时包含 `docker-compose.yml`、`config.production.example.json`、`.env.example` 和安装脚本）：

```bash
mkdir open-ai-gateway-deploy
tar -xzf open-ai-gateway-deploy_<version>.tar.gz -C open-ai-gateway-deploy
cd open-ai-gateway-deploy
export DEEPSEEK_API_KEY=<your-deepseek-key>
bash scripts/install.sh --port 8080
```

安装脚本会：

1. 检查 `docker` 和 Docker Compose。
2. 在 `./deploy`（可用 `--dir` 指定）生成 `docker-compose.yml`、`config/config.json` 和权限为 `600` 的 `.env`。
3. 若未提供 `GATEWAY_API_KEY`、`GATEWAY_REASONING_KEY`，自动生成强随机值；`DEEPSEEK_API_KEY` 必须通过环境变量传入，或在交互终端中隐藏输入。
4. 启动容器并等待容器健康检查变为 `healthy`，最后探测宿主侧 `/healthz`。
5. 已存在 `.env` 时复用现有配置，不会覆盖已有密钥。

默认拉取 `ghcr.io/liujh617/open-ai-gateway:latest`，默认只绑定 `127.0.0.1:8080`。生产环境应固定版本并置于 TLS 反向代理之后，例如：

```bash
GATEWAY_IMAGE=ghcr.io/liujh617/open-ai-gateway:0.4.0 \
  bash scripts/install.sh --dir /opt/open-ai-gateway --bind 127.0.0.1 --port 8080
```

安装脚本不会打印密钥；客户端 `GATEWAY_API_KEY` 可从 `./deploy/.env` 读取。`config.production.example.json` 默认配置 DeepSeek `codex-deepseek` 模型（`upstream_model=deepseek-chat`），按需修改 `deploy/config/config.json` 后执行 `docker compose up -d` 生效。审计默认写入命名卷 `/data/audit/agent-trace.jsonl`，保留期 48 小时、总容量上限 100 MiB。

> 公网暴露时必须通过反向代理终止 TLS，不要直接把明文 HTTP 端口暴露到公网。非 loopback 绑定若仍使用 `test-gateway-key` 等示例占位网关 key，网关会拒绝启动。

## Binary

构建 Linux 静态二进制：

```bash
make build
```

输出：

```text
bin/open-ai-gateway
```

运行：

```bash
GATEWAY_CONFIG=config.local.json ./bin/open-ai-gateway
```

## Docker

发布工作流会构建并推送 `linux/amd64`、`linux/arm64` 多架构镜像到 `ghcr.io/liujh617/open-ai-gateway`。本地构建与运行时 smoke：

```bash
make docker-build
make docker-smoke IMAGE=open-ai-gateway:local
```

镜像内置 `HEALTHCHECK`，通过 `open-ai-gateway healthcheck` 探测 `/healthz`，不需要镜像内包含 shell 或 curl。

运行默认 fake provider（监听 `0.0.0.0` 时必须覆盖示例网关 key）：

```bash
docker run --rm -p 8080:8080 \
  -e GATEWAY_ADDR=0.0.0.0:8080 \
  -e GATEWAY_API_KEY=<strong-gateway-key> \
  open-ai-gateway:local
```

运行真实 OpenAI-compatible upstream：

```bash
docker run --rm -p 8080:8080 \
  -e GATEWAY_ADDR=0.0.0.0:8080 \
  -e GATEWAY_API_KEY=<strong-gateway-key> \
  -e GATEWAY_CONFIG=/config/config.json \
  -e OPENAI_API_KEY=<your-key> \
  -v "$PWD/config.example.json:/config/config.json:ro" \
  open-ai-gateway:local
```

## Intent Detection Sidecar

`intent_detection` 功能依赖一个独立的 Python sidecar 进程，负责 17 类安全意图分类的 ONNX 推理。sidecar 代码与模型资产在 TinyBERT 工程 `tinybert-security-intent` 中（`src/intent_server.py`），与 gateway 分开部署、互不打包。

### 启动

在 TinyBERT 工程根目录，使用项目 venv 启动（默认监听 `127.0.0.1:8091`）：

```bash
.venv/bin/python src/intent_server.py --port 8091
```

Windows 下：

```powershell
.venv\Scripts\python.exe src\intent_server.py --port 8091
```

可选参数：

- `--host`：监听地址，默认 `127.0.0.1`。
- `--port`：监听端口，默认 `8091`。
- `--checkpoint`：tokenizer 所在 checkpoint 目录，默认 `checkpoints/kd_t1_tc2_seed42`。
- `--export`：ONNX 导出目录（含 `model.onnx`），默认 `exports/kd_t1_tc2_seed42`。
- `--thresholds`：阈值文件路径，默认取 export 目录下的 `thresholds.json`。

sidecar 启动时会加载模型并做一次 warmup 推理自检，任一失败立即以非零码退出，避免带着故障静默对外服务。就绪后输出监听地址与生效的 temperature / global_threshold。

### 服务契约

- `GET /healthz`：返回 `{"status":"ok"}`。
- `POST /classify`：请求体 `{"text":"..."}`，响应体只含 `label_id` / `label` / `confidence` 三个字段。gateway 反序列化使用 `DisallowUnknownFields`，响应多任何字段都会被拒绝，扩字段需要两侧同步。
- 延迟参考：预热后单次推理 4~33ms，gateway 默认 `timeout_ms=300` 足够；模型冷启动（进程首启）约百毫秒级。

### gateway 侧配置

`config.json` 中启用（完整字段见 `config.example.json`）：

```json
{
  "intent_detection": {
    "enabled": true,
    "mode": "audit",
    "provider": "sidecar",
    "endpoint": "http://127.0.0.1:8091/classify",
    "timeout_ms": 300,
    "fail_open": true
  }
}
```

### 生产注意

- sidecar 与 gateway 同机部署时保持 `--host 127.0.0.1`，不要把分类端口暴露到宿主网络之外。
- `fail_open=true` 时 sidecar 不可用会放行请求并计入 `open_ai_gateway_intent_failures_total`；需要 fail-close 则设为 `false`（此时返回 503）。
- 先以 `mode=audit` 观察分类分布，确认 `blocked_labels` 后再切 `enforce`。
- 升级模型或阈值时先起新实例、切换 `endpoint`、再停旧实例；sidecar 无状态，可多实例并存。

## Runtime Endpoints

- `GET /healthz`: health check，不需要鉴权。
- `HEAD /healthz`: health check，无响应体，不需要鉴权。
- `GET /readyz`: readiness check，不需要鉴权。
- `HEAD /readyz`: readiness check，无响应体，不需要鉴权。
- `GET /version`: build/version metadata，不需要鉴权。
- `GET /metrics`: Prometheus text metrics，不需要鉴权。
- `GET /v1/models`: OpenAI-compatible models，需要 Bearer token。
- `POST /v1/chat/completions`: chat completions，需要 Bearer token。
- `POST /v1/embeddings`: embeddings，需要 Bearer token。

## Production Notes

- 不要把真实 API key 写入镜像。
- 优先使用环境变量或 secret manager 注入上游 API key。
- 部署前执行 `GATEWAY_CONFIG=/config/config.json open-ai-gateway check-config`。
- 容器监听地址应设置为 `0.0.0.0:8080`；非 loopback 监听必须配置强随机 `GATEWAY_API_KEY`（或 `api_clients`），禁止使用示例占位 key。
- 生产模板 `config.production.example.json` 要求外部注入 `GATEWAY_API_KEY`、`DEEPSEEK_API_KEY` 和 `GATEWAY_REASONING_KEY`；`.env` 权限必须保持 `600`。
- 容器环境建议使用 `log.format=json`。
- 客户端或反向代理可以传入 `X-Request-Id`；网关会校验后回写该 header，写入 access log，并转发给 OpenAI-compatible 上游。
- OpenAI-compatible 上游请求会带 `User-Agent: open-ai-gateway/<version>`，用于上游日志关联和调用来源识别。
- 所有响应会带 `X-Content-Type-Options: nosniff`。
- 根据业务最大 prompt/input 调整 `max_request_body_bytes`。
- `write_timeout_seconds` 默认保持 `0`，避免误伤长时间 streaming。
- 反向代理或负载均衡器也应配置合理的 streaming timeout。

## Build Metadata

二进制和镜像支持注入版本信息：

```bash
make build VERSION=0.1.0
make docker-build VERSION=0.1.0 IMAGE=open-ai-gateway:0.1.0
```

运行后查看：

```bash
curl -sS http://127.0.0.1:8080/version
```

## Config Check

容器中执行配置自检：

```bash
docker run --rm \
  -e GATEWAY_CONFIG=/config/config.json \
  -e OPENAI_API_KEY=<your-key> \
  -v "$PWD/config.example.json:/config/config.json:ro" \
  open-ai-gateway:local check-config
```

输出中只展示 API key 是否配置，不展示明文值。

配置 schema 位于：

```text
schema/config.schema.json
```
