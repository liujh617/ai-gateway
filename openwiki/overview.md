---
type: overview
title: open-ai-gateway 总览
description: 一个 Go 实现的 OpenAI 兼容 API 代理，用统一内部模型隔离多家上游 provider，并承担鉴权、限流、审计、可观测与 Responses reasoning 桥接。
tags: [overview, gateway, openai-compatible, go]
verified:
  - by: openwiki/0.5.1
    at: 2026-12-13T08:34:51.719Z
sources:
  - id: openwiki-source-8037e2358a2c4f9b2c722a11
    resource: repo://AGENTS.md
  - id: openwiki-source-bb1ebe868e35e9e500714501
    resource: repo://Dockerfile
  - id: openwiki-source-d538a59f4a0d94c98c54d2a1
    resource: repo://docs/testing-environment.md
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
  - id: openwiki-source-23775c3de52f3ab95a13cb8b
    resource: repo://README.md
generated: { by: "opencode", at: "2026-12-13T08:34:51.719Z" }
---

# open-ai-gateway 总览

`open-ai-gateway` 是一个基于 Go 的 OpenAI 兼容 API 代理。它对外提供接近 OpenAI 的 HTTP 契约，对内连接一个或多个上游模型服务，在中间层处理模型映射、鉴权、流式响应、错误转换与可观测性。

## 解决的问题

- 让现有 OpenAI SDK、CLI 与应用以最小改动接入。
- 隔离上游 provider 的鉴权方式、模型命名、错误格式与响应差异。
- 在一个位置集中处理模型路由、fallback、熔断、限流、审计与指标。
- 用单进程、单二进制的部署形态保持轻量。

## 关键能力

- `/v1/chat/completions` 与 `/v1/completions` 支持非流式与 SSE 流式。
- `/v1/responses` 支持 function tools、并行调用与 `previous_response_id` 续接。
- Codex → DeepSeek reasoning 桥接：reasoning 以 AES-256-GCM 加密 envelope 返回，支持跨实例 replay。
- 多 provider 适配：openai-compatible、azure-openai、anthropic，以及 fake（开发与测试）。
- 按 client 的模型白名单与限流，按 end-user 的额外配额。
- provider fallback 与内存熔断。
- Prometheus 指标、OpenTelemetry tracing、可选的本地 JSONL 审计。

## 导航

| 想了解 | 从这里读 |
|---|---|
| 跑起来并发出第一个请求 | [快速上手](quickstart.md) |
| 端点、错误码、鉴权语义 | [OpenAI 兼容端点与错误语义](api.md) |
| 分层结构与包职责 | [模块边界与请求链路](architecture.md) |
| provider 与 dialect 适配 | [Provider 与 Dialect 适配](providers.md) |
| SSE 格式与上游解析边界 | [SSE 流式契约](streaming.md) |
| 配置、审计差距、容量上限 | [配置、审计与容量边界](operations.md) |

仓库内的权威文档：

- `README.md`：项目入口与配置项说明。
- `openai-compatible-proxy-spec.md`：对外 HTTP 契约。
- `architecture/overview.md`：架构概览与关键工程约束。
- `AGENTS.md`：工程约束与长期架构原则。
- `sop/` 与 `quality-gates/`：研发流程与质量门禁。

## 部署形态

默认单进程、单二进制；容器镜像基于 distroless 且以非 root 运行。默认不依赖 Redis、MySQL、PostgreSQL、消息队列或独立前端服务——前端产物通过 `go:embed` 打进二进制。

## 验证环境

标准测试与验证环境是 WSL 中的 `Ubuntu-24.04`，Go 版本以 `go.mod` 为准。完整验证入口为 `make verify`，发布自检为 `make release-check`。
