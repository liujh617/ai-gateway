---
type: operations
title: 配置、审计与容量边界
description: 配置加载来源与优先级、审计数据的现状与 48 小时/100 MiB 目标之间的差距，以及主要缓存与队列的容量上限。
tags: [operations, configuration, audit, capacity, limits]
verified:
  - by: openwiki/0.5.1
    at: 2026-12-13T08:34:51.719Z
sources:
  - id: openwiki-source-8037e2358a2c4f9b2c722a11
    resource: repo://AGENTS.md
  - id: openwiki-source-b7250c5d9056f01007589915
    resource: repo://architecture/overview.md
  - id: openwiki-source-1740cd48cd2290999dd2e0a1
    resource: repo://cmd/gateway/main.go
  - id: openwiki-source-a8939170c7f62b5b29ffc2be
    resource: repo://internal/alert/storage.go
  - id: openwiki-source-f42f58941c9d73aeae96953f
    resource: repo://internal/audit/audit.go
  - id: openwiki-source-406a1bf08461182f58cc2ffc
    resource: repo://internal/config/alerting_config.go
  - id: openwiki-source-a8910515ddd14810ad43f5c1
    resource: repo://internal/config/config.go
  - id: openwiki-source-3d7333c302e74a493613ca2f
    resource: repo://internal/middleware/rate_limit.go
  - id: openwiki-source-08eadaed98a3b0d5ac876878
    resource: repo://internal/responsestore/store.go
generated: { by: "opencode", at: "2026-12-13T08:34:51.719Z" }
---

# 配置、审计与容量边界

本页记录运行期最容易被误判的三块：配置从哪来、审计数据实际写了什么、各类内存结构是否真的有上限。

## 配置加载

1. 优先读取环境变量 `GATEWAY_CONFIG` 指定的文件。
2. 未设置时，在**当前工作目录**查找 `config.json`（`FindConfig`）。
3. 仍找不到则使用内置默认配置：fake provider、`127.0.0.1:8080`、`test-gateway-key`、`test-model`。

配置按**单一 JSON 值**严格解析，尾随 JSON 不会被静默忽略。配置自检以 snake_case 字段输出摘要，不包含 API key 明文。

> 本地陷阱：仓库根若放有 `config.json`，会改变默认启动行为（例如启用 `reasoning_envelope` 后要求 `GATEWAY_REASONING_KEY`），导致共享脚本在本地"假失败"。详见[知识库记录](../knowledge/troubleshooting/2026-12-13-local-smoke-false-failure.md)。

## 审计数据现状

审计是**默认关闭**的本地研究能力，默认实现为 `NoopRecorder`。

开启后（`audit.enabled=true`）当前行为：

- 事件包含 timestamp、event、request_id、trace_id、path、client、模型、provider、status、duration_ms，以及 **完整 body**。
- 只有完整成功的响应才产生记录；流式默认只记 request/response/stream_done/error 四类事件，`record_stream_chunks` 默认关闭。
- 可选 AES-256-GCM 加密 body；**加密失败会降级为明文落盘**，仅写 Debug 日志。
- 文件权限 0600，目录 0755。

与项目目标约束的差距（目标是 48 小时保留、100 MiB 上限、默认仅元数据与结构化摘要）：

| 目标 | 现状 |
|---|---|
| 保留期 48 小时 | 没有任何 TTL 或按龄删除逻辑 |
| 容量 100 MiB | `max_file_bytes` 默认 `0` 表示**永不轮转**；设置后最多保留「当前文件 + `.1`」两份 |
| 默认仅元数据与摘要 | 开启即写完整请求/响应 body |
| 脱敏后截断 ≤256B | 无脱敏、无截断链路 |
| 不复制敏感原文 | PII 检测会把命中值原文写入审计事件 |

这些差距已登记在安全基线（见 `sop/security-review.md`），修复属于独立业务任务，本页只记录事实。

## 容量边界

| 对象 | 上限 | 淘汰方式 |
|---|---|---|
| Responses store | TTL 3600s / 1000 条 / 单条 4 MiB / 总 64 MiB | LRU + 惰性过期，四项全为正才启用 |
| Reasoning envelope | TTL 3600s / 1 MiB / 明文 512 KiB / 256 items / 64 tool calls | 超限拒绝 |
| 请求体 | 1 MiB（上传 512 MiB，音频 25 MiB） | `MaxBytesReader` |
| 上游响应与 SSE | 10 MiB（含单事件、单行） | `LimitReader` 与显式检查 |
| 告警队列 | 100（硬编码） | 满时拒绝 |
| 告警存储 | 单文件 100 MiB | 轮转文件**不删除**，无总量上限 |
| 限流 | 1 分钟固定窗口 | 惰性清理过期桶；桶 map 无显式条目上限 |
| Realtime token | TTL 300s（上限 3600s） | 30s ticker 清理；条目数无上限 |

`internal/responsestore` 是容量设计的参照实现：四重上限 + LRU + 惰性过期 + 无后台 goroutine。新增内存状态应照此实现，而不是另起一套。

## 验证与门禁

- 容量回归由 `scripts/gates/check-caps.sh` 断言已知有界组件不被静默移除上限。
- 配置自检：`make check-config`、`make check-config-examples`。
- 本地服务验证与陷阱说明见[知识库](../knowledge/troubleshooting/2026-12-13-local-smoke-false-failure.md)。
