# OpenAI 兼容契约要点

- 来源：`openai-compatible-proxy-spec.md`、`internal/compat`
- 适用版本：2026-12
- 状态：以 spec 为准，本页只做导航与易错点

## 已实现端点

```text
GET    /v1/models
GET    /v1/models/{model}
POST   /v1/chat/completions        (JSON + SSE)
POST   /v1/completions             (JSON + SSE)
POST   /v1/embeddings
POST   /v1/images/generations
POST   /v1/moderations
POST   /v1/responses               (非流式 + typed SSE, function tools, previous_response_id)
GET    /v1/responses/{id}
DELETE /v1/responses/{id}
GET    /healthz /readyz /version /metrics
```

另有 audio、files、batches、fine-tuning、realtime 等扩展端点，见 spec 与 `internal/routes`。

## 稳定契约

- 错误格式：`error.type` / `error.code` / `error.message` 稳定，内部细节只进日志。
- request id：复用合法 `X-Request-Id`，否则生成。
- 未知字段：chat/completions 与 embeddings 透传未知请求字段（有意设计）。
- 模型不存在返回 404 语义；鉴权失败 401；限流 429 + `Retry-After`。
- `GET /v1/responses/{id}` 仅返回同一 client 保存且未过期的 Response。

## 易错点

| 点 | 说明 |
|---|---|
| Responses 转换 | 由 compat 转成 Chat 请求，复用同一 provider 路径；不可无损表达的能力在转换前返回 400 |
| reasoning replay | 绑定 `{dialect, provider, upstream_model}`，不跨 fallback |
| usage 计量 | 仅用上游上报的 `usage`；流式只有含 usage 的 chunk 才计入 |
| 模型能力 | `capabilities` 决定接口可用性，默认 chat+embeddings |
| 405 与 public 路径 | 由 `internal/routes` 元数据集中维护，不要在 handler 里散落判断 |

## 变更纪律

契约变化必须同步：spec、`architecture/overview.md`、测试、必要时 ADR。仅改代码不改文档视为未完成。
