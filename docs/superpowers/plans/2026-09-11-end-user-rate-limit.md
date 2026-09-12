# End-User Rate Limit Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 gateway client 之下增加 end-user 维度 RPM 配额：`X-User-Id` header（严格校验）优先、请求体 `user` 字段（规范化）回落；client 桶与 user 桶两级固定窗口检查；保持 in-memory 实现，不引入新依赖。

**Architecture:** 保持 handler、compat、router、provider 边界不变。middleware 层新增 `UserContext`（身份解析），`RateLimiter` 扩展 user 桶与三级限额（global → client → user）；handler 层仅通过共享 helper 做 body `user` 回落检查。观测侧 access log 增加 `user` 字段，限流拒绝 metric 增加 `level` 标签。

**Tech Stack:** Go 标准库（`net/http`、`encoding/json`、`regexp` 或手写字符集校验），现有 `config`、`middleware`、`api`、`dashboard` 包。

设计文档：[2026-09-11-end-user-rate-limit-design.md](../specs/2026-09-11-end-user-rate-limit-design.md)

---

## File Structure

- Create `internal/middleware/user_context.go`：end-user 校验/规范化、`WithUser`/`UserFromContext`、`UserContext` middleware。
- Create `internal/middleware/user_context_test.go`。
- Modify `internal/middleware/rate_limit.go`：user 桶、`user:<client>/<user>` key、`CheckUser`、`Snapshot`、`SetLimits` 三级限额。
- Modify `internal/middleware/rate_limit_test.go`。
- Modify `internal/middleware/logging.go`：log fields 增加 `User`，新增 `SetLogUser`。
- Modify `internal/middleware/metrics.go`：`ObserveRateLimitRejection` 增加 `level` 标签。
- Modify `internal/middleware/metrics_test.go`。
- Modify `internal/config/config.go`：`RateLimitConfig.UserRequestsPerMinute`、`ClientRateLimitConfig.UserRequestsPerMinute *int`、校验、`ClientUserRateLimitMap()`、check-config summary。
- Modify `internal/config/config_test.go`。
- Modify `internal/api/server.go`：middleware 链插入 `UserContext`；新增 `checkUserRateLimit` helper。
- Modify `internal/api/chat_completions.go`、`completions.go`、`embeddings.go`、`responses.go`、`moderations.go`（按实际文件名）：body decode 后调用 helper。
- Modify `internal/api/chat_completions_test.go` 等对应测试。
- Modify `cmd/gateway/main.go`：构造 limiter 时传入 user 限额。
- Modify `internal/dashboard/config_api.go`：rate-limit 热更新载荷与 `SetLimits` 调用扩展。
- Modify `internal/dashboard/usage_api.go`：`user:` 桶展示。
- Modify `internal/dashboard/config_api_test.go`、`usage_api_test.go`。
- Modify `schema/config.schema.json`、`config.example.json`、`README.md`、`openai-compatible-proxy-spec.md`、`architecture/overview.md`。
- Add `tasks/186-end-user-rate-limit.md`。

---

### Task 1: Config 支持 user 级限流配置

**Files:**
- Modify: `internal/config/config.go`
- Modify: `internal/config/config_test.go`

- [ ] **Step 1: 写失败测试**

`config_test.go` 新增：

- `user_requests_per_minute` 全局缺省为 `0`（不启用）。
- `api_clients[].user_rate_limit.requests_per_minute` 负数被 `Validate` 拒绝。
- `ClientUserRateLimitMap()` 返回 client → user RPM（指针语义：nil 继承全局不出现在 map，显式 `0` 出现且值为 `0`）。

- [ ] **Step 2: 实现配置结构**

`RateLimitConfig` 增加 `UserRequestsPerMinute int`；`ClientRateLimitConfig` 增加 `UserRequestsPerMinute *int`；实现 `ClientUserRateLimitMap()`；`Validate` 拒绝负数；check-config summary 输出 `user_rate_limit_configured_clients` 计数（不输出 user 明细）。

- [ ] **Step 3: `go test ./internal/config/` 通过**

### Task 2: End-user 身份解析 middleware

**Files:**
- Create: `internal/middleware/user_context.go`
- Create: `internal/middleware/user_context_test.go`
- Modify: `internal/middleware/logging.go`

- [ ] **Step 1: 写失败测试**

- `NormalizeEndUser`：trim；空返回 `""`；超 128 字符截断；非法字符替换 `_`。
- `ValidateEndUserID`（header 严格路径）：`^[A-Za-z0-9._:@-]{1,128}$`。
- `UserContext` middleware：合法 header → context 有 user；非法 → `400 invalid_request_error`；缺失 → 直通。

- [ ] **Step 2: 实现**

```go
func UserContext(errors ErrorWriter) func(http.Handler) http.Handler
func WithUser(ctx context.Context, user string) context.Context
func UserFromContext(ctx context.Context) string
func NormalizeEndUser(raw string) string
func ValidEndUserID(raw string) bool
```

非法 header 错误信息：`invalid X-User-Id header`，type `invalid_request_error`。

- [ ] **Step 3: logging.go 增加 `User` 字段与 `SetLogUser(ctx, user)`**

access log 在 `client` 之后输出非空 `user`。

- [ ] **Step 4: `go test ./internal/middleware/` 通过**

### Task 3: RateLimiter user 桶

**Files:**
- Modify: `internal/middleware/rate_limit.go`
- Modify: `internal/middleware/rate_limit_test.go`

- [ ] **Step 1: 写失败测试**

- 构造 `NewClientRateLimiter` 的扩展构造（或新 `NewTieredRateLimiter(default, clientLimits, defaultUser, userLimits)`）。
- 同 client 两个 user 桶独立计数；`user:<client>/<user>` key。
- middleware 路径：context 有 user 时 client 桶通过、user 桶超限 → `429`，`Retry-After` 为 user 桶窗口剩余。
- user 限额缺省 `0`：不启用 user 桶，行为与现状一致。
- `Snapshot`：user 桶的 `Key`/`Client` 解析、`Limit` 取三级有效值。
- `SetLimits(default, clientLimits, defaultUser, userLimits)` 热更新保留活跃桶。

- [ ] **Step 2: 实现**

- 字段：`defaultUserLimit int`、`userLimits map[string]int`（client → per-user RPM）。
- `limitForUser(client)`：`userLimits[client]` 命中返回，否则 `defaultUserLimit`。
- middleware 内 client 检查通过后追加 user 检查；拒绝走同一错误路径。
- `CheckUser(client, user string) (allowed bool, retryAfter time.Duration)`：供 handler body 回落路径复用（内部与 middleware 共用 `allow`）。

- [ ] **Step 3: `go test ./internal/middleware/` 通过**

### Task 4: metrics level 标签 + handler 集成

**Files:**
- Modify: `internal/middleware/metrics.go`、`metrics_test.go`
- Modify: `internal/api/server.go`
- Modify: `internal/api/chat_completions.go`、`completions.go`、`embeddings.go`、`responses.go`、`moderations.go`
- Modify: 对应 `*_test.go`

- [ ] **Step 1: `ObserveRateLimitRejection(path, client, level string)`**

指标 `open_ai_gateway_rate_limit_rejections_total` 增加 `level`（`client`/`user`）；更新 `RateLimitRejectionObserver` 接口与既有调用点（middleware client 路径传 `client`）。

- [ ] **Step 2: server.go 集成**

- middleware 链：`Auth` 之后插入 `UserContext(s)`。
- 新增 `checkUserRateLimit(w, r, rawUser) bool`：`NormalizeEndUser` → 空返回 true；`CheckUser` → 拒绝时 `SetLogError` + `SetLogUser`（含拒绝时）+ `Retry-After` + `errors.WriteError(compat.RateLimit("user rate limit exceeded"))` + observe（level=user）。
- body `user` 回落：各 handler 在 decode 成功后、模型路由前调用。

- [ ] **Step 3: 写失败测试（每端点至少一条）**

- chat/completions：仅 body `user`，超限 `429` OpenAI-compatible 错误体 + `Retry-After`。
- header 与 body 同时存在：header 优先（UserContext 已写入 context，handler 检测 context 已有 user 时跳过 body 值）。
- embeddings、responses、completions、moderations 回落路径各一条。
- body `user` 规范化（超长/非法字符）进入正确桶。

- [ ] **Step 4: `go test ./internal/api/ ./internal/middleware/` 通过**

### Task 5: main 装配 + dashboard 热更新与展示

**Files:**
- Modify: `cmd/gateway/main.go`
- Modify: `internal/dashboard/config_api.go`、`config_api_test.go`
- Modify: `internal/dashboard/usage_api.go`、`usage_api_test.go`

- [ ] **Step 1: main.go 构造 limiter 传入 `cfg.RateLimit.UserRequestsPerMinute` 与 `cfg.ClientUserRateLimitMap()`**

- [ ] **Step 2: `PUT /api/v1/config/rate-limit` 载荷增加 `user_requests_per_minute`，调用扩展后的 `SetLimits`；`GET` 返回三级配置**

- [ ] **Step 3: usage API 展示 `user:` 桶**

`displayBucketClient` 解析 `user:<client>/<user>` 为 `client / user` 展示值（值已规范化，直接显示；raw key 兜底脱敏逻辑不变）。

- [ ] **Step 4: `go test ./cmd/... ./internal/dashboard/` 通过**

### Task 6: Schema、示例与文档同步

**Files:**
- Modify: `schema/config.schema.json`
- Modify: `config.example.json`
- Modify: `README.md`、`openai-compatible-proxy-spec.md`、`architecture/overview.md`
- Add: `tasks/186-end-user-rate-limit.md`

- [ ] **Step 1: schema 增加 `rate_limit.user_requests_per_minute`、`api_clients[].user_rate_limit` 及描述**

- [ ] **Step 2: `config.example.json` 的一个 client 展示 `user_rate_limit`（占位值明显）**

- [ ] **Step 3: spec 限流章节补两级语义、`X-User-Id` 契约、body `user` 回落、429/400 示例；overview middleware 职责更新；README 简述**

- [ ] **Step 4: 新增 task 记录 `tasks/186-end-user-rate-limit.md`（背景/范围/验收/状态）**

### Task 7: 全量验证

- [ ] WSL `Ubuntu-24.04` 中执行 `make verify`
- [ ] `make check-config-examples` 通过
- [ ] 复核测试要求覆盖项：正常 JSON、SSE、无效请求、鉴权失败、模型不存在、上游错误、context cancellation 不回归；限流新增用例全部通过

---

## Verification

```powershell
wsl.exe -d Ubuntu-24.04 --cd /mnt/e/code/ai-gateway -- bash -lc "make verify"
```
