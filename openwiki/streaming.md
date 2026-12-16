---
type: protocol
title: SSE 流式契约
description: 下行 SSE 的格式要求与结束语义，以及上游 SSE 解析在行尾、事件边界、大小上限与取消传播上的处理规则。
tags: [sse, streaming, protocol, cancellation]
verified:
  - by: openwiki/0.5.1
    at: 2026-12-13T08:34:51.719Z
sources:
  - id: openwiki-source-b7250c5d9056f01007589915
    resource: repo://architecture/overview.md
  - id: openwiki-source-bf9d46a1cb57df838d6287dd
    resource: repo://openai-compatible-proxy-spec.md
  - id: openwiki-source-23775c3de52f3ab95a13cb8b
    resource: repo://README.md
generated: { by: "opencode", at: "2026-12-13T08:34:51.719Z" }
---

# SSE 流式契约

流式是网关最容易出问题的一块：下行格式对客户端可见，上行解析对异常输入敏感。两端规则必须分开看。

## 下行（对客户端）

- 响应头 `Content-Type: text/event-stream`。
- 每个事件以 `data: ` 开头，事件之间以空行分隔。
- Chat Completions 与 Completions 正常结束时发送 `data: [DONE]`。
- Responses typed SSE 同样以 `[DONE]` 收尾。
- handler 必须检查 `http.Flusher`；不可用时明确报错，不静默降级为一次性响应。
- 流式请求使用**独立的 stream timeout**，不能被普通 request timeout 截断。

## 上行（解析上游）

上游是不可信输入，解析层必须防御：

| 规则 | 说明 |
|---|---|
| 成功响应校验 `Content-Type` | 非预期类型视为 provider 错误 |
| 单 event 大小上限 | 防止异常事件占用过多内存 |
| 单行分片读取 + 行上限 | 避免超长行导致内存膨胀 |
| 支持 LF / CRLF / CR | CR 结束的行不等待后续字节 |
| 拒绝未以空行结束的 event | 不完整事件不进入处理 |
| 无冒号的 field line | 按 SSE 规范处理 |
| 忽略首行 UTF-8 BOM | 兼容带 BOM 的上游 |

## 取消与超时

- 客户端断开或请求超时，context 取消并关闭上游 stream。
- 流式响应开始后的读取阶段超时**不会切换 provider**，但会计入 provider failure，影响后续请求的熔断状态。
- 所有上游调用使用入站 context，确保取消向下传播。

## 常见故障对照

| 现象 | 优先排查 |
|---|---|
| 客户端收不到结束信号 | 是否发送 `[DONE]`、是否逐事件 flush |
| 首字延迟高 | 是否在写事件后立即 flush |
| 偶发截断 | 上游 event 是否以空行结束、行尾是否混合 |
| 请求卡住 | 是否误用 request timeout 截断流式 |
| 取消后上游仍在跑 | provider 是否使用入站 context |

## 验证方式

- 离线契约：`make smoke` 与 `make smoke-responses`（fake provider，无需真实凭据）。
- 测试必须覆盖：`Content-Type`、每个事件以 `data:` 开头、结束 `[DONE]`、客户端取消后上游 stream 关闭。
