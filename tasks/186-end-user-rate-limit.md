# Task 186 - End-user rate limit

## 背景

企业场景下一个应用往往只持有单个 gateway client key，但 key 背后有大量最终用户。现有 `rate_limit.requests_per_minute` 与 `api_clients[].rate_limit.requests_per_minute` 只能按 client 归因，无法把配额粒度下沉到单个 end-user，导致单用户突发流量会消耗整个 client 的配额。

## 目标

- 在 client 层之下新增 end-user 层固定窗口（1 分钟）RPM 配额，形成 global → client → user 三级限额。
- end-user 身份优先级：`X-User-Id` 请求头（严格校验 `^[A-Za-z0-9._:@-]{1,128}$`，非法返回 `400 invalid_request_error`）；缺失时回落到请求体 `user` 字段（trim、非法字符替换 `_`、截断 128 字符）。
- 新增 `rate_limit.user_requests_per_minute` 全局默认（`0` 默认关闭）与 `api_clients[].user_rate_limit.requests_per_minute` per-client 覆盖（显式 `0` 关闭该 client 的 user 级限流）。
- 保持 in-memory 实现与 Go 标准库优先，不引入新依赖。
- 观测侧：access log 增加 `user` 字段；`open_ai_gateway_rate_limit_rejections_total` 增加 `level`（`client`/`user`）标签。
- 配置自检、JSON Schema、示例配置与文档同步更新。

## 范围

- 新增 `internal/middleware/user_context.go`：`UserContext` middleware、`WithUser`/`UserFromContext`、`ValidEndUserID`、`NormalizeEndUser`。
- 扩展 `internal/middleware/rate_limit.go`：`defaultUserLimit`、`userLimits`、`CheckUser`、`user:<client>/<user>` 桶、`Snapshot`、`SetLimits` 三级限额。
- `internal/middleware/logging.go` 增加 `User` 字段与 `SetLogUser`。
- `internal/api/server.go` middleware 链插入 `UserContext`，新增 `checkUserRateLimit` helper；`chat_completions.go`、`completions.go`、`embeddings.go`、`images.go`、`responses.go` 在 decode 后调用（body `user` 回落）。
- `internal/config/config.go`、`cmd/gateway/main.go`、`internal/dashboard/config_api.go`、`usage_api.go`。

非目标：

- end-user 身份真实性校验（仍由持有 client key 的下游服务负责）。
- 分布式/跨进程共享配额（保持进程内内存）。
- token/成本维度配额。

## 验收

- 同一 client 下不同 user 的桶独立计数，互不影响。
- client 桶与 user 桶两级检查：client 通过而 user 超限返回 `429 rate_limit_error`（message `user rate limit exceeded`）+ `Retry-After`。
- `user_requests_per_minute` 缺省 `0` 时不启用 user 桶，行为与现状一致；per-client 显式 `0` 关闭该 client 的 user 级限流。
- `X-User-Id` 优先于 body `user`；body `user` 规范化后进入同一桶。
- `/v1/moderations` 无 `user` 字段，只走 `X-User-Id` 路径。
- 公开路由不参与限流也不解析 `X-User-Id`。
- 热更新（dashboard `PUT /api/v1/config/rate-limit`）保留活跃桶。
- `make verify` 与 `make check-config-examples` 通过。

## 状态

Done.
