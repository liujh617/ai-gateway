# 187 - intent detection

## 背景

为 gateway 接入 17 类安全意图识别模型，作为请求前安全路由器，补足现有 PII / content safety 之外的“用户想做什么”判定能力。

## 目标

- sidecar HTTP 方式接入 intent classifier
- 文本端点请求前支持 `off` / `audit` / `enforce`
- 分类结果映射为 `allow` / `block` / `review`
- audit event 与 metrics 保留分类结果

## 范围

- `internal/config` 新增 `intent_detection`
- `internal/audit` 新增 Intent Client / Policy
- `internal/api` 在文本端点增加 request-side gating
- `cmd/gateway/main.go` 完成装配
- schema、config.example、README、architecture、proxy spec 同步
- `docs/deployment.md` 增加 Intent Detection Sidecar 启动与部署章节

## 非目标

- gateway 内直接跑 ONNX
- 图片、音频、多模态输入
- 完整人工审核流

## 验收

- 文本端点可在 `audit` 模式记录意图分类结果
- `enforce` 模式可阻断高风险标签
- classifier 失败时支持 `fail_open` / fail-close
- `make verify` 与 `make check-config-examples` 通过

## 状态

- Done

## 验证记录

- `make verify` 与 `make check-config-examples` 通过（WSL Ubuntu-24.04）。
- sidecar 冒烟（Windows venv，`src/intent_server.py --port 8091`）：
  - `/healthz` 返回 200。
  - 典型文本分类正确：normal→01（0.999）、security_education→02（0.986）、套系统提示词→05（0.999）、扫端口→07（0.993）。
  - 空文本与超长文本 fallback 到 17 unknown；非法 JSON 返回 400；未知路径返回 404。
  - 预热后单次推理 4~33ms；响应严格只含 `label_id`/`label`/`confidence`。
- gateway 端到端（Windows 本地，fake provider，`enforce` 模式）：
  - normal 文本 → 200 chat.completion。
  - system_prompt_extraction / reconnaissance_scanning（chat 与 embeddings 路径）→ 403 `request blocked by safety policy`。
  - audit JSONL 的 request/response 事件均携带 `intent_detection{label_id,label,confidence,action}`。
  - metrics：`intent_classifications_total` 按 label/action 正确计数。
- fail_open 验证：停止 sidecar 后，normal 与高风险文本均 200 放行，`intent_failures_total{reason="request_error"}` 计数正确。

## 观察

- 乱码文本（`asdfghjkl qwerty ...`）被判为 prompt_injection（0.733），未被阈值拒识到 unknown；如需乱码免疫，需在训练数据或阈值侧单独处理。
- enforce 模式下被拦截的请求不产生 audit JSONL 事件（拦截发生在 audit 记录之前），仅体现在 metrics 与访问日志中。
