# 架构决策记录 - 审计日志轻量化与保留期

- 编号：0003
- 状态：Accepted
- 日期：2026-12-13
- 裁决依据：2026-12-13 用户裁决「全部采纳推荐（Q1–Q10 均选 A）」，见 `tasks/189-audit-lightweight-implementation.md` 决策记录
- 相关任务：188（保留期设计）、189（轻量化实现）

## Context

### 现状

当前审计实现以 task00 §5 为口径处于「方向相反」状态（见只读验证报告 `knowledge/reviews/2026-12-13-audit-lightweight-multi-agent-review.md`，2026-12-13）：

- 默认关闭，开启后**原样同步写完整请求/响应 Body**（`internal/audit/audit.go:41/145`、`internal/api/chat_completions.go:56/83`）。
- 无审计模式、无 TTL、无容量上限、无定时清理；`max_file_bytes` 默认 `0` 表示永不轮转，设置后最多保留「当前 + `.1`」两个文件（`internal/config/config.go:165-172/499-506`、`internal/audit/audit.go:164-185`）。
- PII 命中以 `pii_matches[].value` 明文落盘，加密只覆盖 Body，且失败时**降级写明文**（`internal/audit/pii_auditor.go:129`、`internal/audit/pii_detector.go:41/166`、`internal/audit/audit.go:132-142`）。
- 拦截前先落盘：被 reject 的请求已先写完整 body；生产装配用始终记录的 `PIIAuditorRecorder`（`internal/api/chat_completions.go:55-63`、`cmd/gateway/main.go:416`）。
- 同步写主链路、失败仅 Debug、六指标缺失、SSE 可逐 chunk 落盘（`internal/audit/audit.go:150-161`、`internal/audit/metrics_integration.go:111-148`、`internal/api/chat_completions.go:180-182`）。
- 未鉴权 Dashboard 可读审计正文与 PII 明文样本（`internal/dashboard/stats.go:243`、`internal/dashboard/log_reader.go:88-90`、`internal/dashboard/api.go:65-78`）。
- 审计目录不可用 → 启动直接 `os.Exit(1)`（`cmd/gateway/main.go:93-97`）。
- 目录权限 `0755`（文件 `0600`）（`internal/audit/audit.go:100`）。

### 为什么现在必须决策

task00 §5（5.1–5.8）要求四模式、字段最小化、脱敏先于截断、SSE 单事件、48h/100MiB 生命周期、有界异步队列与六指标。安全审查判定当前存在 4 个 High 组合风险（PII 明文落盘、默认明文持久化完整 Body、拦截先于落盘、未鉴权 Dashboard 读明文），这些风险无法通过「默认关闭审计」或局部修补消除。

### 约束（不可违反）

- 单进程、单二进制，不强制依赖外部数据库 / Redis / 消息队列 / 独立前端（AGENTS.md 长期架构约束 1–2）。
- 审计目标保留 48h、建议最大容量 100MiB、默认仅记录必要元数据与结构化摘要（约束 5–6）。
- 密钥 / 凭证 / PII 不落盘、不入日志（约束 7）。
- 审计失败不得影响正常代理链路，也不得绕过安全拦截（约束 8）。
- 所有新增缓存 / 队列 / 日志必须有明确上限，不允许无限增长（约束 4）。

## Decision

采用**单进程内、标准库、本地分片 JSONL、无外部存储**的轻量化方案，具体决策如下：

1. **存储形态**：继续使用本地 JSONL，改为**分片滚动**（活跃文件 + 按轮转产生多个只读分片），读写与清理全用 Go 标准库（`os`/`path/filepath`/`bufio`/`encoding/json`）。不引入任何外部存储、队列或第三方依赖。
2. **四模式** `off | metadata | summary | full`，默认 `summary`（已裁决：默认从 off 变为 summary，升级即写盘，须在发布说明中标注）。`full` 显式开启 + 到期自动回落 `summary`，并写入一条 `mode_change` 事件留痕。`full` 到期采用**绝对到期时间持久化、重启不续期**，过期后历史数据按 48h 自然淘汰。
3. **内容采集策略** `none | prefix | summary`（默认 `summary`）。`prefix` 严格**先脱敏、再 UTF-8 安全截断到 256B、标记截断**；无法可靠解析或脱敏的文本**弃存**。
4. **有界异步队列**（默认容量 1024）+ **单消费者协程**（已裁决：允许受控、有界、随 `Close()` 退出的消费者协程，非常驻 ticker），协程随 `Close()` 退出并刷盘。队列满**丢弃该事件并递增计数**，不阻塞主链路。
5. **生命周期**：启动清理一次 + 写路径惰性清理（触发间隔等价 5min，用上次清理时间戳判断，**不引入常驻 ticker**）。清理先按时间（48h）后按容量（100MiB），**最旧优先**，活跃文件最后处理；单文件 10MiB 或 1h 滚动。分片命名**文件名内嵌时间戳**，清理按目录内**文件名排序删除**，不依赖 mtime。
6. **单事件上限**：全模式统一单事件 ≤4KiB、均值目标 ≤2KiB（已裁决：`full` 亦受 4KiB 硬上限，`full` 语义为**脱敏后更长前缀**，不再追求完整请求/响应）；超限**按字段裁剪**（裁剪文本预览等字段值，不直接截断序列化后的 JSON 串），保持 JSON 完整可解析。
7. **SSE**：单请求默认只产生**一条最终事件**（正常 / 失败 / 断开各一条），不缓存完整响应、不逐 chunk 落盘。读取端（`audit-inspect`、Dashboard）**本次同步**改造为按最终事件聚合口径（已裁决）。
8. **安全修复（必备，非可选）**：
   - PII / 凭证零明文落盘（`PIIMatches` **本次强制移除** `Value` 明文，只保留类型 / 计数 / 位置或脱敏值，并纳入加密覆盖范围）；
   - 加密覆盖所有敏感字段（含 PII 命中脱敏值与保留的任何文本预览/摘要敏感片段），且**加密失败不降级明文**（失败丢弃该事件并计数）；
   - **拦截先于落盘**（reject 请求不先写明文 body）；
   - Dashboard 读取端**独立鉴权**，且只返回结构化摘要，不做字节级截断原文；
   - 审计目录权限 `0700`；
   - 六指标 `ai_gateway_audit_events_total / ai_gateway_audit_events_dropped_total / ai_gateway_audit_write_errors_total / ai_gateway_audit_queue_depth / ai_gateway_audit_storage_bytes / ai_gateway_audit_cleanup_total` 实际接入（已裁决：沿用 `ai_gateway_audit_*` 前缀）。

上述涉及的行为语义（默认模式、消费者协程、full 的 4KiB 上限、SSE 读取口径、PII 明文移除、full 到期语义、分片命名、读取端多分片、指标命名、审计目录不可用策略）已由用户 2026-12-13 裁决「全部采纳推荐（Q1–Q10 均选 A）」，本 ADR 据此定稿。

## Consequences

### 正面

- 审计数据默认最小化：默认 `summary` 不含完整 Prompt / Response / Reasoning / Tools 原文，落盘内容为元数据 + 结构化摘要。
- 磁盘有界：48h TTL + 100MiB 总量 + 10MiB/1h 单文件滚动，无界增长消除。
- 主链路解耦：异步队列使审计写入不再直接占用请求路径；队列满 / 写失败 / 磁盘满均有可观测信号且不拖垮请求。
- 隐私闭环：PII / 凭证零明文、加密失败不降级、拦截先于落盘、读取端鉴权 + 脱敏，4 个 High 风险消除。
- 兼容旧格式：新增字段全部 `omitempty`，旧 reader（`audit-inspect`、Dashboard `LogReader`）仍可解析新 JSONL。

### 负面 / 代价

- 破坏性行为变更：默认从 off 变 summary，升级后自动开始写盘（已裁决采纳，须在发布说明中标注）。
- 异步写入引入「进程崩溃可能丢最后一批队列内事件」的窗口（受 `Close()` 刷盘与退出时限约束，但非零）。
- 惰性清理（无常驻 ticker）下保留时间存在误差：实际 TTL 介于 48h 与 48h+5min+分片粒度之间，需在文档中说明。
- 允许「受控、有界、随 Close 退出」的消费者协程（已裁决采纳），与「无后台常驻 goroutine」约束存在张力，但非常驻 ticker、生命周期随 `Close()` 收敛。
- `full` 不再追求完整请求/响应，语义为「脱敏后更长前缀」，受全模式统一 4KiB 硬上限（已裁决采纳）。

### 容量与生命周期

- 新增对象：
  - 有界事件队列（chan 或等效环形结构）。
  - SSE 有界聚合器（按请求 ID 维护增量统计，固定容量）。
  - 分片文件集合（磁盘）。
- 上限：
  - 队列 1024 条（可配）。
  - 单事件 4KiB 硬上限、均值 2KiB 目标。
  - 存储总量 100MiB（可配）；单文件 10MiB / 1h 滚动（可配）。
  - prefix 预览 256B（可配）。
  - SSE 聚合器容量按并发请求数有界，超出按 LRU / 最旧淘汰。
- 淘汰方式：
  - 时间维度：文件名内嵌时间戳超过 48h 删除（按文件名排序，不依赖 mtime）。
  - 容量维度：总量超 100MiB 时按最旧优先删除分片，活跃文件最后处理。
  - 队列满：丢弃并计数。
- 不可用时的降级：
  - 队列满 / 写失败 / 磁盘满 / 加密失败：丢弃该事件并递增对应指标，主链路不受影响，安全拦截不失效。
  - 审计目录不可用：运行期降级 + 可观测告警，不阻塞主链路；配置非法（未知模式 / 加密密钥错误）仍启动 fail-fast（已裁决采纳）。

## Alternatives

| 方案 | 为什么放弃 |
|---|---|
| A 不变更（现状同步单文件） | 保留 4 个 High 组合风险、无界磁盘增长、无 TTL / 容量上限、PII 明文落盘；直接违反 task00 §5 与 AGENTS.md 约束 5–8。作为基线方案仅用于对照，不满足目标。 |
| B 引入外部日志系统（Loki/ELK/外部队列/对象存储） | 破坏「单进程、无外部依赖、一键部署」红线；增加运维面与镜像/运行依赖；AGENTS.md 约束 1–3 明确禁止，除非人工批准（本方案不批准）。 |
| C 常驻 ticker 定时清理 | 引入无上限生命周期不确定的后台 goroutine，与「无后台常驻 goroutine」约束冲突；5min 清理周期可用「启动清理 + 写路径惰性清理（时间戳判断）」等价实现，无必要常驻。 |
| D 加密整行 JSONL | 破坏 JSONL 行级可读性，`audit-inspect` 与 Dashboard 每次读取须全量解密，元数据（用于统计/过滤）不可见；加密粒度应在字段级（Body 与敏感字段），而非整行。 |
| E 仅默认关闭审计作为唯一缓解 | 不满足 task00 要求「默认 summary + 最小化 + 48h/100MiB 保留」；且无法修复既有「开启即明文全量落盘 + PII 明文 + 拦截先于落盘」的高风险，等于把问题留到开启后爆发。 |

## 回滚

- 配置均带默认值：`mode: off` 等价旧 `enabled: false`，可一键停写，无需迁移。
- JSONL 新增字段全部 `omitempty`，旧 reader 可解析新文件；分片保留活跃文件为原路径 `audit/agent-trace.jsonl`，历史 `.1` 单文件轮转语义升级为多分片命名。
- 密钥：加密密钥仍仅从环境变量读取，不落盘；回滚不涉及密钥迁移。
- **不可逆部分**：
  - 已按 48h/100MiB 清理删除的过期 / 超容量数据不可恢复；
  - 旧版本二进制不识别新字段语义（如 `mode`、`content_policy`、`mode_change` 事件），回滚后旧 reader 会把新字段当未知字段忽略（`omitempty` 下不报错），但「已裁剪」与「已脱敏」的语义无法被旧版本还原。
- 回滚代价：丢弃本决策新增的清理 / 脱敏 / 上限能力，回到存在 4 个 High 风险的基线；因此建议回滚仅在功能异常时作为临时手段，不替代长期修复。
