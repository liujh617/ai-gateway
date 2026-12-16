---
type: architecture
title: 模块边界与请求链路
description: 从客户端请求到上游模型的完整分层路径、各包职责边界，以及路由元数据集中维护带来的复用方式。
tags: [architecture, layering, request-flow, modules]
verified:
  - by: openwiki/0.5.1
    at: 2026-12-13T08:34:51.719Z
sources:
  - id: openwiki-source-b7250c5d9056f01007589915
    resource: repo://architecture/overview.md
  - id: openwiki-source-53d6b20f731c211ec7e0cdb7
    resource: repo://internal/routes/routes.go
generated: { by: "opencode", at: "2026-12-13T08:34:51.719Z" }
---

# 模块边界与请求链路

网关的核心设计是**用内部统一模型隔离外部 OpenAI 契约与上游供应商差异**。请求沿固定分层向下传递，每层只负责一件事。

## 分层路径

```text
Client
  → HTTP API       解析请求、选择 JSON/SSE、写响应
  → Middleware     request id、鉴权、限流、日志、metrics、超时、recovery
  → Compat Mapper  外部契约 ↔ 内部请求/响应/错误
  → Model Router   对外模型名 → provider + 上游模型 + fallback 顺序
  → Provider Adapter  上游鉴权、HTTP 调用、wire 转换
  → Upstream
```

边界纪律：HTTP API 不做 provider 选择与字段转换；provider adapter 不依赖 handler，也不处理网关侧鉴权。Compat Mapper 是外部契约的守门员。

## 模块职责

| 位置 | 职责 |
|---|---|
| `cmd/gateway` | 唯一入口与装配：config → router → detectors → intent → audit → limiter → api → dashboard |
| `internal/routes` | 路径、方法、公开属性、`Allow` 元数据，供鉴权/限流绕过/405/metrics/日志归一化复用 |
| `internal/middleware` | 鉴权、限流、访问日志、metrics、recovery、request id、安全响应头、end-user 上下文 |
| `internal/api` | 各端点 handler 与 SSE 写入 |
| `internal/compat` | OpenAI 兼容类型、错误、Responses 转换 |
| `internal/conversation` | 规范化会话 IR 与 reasoning 校验 |
| `internal/router` | 静态模型路由、fallback 顺序、能力校验 |
| `internal/provider` | provider 接口与 openai / azureopenai / anthropic / deepseek / dialect / httpx / fake |
| `internal/reasoningenvelope` | reasoning 加密信封（AES-256-GCM，带 TTL 与大小上限） |
| `internal/responsestore` | Responses 进程内状态：TTL + LRU + 条目上限 + 字节上限 |
| `internal/audit` | 审计 JSONL、加密、PII/内容安全/intent 集成 |
| `internal/telemetry` | Prometheus 与 OpenTelemetry |
| `internal/wsproxy` | Realtime WebSocket 代理、连接限额、配额、observer |
| `internal/dashboard` | 管理 API 与 `go:embed` 前端产物 |

## 请求流程

### 非流式

1. 客户端调用 `POST /v1/chat/completions`。
2. Middleware 生成 request id、校验 Bearer token。
3. HTTP API 解析 JSON，Compat Mapper 转为内部请求。
4. Router 依据 `model` 选定 provider、上游模型与 fallback 顺序（并检查能力）。
5. Provider Adapter 调用上游。
6. Compat Mapper 转回 OpenAI 兼容响应，API 返回 JSON。

### 流式

1. 请求带 `"stream": true`，Middleware 建立可取消 context。
2. API 准备 SSE 头，Router 选 provider，Adapter 打开上游流。
3. API 逐事件写 `data: ...\n\n` 并 flush。
4. 上游结束写 `data: [DONE]\n\n`；客户端断开或超时时 context 取消并关闭上游流。

## 关键工程约束

- 所有上游请求必须使用**入站请求 context**，保证取消能向下传播。
- 普通请求用 request timeout；流式请求用**独立的 stream timeout**，不能被普通超时截断。
- SSE handler 必须检查 `http.Flusher`，不可用时明确报错而不是静默降级。
- 所有 response body 与 stream 必须关闭。
- 日志禁止记录完整 prompt、完整 completion、`Authorization` 或任何 API key。

## 路由元数据的集中维护

已知路由、公开访问属性与允许 method 都在 `internal/routes` 声明，HTTP mux 从该元数据迭代注册。这样一处修改即可同时影响：

- 是否需要鉴权（公开路径直接跳过）；
- 未匹配 method 时的 405 与 `Allow` header；
- metrics 与访问日志的 path 归一化（未知路径折叠为 `/__unknown__`）。

避免在 handler 中散落判断是这套设计的主要收益。

## 状态与扩展点

- `responsestore` 不启动后台 goroutine，采用惰性过期；读写返回深拷贝，只有完整成功的响应才产生记录。
- reasoning replay 在 IR 层携带 `{dialect, provider, upstream_model}` 绑定，API 层做 route pinning，避免切到语义不兼容的 fallback。
- 新增供应商应注册 dialect，而不是在 Responses handler 里增加 provider-name 分支。
