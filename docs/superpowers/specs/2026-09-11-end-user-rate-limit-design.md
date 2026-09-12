# End-User Rate Limit Design（企业多用户共享 client 的按用户限流）

## 背景

当前限流粒度是 gateway client（API key，`api_clients[].rate_limit`）。企业场景中常见形态是：一个企业应用持有**一个** client key，key 后面有大量最终用户（end user）共用同一批模型。此时 client 级限流无法防止单个用户打满整个 client 的配额，也无法按用户公平分配流量。

## 目标

- 在 client 之下增加 end-user 维度的 RPM 配额，形成「全局默认 → client 覆盖 → user 子配额」层级。
- 一个请求同时受 client 桶和 user 桶约束，任一超限即返回 OpenAI-compatible `429 rate_limit_error`。
- user 身份解析同时支持 `X-User-Id` header（优先）与请求体 `user` 字段（回落）。
- 配额状态延续现有 in-memory 固定窗口实现，不引入外部依赖。

## 非目标

- 分布式限流存储（Redis 等）。
- token 数、成本（USD）维度的配额。
- per-user 模型权限（沿用 client 级 `models` 白名单）。
- metrics 按 user 打标签（基数不可控，user 维度只进入限流桶 snapshot 与 access log）。
- end-user 级鉴权（user 只是标签，不是凭证）。
- user 维度的 key 热加载管理界面（限流配置沿用现有 dashboard 热更新通道）。

## 信任模型与安全边界

- 持有 client key 的下游应用对 `X-User-Id` / `user` 字段的真实性负责；网关不做 end-user 鉴权。
- user 值会进入限流桶 key、access log 与 dashboard 展示，必须规范化：trim、最长 128 字符、限定字符集，防止日志注入与无界基数。
- 日志与 metrics 不输出 gateway API key 明文（现有约束继续成立）。

## 用户身份解析

优先级：

1. **`X-User-Id` header**（middleware 阶段可得，对所有非公开路由生效）。
2. **请求体 `user` 字段**（handler 解析 body 后可得，仅覆盖带 `user` 字段的 JSON 端点：chat/completions、completions、embeddings、responses、moderations）。
3. 两者都缺失时，请求不参与 user 级限流，仅受 client 级约束。

### 校验与规范化

- `X-User-Id` 是网关私有契约，采用严格校验：`^[A-Za-z0-9._:@-]{1,128}$`；非法返回 `400 invalid_request_error`，避免静默忽略造成排障困难。
- body `user` 是 OpenAI 协议的自由字符串字段，采用规范化而非拒绝：trim 后截断到 128 字符，非法字符替换为 `_`。

规范化逻辑统一放在 `internal/middleware`（如 `NormalizeEndUser`），header 与 body 路径共用，保证两条路径产生相同的限流 key。

## 配置模型

```json
{
  "rate_limit": {
    "requests_per_minute": 120,
    "user_requests_per_minute": 10
  },
  "api_clients": [
    {
      "name": "enterprise-app",
      "api_key": "app-gateway-key",
      "rate_limit": { "requests_per_minute": 1000 },
      "user_rate_limit": { "requests_per_minute": 20 }
    }
  ]
}
```

语义（与现有 client 覆盖机制对齐）：

| 配置 | 含义 |
|---|---|
| `rate_limit.user_requests_per_minute` | 全局默认的每用户 RPM；缺省 `0` 表示默认不启用 user 级限流 |
| `api_clients[].user_rate_limit.requests_per_minute` | 覆盖该 client 下每个用户的 RPM；缺省继承全局默认；显式 `0` 关闭该 client 的 user 级限流 |

约束：

- 负数配置被校验拒绝。
- 不强制 `user RPM <= client RPM`（两者计数主体不同，超过只是无实际约束力，文档建议配置时 user ≤ client）。
- 公开路由（`/healthz`、`/readyz`、`/version`、`/metrics`）不参与任何限流（现状不变）。

## 限流算法与两级检查

- 算法不变：in-memory 固定 1 分钟窗口，`bucket{start, count}`。
- 桶 key 扩展：
  - client 桶：`client:<name>`（现状）。
  - user 桶：`user:<client>/<user>`。
- 检查顺序：client 桶 → user 桶，任一拒绝即 `429`；`Retry-After` 取被违反桶的窗口剩余秒数（向上取整，至少 1）。
- 固定窗口语义下，client 桶先计数后 user 桶拒绝的请求仍消耗 client 配额（与现有「先 allow 后执行」一致，不做回滚）。

## 执行路径

### Middleware 路径（`X-User-Id` 存在时）

middleware 链在 Auth 与 RateLimit 之间新增 `UserContext`：

```
RequestID → Logging → Metrics → Auth → UserContext → RateLimit → handler
```

- `UserContext`：解析并严格校验 `X-User-Id`，合法则 `WithUser(ctx, user)`，非法返回 `400`。
- `RateLimiter.Middleware`：client 检查后，若 context 有 user 且该 client 启用 user 配额，则检查 user 桶。

### Handler 路径（仅 body `user` 字段时）

- handler 在成功 decode 请求体后调用共享 helper（如 `s.checkUserRateLimit(w, r, req.User)`）：
  - 规范化 `user`，空则跳过。
  - 从 context 取 client，检查 user 桶。
  - 拒绝时写 `429 rate_limit_error` + `Retry-After`，行为与 middleware 拒绝完全一致（同一错误构造、同一 metrics）。

## 观测

- access log 新增 `user` 字段（规范化后的值；缺失时省略），复用现有 `SetLogClient` 式的 context 注入机制（`SetLogUser`）。
- 限流拒绝 metric `open_ai_gateway_rate_limit_rejections_total` 新增 `level` 标签（`client` / `user`，基数 2），保留 `path`、`client` 标签，不加 user 标签。
- dashboard usage API 的 `RateLimitUsage.buckets` 天然展示 user 桶；展示层将 `user:<client>/<user>` key 解析为可读形式，client/user 名直接显示（均已规范化），raw key 仍按现有逻辑脱敏。

## 热更新

- `RateLimiter.SetLimits` 扩展为同时接收 default/client/user 三级限制，保留活跃桶。
- dashboard `PUT /api/v1/config/rate-limit` 载荷扩展 `user_requests_per_minute`，复用现有热更新通道。

## 错误契约

- user 级超限与 client 级一致：OpenAI-compatible `429 rate_limit_error`，message 指明 `user rate limit exceeded`，响应含 `Retry-After`。
- 非法 `X-User-Id`：`400 invalid_request_error`。
- 以上需同步进 `openai-compatible-proxy-spec.md` 限流章节。

## 文档与 Schema 同步

- `schema/config.schema.json`：`rate_limit.user_requests_per_minute`、`api_clients[].user_rate_limit` 描述。
- `openai-compatible-proxy-spec.md`：`X-User-Id` 契约、body `user` 回落、两级限流语义、错误示例。
- `architecture/overview.md`：middleware 职责新增 UserContext 与 user 级限流。
- `README.md`、`config.example.json`：示例展示。
- `check-config` summary：输出 user rate limit 配置计数（不输出 user 明细）。
- 新增 `tasks/186-end-user-rate-limit.md` 任务记录。

## 测试清单

Middleware 层：

- `X-User-Id` 合法时 user 桶独立计数，超限返回 `429` + `Retry-After`。
- 同 client 不同 user 的桶相互隔离。
- 非法 `X-User-Id` 返回 `400`。
- 无 user 时行为与现状完全一致（client 级）。
- user 配额 `0`（显式或全局缺省）不启用 user 桶。
- client 与 user 两级同时配置时，先触发者生效。

Handler 层（chat/completions、embeddings、responses 各至少一条）：

- body `user` 回落路径：超限 `429`，错误体 OpenAI-compatible。
- header 与 body 同时存在时 header 优先。
- body `user` 规范化：超长截断、非法字符替换。

配置层：

- 负数 user RPM 被拒绝；schema 校验示例通过。
- `SetLimits` 热更新后 user 桶语义正确。

回归：

- 现有限流、鉴权、metrics、dashboard usage 测试不回归。

## 备选方案与取舍

- **仅 body `user`**：与 OpenAI 协议最贴合，但 middleware 拿不到 body，所有端点都要 handler 插桩且无法覆盖无 `user` 字段的端点 → 采用双来源。
- **token/成本配额**：企业常见诉求，但需要响应后记账与预检估算，复杂度显著上升 → 本期仅 RPM，`QuotaStore` 风格的桶结构为后续维度扩展留口。
- **Redis 分布式**：多副本全局一致，但违反当前标准库优先与单实例定位 → 保持进程内。
