---
type: integration
title: Provider 与 Dialect 适配
description: 上游 provider 的类型划分、adapter 的职责边界，以及用 dialect 注册表扩展 reasoning 方言而不是在 handler 里写供应商分支。
tags: [providers, adapters, dialect, reasoning]
verified:
  - by: openwiki/0.5.1
    at: 2026-12-13T08:34:51.719Z
sources:
  - id: openwiki-source-8037e2358a2c4f9b2c722a11
    resource: repo://AGENTS.md
  - id: openwiki-source-b7250c5d9056f01007589915
    resource: repo://architecture/overview.md
  - id: openwiki-source-b5246f6fe49c6a42af034bf2
    resource: repo://docs/adr/0002-codex-reasoning-dialect-bridge.md
  - id: openwiki-source-e973737660bb7db53090c6f0
    resource: repo://internal/upstreamurl/base_url.go
  - id: openwiki-source-23775c3de52f3ab95a13cb8b
    resource: repo://README.md
  - id: openwiki-source-7afecff197cf13cb98775eb7
    resource: repo://sop/security-review.md
generated: { by: "opencode", at: "2026-12-13T08:34:51.719Z" }
---

# Provider 与 Dialect 适配

网关把所有上游差异收敛到 `internal/provider`。handler 只面向内部统一模型，供应商细节由 adapter 与 dialect 承担。

## Provider 类型

| 类型 | 说明 |
|---|---|
| `fake` | 开发与测试用；无配置时的默认 provider |
| `openai-compatible` | 通用 OpenAI 兼容上游 |
| `azure-openai` | deployment 形式 URL + `api-version` + `api-key` |
| `anthropic` | 原生 Messages API，需要请求、响应、工具与流式转换 |

配置项区分 `api_key` 明文与 `api_key_env` 环境变量名两种来源；示例配置只使用占位值。

## Adapter 的职责

Provider adapter 负责：

- 读取并使用上游 API key。
- 发起上游 HTTP 请求，使用入站 context。
- 转换上游请求与响应。
- 处理上游错误、超时与取消；transport timeout 统一归一为 `context deadline exceeded`，最终映射为 `504`。
- 转发网关最终使用的 request id，便于上游日志关联。
- 设置稳定的 `User-Agent`，并区分 JSON/SSE 的 `Accept`。
- 仅在带 JSON body 的请求上设置 `Content-Type: application/json`。
- 校验上游成功响应的 `Content-Type`，以及错误响应是否为单个 JSON 值。
- 限制上游响应体、单个 SSE event 与单行大小。

Provider adapter **不**负责：handler 逻辑、网关侧鉴权、审计写入。

## Dialect 注册

reasoning 请求使用显式的分层转换链路：

```text
Responses Items
  → compat wire codec
  → conversation 规范化 IR
  → dialect registry
  → DeepSeek / OpenAI-compatible dialect
  → provider transport
```

- `internal/provider/dialect` 提供注册表；DeepSeek 是首个已验证的 reasoning dialect。
- 新增供应商应**注册新的 dialect**，而不是在 Responses handler 中增加 provider-name 分支。
- reasoning 加密信封位于 wire codec 与 conversation IR 的边界：入站 reasoning item 进入 IR 前解密，出站 reasoning 生成 Responses item 前加密。

## 路由绑定与 replay

带未完成 tool call 的 reasoning 在 IR 中携带 `{dialect, provider, upstream_model}` 绑定。API 层在调用 provider 前做 route pinning，因此 replay 不会切换到语义不兼容的 fallback。

这意味着：**fallback 提升可用性，但不能跨越 dialect 语义**。

## 上游安全现状

`base_url` 目前只校验 scheme 为 http/https、host 非空、且不含 query 或 fragment，没有内网、回环或云元数据地址拦截，也没有 DNS 解析后的二次校验与重定向限制。intent sidecar 的 endpoint 校验更宽松（仅要求非空）。

该差距已登记在安全基线（`sop/security-review.md`），修复属于独立任务；评估 provider 配置安全时必须一并考虑。

## 接入清单

1. 在 `internal/provider` 新增子包并实现接口。
2. 涉及 reasoning 时注册 dialect。
3. 补齐配置校验、schema、示例配置与文档。
4. 增加 fake 上游测试或 smoke 脚本。
5. 更新架构文档，必要时写 ADR。
