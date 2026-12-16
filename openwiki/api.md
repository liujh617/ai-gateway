---
type: api-contract
title: OpenAI 兼容端点与错误语义
description: 网关对外提供的 OpenAI 风格端点清单、统一错误结构、HTTP 状态码映射，以及鉴权与限流的返回语义。
tags: [api, http, errors, contract]
verified:
  - by: openwiki/0.5.1
    at: 2026-12-13T08:34:51.719Z
sources:
  - id: openwiki-source-b7250c5d9056f01007589915
    resource: repo://architecture/overview.md
  - id: openwiki-source-5f3a7d59abe3cf09e1f98d7c
    resource: repo://internal/compat/errors.go
  - id: openwiki-source-53d6b20f731c211ec7e0cdb7
    resource: repo://internal/routes/routes.go
  - id: openwiki-source-bf9d46a1cb57df838d6287dd
    resource: repo://openai-compatible-proxy-spec.md
generated: { by: "opencode", at: "2026-12-13T08:34:51.719Z" }
---

# OpenAI 兼容端点与错误语义

网关对外提供 OpenAI 风格的 HTTP 契约，对内把请求转换为 provider 调用。本页记录端点清单与错误语义；流式细节见 [SSE 流式契约](streaming.md)，模块分层见[模块边界与请求链路](architecture.md)。

## 端点清单

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/models` | 列出当前调用方可见的模型；受 client 模型白名单约束 |
| GET | `/v1/models/{model}` | 查询单个模型 |
| POST | `/v1/chat/completions` | 支持 JSON 与 SSE 流式 |
| POST | `/v1/completions` | 支持 JSON 与 SSE 流式 |
| POST | `/v1/embeddings` | 向量化 |
| POST | `/v1/images/generations` | 图像生成 |
| POST | `/v1/moderations` | 内容审核 |
| POST | `/v1/responses` | Responses API，含 function tools 与 `previous_response_id` |
| GET | `/v1/responses/{response_id}` | 读取同一 client 保存且未过期的 Response |
| DELETE | `/v1/responses/{response_id}` | 删除目标 Response，不级联删除派生 Response |
| GET | `/healthz` `/readyz` `/version` `/metrics` | 运行时探针与指标 |

路由、方法与公开访问属性集中维护在 `internal/routes`，鉴权、限流绕过、405 判断、`Allow` header、metrics 与访问日志的 path 归一化都复用它。

## 错误格式

所有错误响应统一为：

```json
{
  "error": {
    "message": "error message",
    "type": "invalid_request_error",
    "param": null,
    "code": null
  }
}
```

结构定义在 `internal/compat/errors.go`：`Error{Status, Message, Type, Param, Code}`，序列化为 `ErrorResponse{Error{Message, Type, Param, Code}}`。

## 错误映射

| 场景 | HTTP | type |
|---|---|---|
| 请求 JSON 无效 / 缺必填字段 | 400 | `invalid_request_error` |
| `X-User-Id` 格式非法 | 400 | `invalid_request_error` |
| 命中安全策略拒绝 | 403 | `invalid_request_error` |
| 请求体超限 | 413 | `invalid_request_error` |
| Content-Type 不支持 | 415 | `invalid_request_error` |
| 鉴权失败 | 401 | `authentication_error` |
| 未知路由 | 404 | `invalid_request_error` |
| 模型不存在或无权限 | 404 | `invalid_request_error`（`param=model`） |
| 方法不支持 | 405 | `invalid_request_error`（带 `Allow`） |
| 网关侧限流 | 429 | `rate_limit_error`（带 `Retry-After`） |
| provider 超时 | 504 | `server_error` |
| provider 内部错误 | 502 | `server_error` |

## 鉴权与限流

- 使用 Bearer token 鉴权，凭据来自服务端配置；失败返回 `401 authentication_error`。
- 网关侧限流超限返回 `429 rate_limit_error`，`Retry-After` 按当前窗口剩余秒数设置。
- 除全局限流外，还支持按 gateway client 覆盖和按 end-user 的配额。end-user 身份优先取 `X-User-Id`，缺失时回落到请求体 `user` 字段。
- 公开路径（探针与 metrics）不参与鉴权，公开属性同样由 `internal/routes` 集中声明。

## 优先顺序

两个容易被忽略的顺序约束：

1. 未知的受保护路由：**先鉴权再判 404**。未鉴权时返回 `401`，鉴权通过后才返回 JSON 格式的 `404`。
2. 已知路由的不支持 method：**先鉴权再判 405**，并设置 `Allow` header；未鉴权时仍返回 `401`。

## 上游错误处理

网关不盲信上游错误体：

- 仅当上游错误响应 `Content-Type: application/json`、响应体在读取上限内、且是**单个 JSON 值**时，才采用其中的 `message`/`type`/`param`/`code`。
- 否则视为不可信，回退到默认映射。
- 上游 `5xx` 映射为网关 `502`，避免把上游内部状态暴露成网关自身故障。
- 上游 transport timeout 统一归一为 `context deadline exceeded`，覆盖 models、非流式 chat/embeddings 以及流式建连与读取阶段，最终映射为 `504`。

## 未知字段策略

chat completions 与 embeddings 会透传未知请求字段。不支持的能力在转换前返回稳定的 `400`，而不是静默忽略。
