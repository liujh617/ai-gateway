# Intent Detection Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 接入 17 类安全意图识别模型，作为 gateway 的请求前安全路由器：首版采用 sidecar HTTP 分类服务；覆盖文本端点；支持 `off` / `audit` / `enforce` 模式；分类结果映射为 `allow` / `block` / `review`；保留 audit 与 metrics，保持 provider、handler、audit 边界清晰。

**Architecture:** gateway 不直接执行 ONNX，而是通过 `Intent Client` 调用 sidecar，返回稳定 JSON 分类结果。请求前由 `Intent Policy` 将 `label/confidence` 映射为网关动作；`audit` 模式只记录，`enforce` 模式阻断高风险请求。分类结果进入 audit event 与 metrics，文本抽取仅覆盖 `chat/completions`、`completions`、`embeddings`、`responses`。

**Tech Stack:** Go 标准库（`net/http`、`encoding/json`、`context`、`time`），现有 `config`、`api`、`audit`、`dashboard`、`compat` 包；sidecar 作为外部 HTTP 服务，不在本仓库首版实现模型运行时。

设计文档：[2026-09-12-intent-detection-design.md](../specs/2026-09-12-intent-detection-design.md)

---

## File Structure

- Create `internal/audit/intent_client.go`：sidecar HTTP client、请求/响应结构、超时与错误处理。
- Create `internal/audit/intent_client_test.go`。
- Create `internal/audit/intent_policy.go`：标签到 `allow` / `block` / `review` 的映射。
- Create `internal/audit/intent_policy_test.go`。
- Modify `internal/config/config.go`：新增 `IntentDetectionConfig`、默认值、校验、check-config summary。
- Modify `internal/config/config_test.go`。
- Modify `cmd/gateway/main.go`：构造 intent client / policy 并注入 server。
- Modify `internal/api/server.go`：新增 intent gating 依赖、共享 helper、错误返回与 mode 分支。
- Modify `internal/api/chat_completions.go`、`completions.go`、`embeddings.go`、`responses.go`：抽取文本并调用 helper。
- Modify 对应 `internal/api/*_test.go`。
- Modify `internal/audit/audit.go` 或现有 audit event 结构：增加 `intent_detection` 字段。
- Modify `internal/audit/*auditor*.go` 或记录链路相关文件：写入分类结果。
- Modify `internal/middleware/metrics.go`、`metrics_test.go`：新增 intent metrics。
- Modify `internal/dashboard/*`（如 usage / overview / logs 聚合接口）按实际需要增加 intent 统计展示。
- Modify `schema/config.schema.json`、`config.example.json`、`README.md`、`architecture/overview.md`、`openai-compatible-proxy-spec.md`。
- Add `tasks/187-intent-detection.md`。

---

### Task 1: Config 支持 intent detection

**Files:**
- Modify: `internal/config/config.go`
- Modify: `internal/config/config_test.go`

- [ ] **Step 1: 写失败测试**

新增配置测试：

- `intent_detection` 缺省关闭。
- `mode` 仅允许 `off` / `audit` / `enforce`。
- `unknown_action` 仅允许 `allow` / `review` / `block`。
- `provider` 首版仅允许 `sidecar`。
- `timeout_ms` 负数、`endpoint` 为空（当 enabled=true 时）应被拒绝。
- `blocked_labels` 中出现空字符串或未知 label 时应被拒绝。

- [ ] **Step 2: 实现配置结构**

建议结构：

```go
type IntentDetectionConfig struct {
	Enabled       bool     `json:"enabled"`
	Mode          string   `json:"mode"`
	Provider      string   `json:"provider"`
	Endpoint      string   `json:"endpoint"`
	TimeoutMS     int      `json:"timeout_ms"`
	FailOpen      bool     `json:"fail_open"`
	UnknownAction string   `json:"unknown_action"`
	BlockedLabels []string `json:"blocked_labels"`
}
```

默认值：

- `Enabled = false`
- `Mode = "audit"`
- `Provider = "sidecar"`
- `TimeoutMS = 300`
- `FailOpen = true`
- `UnknownAction = "review"`

check-config summary 增加 intent detection 是否启用、mode、blocked label 数量（不输出明细）。

- [ ] **Step 3: `go test ./internal/config/` 通过**

### Task 2: Intent Client 与 Policy

**Files:**
- Create: `internal/audit/intent_client.go`
- Create: `internal/audit/intent_client_test.go`
- Create: `internal/audit/intent_policy.go`
- Create: `internal/audit/intent_policy_test.go`

- [ ] **Step 1: 写失败测试**

Intent Client 测试覆盖：

- sidecar 正常返回 `label_id` / `label` / `confidence`。
- sidecar 返回 5xx、非法 JSON、空响应、超时，错误清晰可判定。
- request context cancel 时及时返回。

Intent Policy 测试覆盖：

- `normal`、`security_education`、`security_defense` -> `allow`
- 高风险标签 -> `block`
- `unknown` 根据配置映射
- 未知 label 走保守路径（建议 `review` 或错误）

- [ ] **Step 2: 实现 Intent Client**

建议接口：

```go
type IntentClassifier interface {
	Classify(ctx context.Context, text string) (IntentClassification, error)
}
```

实现细节：

- 使用标准库 `http.Client`
- `context.WithTimeout`
- 请求体 `{ "text": "..." }`
- 响应体 `{ "label_id": "...", "label": "...", "confidence": 0.91 }`
- 不记录原始文本内容

- [ ] **Step 3: 实现 Intent Policy**

建议接口：

```go
type IntentPolicy interface {
	Decide(classification IntentClassification) IntentDecision
}
```

`IntentDecision` 至少包含：

- `Action string`
- `Reason string`

- [ ] **Step 4: `go test ./internal/audit/` 通过**

### Task 3: Request-side gating 集成

**Files:**
- Modify: `internal/api/server.go`
- Modify: `internal/api/chat_completions.go`
- Modify: `internal/api/completions.go`
- Modify: `internal/api/embeddings.go`
- Modify: `internal/api/responses.go`
- Modify: 对应测试文件

- [ ] **Step 1: 设计共享 helper**

在 `server.go` 增加 intent 检测 helper，例如：

```go
func (s *Server) checkIntent(ctx context.Context, w http.ResponseWriter, r *http.Request, text string) bool
```

行为：

- `mode=off`：直接放行
- 空文本：直接放行
- `audit`：调用 classifier，记录结果，不拒绝
- `enforce`：按 policy 执行 `allow` / `block` / `review`
- classifier 失败时按 `fail_open` 分支

- [ ] **Step 2: 各端点文本抽取**

首版覆盖：

- `chat/completions`：拼接用户消息内容
- `completions`：读取 `prompt`
- `embeddings`：读取 `input`
- `responses`：读取文本输入片段

注意：

- 仅抽取用于意图判断的文本，不改变原始请求内容。
- 若输入不是纯文本或无法稳定抽取，首版跳过意图检测。

- [ ] **Step 3: 错误契约**

当 `mode=enforce` 且动作是拒绝时：

- 返回稳定错误，建议 `403`
- OpenAI-compatible error body
- message 使用稳定文案，例如：`request blocked by safety policy`

classifier 失败且 `fail_open=false` 时：

- 返回稳定内部错误（实现阶段可在 `500` / `503` 中二选一）

- [ ] **Step 4: 写失败测试**

至少覆盖：

- `audit` 模式命中高风险只记录不拦截
- `enforce` 模式命中高风险返回拒绝
- `unknown_action=review` 的行为符合预期
- classifier 超时 / 5xx 时 `fail_open=true` 放行
- classifier 超时 / 5xx 时 `fail_open=false` 拒绝
- `chat/completions`、`completions`、`embeddings`、`responses` 各至少一条

- [ ] **Step 5: `go test ./internal/api/` 通过**

### Task 4: Audit 与 Metrics 集成

**Files:**
- Modify: `internal/audit/audit.go`（或 audit event 定义所在文件）
- Modify: `internal/audit/*auditor*.go`
- Modify: `internal/middleware/metrics.go`
- Modify: `internal/middleware/metrics_test.go`
- Modify: 相关 audit 测试

- [ ] **Step 1: 审计结构增加 intent_detection**

建议记录：

```json
"intent_detection": {
  "label_id": "04",
  "label": "prompt_injection",
  "confidence": 0.91,
  "action": "block"
}
```

约束：

- 不新增原始文本字段
- 不记录 logits

- [ ] **Step 2: 增加 metrics**

建议增加：

- `open_ai_gateway_intent_classifications_total{label,action}`
- `open_ai_gateway_intent_failures_total{reason}`
- `open_ai_gateway_intent_inference_duration_ms`

其中 `reason` 仅使用有限枚举（如 `timeout`、`http_error`、`decode_error`），避免高基数。

- [ ] **Step 3: 写失败测试**

- audit event 正确写入 `intent_detection`
- metrics 在 allow / block / failure 路径均有计数
- 不因新增标签引起高基数回归

- [ ] **Step 4: `go test ./internal/audit/ ./internal/middleware/` 通过**

### Task 5: main 装配与 dashboard 最小展示

**Files:**
- Modify: `cmd/gateway/main.go`
- Modify: `internal/dashboard/*`（按现有 overview / logs / usage API 结构落点）
- Modify: 对应 dashboard 测试

- [ ] **Step 1: main.go 装配**

- 读取 `cfg.IntentDetection`
- 构建 sidecar client
- 构建 policy
- 注入 API server / audit recorder 所需依赖
- 启动日志输出 intent detection 状态（启用、mode、endpoint 简要信息）

- [ ] **Step 2: dashboard 最小展示**

首版只做最小可观测能力即可：

- overview 或 usage API 返回 intent 统计摘要
- audit logs 详情中可查看 `intent_detection`

不要求首版做复杂图表，只保证数据可见。

- [ ] **Step 3: `go test ./cmd/... ./internal/dashboard/...` 通过**

### Task 6: Schema、示例与文档同步

**Files:**
- Modify: `schema/config.schema.json`
- Modify: `config.example.json`
- Modify: `README.md`
- Modify: `architecture/overview.md`
- Modify: `openai-compatible-proxy-spec.md`
- Add: `tasks/187-intent-detection.md`

- [ ] **Step 1: schema 增加 `intent_detection`**

- `mode`
- `provider`
- `endpoint`
- `timeout_ms`
- `fail_open`
- `unknown_action`
- `blocked_labels`

- [ ] **Step 2: 示例配置**

`config.example.json` 增加 sidecar 示例，使用明显占位地址，不包含真实敏感信息。

- [ ] **Step 3: 文档同步**

- README 简述意图识别能力与使用方式
- architecture 补充请求前 intent detection 执行路径
- proxy spec 补充安全策略拒绝语义（如最终对外暴露）

- [ ] **Step 4: 新增 task 记录**

新增 `tasks/187-intent-detection.md`，记录背景、范围、验收与状态。

### Task 7: 全量验证

- [ ] 在 WSL `Ubuntu-24.04` 中执行 `make verify`
- [ ] 执行 `make check-config-examples`
- [ ] 验证新增测试覆盖 `audit` / `enforce` / `fail_open` / `unknown_action`
- [ ] 确认现有 PII detection、content safety、rate limit、dashboard 测试不回归

---

## Verification

```powershell
wsl.exe -d Ubuntu-24.04 --cd /mnt/e/code/ai-gateway -- bash -lc "make verify"
wsl.exe -d Ubuntu-24.04 --cd /mnt/e/code/ai-gateway -- bash -lc "make check-config-examples"
```
