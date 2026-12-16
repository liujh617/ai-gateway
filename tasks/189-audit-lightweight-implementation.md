# 189 - 审计日志轻量化实现

- 级别：L3
- 负责 Agent：orchestrator（实现由 developer）
- 创建日期：2026-12-13
- 关联需求/设计：docs/superpowers/specs/2026-12-13-audit-lightweight-design.md；docs/adr/0003-audit-lightweight-retention.md；knowledge/reviews/2026-12-13-audit-lightweight-multi-agent-review.md

## 背景

`docs/task00.md` 第五节要求审计日志轻量化：四模式、字段最小化、脱敏先于截断、SSE 单事件、48h/100MiB 生命周期、有界异步队列与六指标。2026-12-13 多智能体验证（requirement/architect/tester/security-reviewer，见评审报告）确认现状方向相反：

- 默认审计关闭，开启后原样写完整请求/响应 Body（`internal/audit/audit.go:41/145`，`internal/api/chat_completions.go:56/83`）。
- 无审计模式、无保留期、无容量上限、无定时清理，`max_file_bytes` 默认 0 永不轮转（`internal/config/config.go:165-172/499-506`，`internal/audit/audit.go:164-185`）。
- PII 命中明文以 `pii_matches[].value` 落盘，加密只覆盖 Body（`internal/audit/pii_auditor.go:129`，`pii_detector.go:41/166`，`audit.go:132`）。
- 同步写主链路、失败仅 Debug、六指标缺失、SSE 可逐 chunk 落盘（`internal/audit/audit.go:150-161`，`metrics_integration.go:111-148`）。
- 未鉴权 Dashboard 可读审计正文与 PII 明文样本（`internal/dashboard/stats.go:243`，`api.go:65-78`）。

安全审查判定当前隐私/安全**不通过**，存在 4 个 High 组合风险。本任务实现轻量化改造并修复这些风险。

## 目标

- 落地审计模式 `off|metadata|summary|full`，默认 `summary`（已裁决，见决策记录）。
- 默认不写请求/响应原文；prefix 严格“先脱敏、再 UTF-8 安全截断到 256B、标记截断、无法脱敏则弃存”。
- 有界异步队列（默认 1024）：队列满丢弃并计数，不阻塞主链路。
- 48h TTL + 100MiB 总量 + 单文件 10MiB/1h 滚动 + 启动与惰性清理；不引入常驻 ticker。
- SSE 单请求默认一条最终事件（正常/失败/断开各一条），不缓存完整响应、不逐 chunk 落盘。
- 单事件 ≤4KiB、均值 ≤2KiB；超限按字段裁剪，保持 JSON 完整。
- 六指标实际接入：events_total / events_dropped_total / write_errors_total / queue_depth / storage_bytes / cleanup_total。
- 修复安全阻断项：PII/凭证零明文落盘、加密覆盖敏感字段且失败不降级明文、拦截先于落盘、Dashboard 读取端鉴权并只返回结构化摘要。

## 范围

- `internal/audit/**`（Event 字段、JSONLRecorder 队列/轮转/清理/上限、脱敏与摘要管线、指标接入、PII/内容安全包装器取消场景与脱敏）。
- `internal/config/**` 与 `schema/config.schema.json`（新增配置项、默认值、校验、env 覆盖）。
- `internal/api/**` 各 handler 的审计写入点（SSE 单事件、拦截先于落盘）。
- `cmd/gateway/main.go`（装配、audit-inspect 多分片读取）、`internal/dashboard/**`（多分片读取、读取端脱敏、鉴权）。
- 测试：`internal/audit/*_test.go`、`internal/api/*_test.go`、`internal/config/*_test.go`、`internal/dashboard/*_test.go`。

## 非目标

- 不改变 PII / 内容安全 / 意图检测的判定策略与阈值（仅修复其落盘与取消路径）。
- 不引入外部数据库 / Redis / 消息队列 / 外部日志系统 / 第三方依赖。
- 不调用外部 LLM 生成审计摘要。
- 不更换 JSONL 存储格式（仅增字段与分片）。
- 不改变审计加密算法与密钥来源方式（修复其语义不一致与失败降级）。
- 不实现审计查询/设置管理界面（属 task00 任务五）。

## 计划修改文件

<!-- G2 范围门禁依据：每行一个路径或 glob -->
- internal/audit/audit.go
- internal/audit/pii_auditor.go
- internal/audit/content_safety_auditor.go
- internal/audit/metrics_integration.go
- internal/audit/encryption.go
- internal/audit/redact.go
- internal/audit/redact_pipeline.go
- internal/config/config.go
- schema/config.schema.json
- internal/api/chat_completions.go
- internal/api/completions.go
- internal/api/embeddings.go
- internal/api/responses.go
- internal/api/responses_stream.go
- internal/api/responses_nonstream.go
- internal/api/realtime.go
- internal/api/anthropic_proxy.go
- internal/api/server.go
- cmd/gateway/main.go
- internal/dashboard/log_reader.go
- internal/dashboard/stats.go
- internal/dashboard/api.go
- internal/audit/*_test.go
- internal/api/*_test.go
- internal/config/*_test.go
- internal/dashboard/*_test.go

## 安全与隐私影响

- 鉴权/权限：Dashboard 读取端需新增鉴权；本任务改变读取面。
- 敏感数据：直接决定审计落盘内容，属隐私核心；必须默认最小化、脱敏先于截断、PII/凭证零明文、加密覆盖敏感字段、失败不降级明文。
- 资源上限：新增队列/分片/聚合器必须有界（1024 条、100MiB、4KiB/事件、聚合表固定容量）。
- 结论：修复既有 4 个 High；实现偏离“默认最小化”将在 G3 与安全审查中阻断。

## 测试方案

| 场景 | 用例/命令 | 预期 |
|---|---|---|
| 四模式 | `go test ./internal/audit -run TestAuditModes` | off 不建文件；metadata 仅元数据；summary 摘要；full 脱敏正文 |
| 默认最小化 | `TestDefaultModeHasNoRawText` | 默认不含原文 |
| prefix 先脱敏后截断 | `TestPrefixRedactsBeforeTruncate` | 敏感串跨界不泄露残片 |
| UTF-8 边界 | `TestPrefixTruncatesUTF8Safely` | 合法 UTF-8、≤256B |
| 单条上限 | `TestEventSizeCapKeepsValidJSON` | ≤4KiB 且可 Unmarshal |
| TTL/容量 | `TestCleanupExpiredByClock` / `TestCleanupByCapacity` | 过期删除、按最旧淘汰、不误删非审计文件 |
| 队列满 | `TestQueueOverflowDropsWithoutBlocking`（-race） | 不阻塞、dropped 递增 |
| 并发写 | `go test -race ./internal/audit -run TestConcurrentWrites` | 行数一致无半行 |
| 故障降级 | `TestWriteFailureDegradesGracefully` | 请求成功、指标递增 |
| SSE 单事件 | `TestSSEOneFinalEvent` / `TestSSEAbortRecordsFinalEvent` | 单请求一条最终事件，断连也记录 |
| 安全独立 | `TestSecurityGatesIndependentOfAudit` | 审计故障下拦截仍生效 |
| 无凭证泄露 | `TestNoCredentialsInAuditOutput` | 落盘无 API Key/Authorization/Cookie/私钥 |
| 读取兼容 | `TestLogReaderParsesNewEvents` + `./gateway audit-inspect` | 新事件可解析、多分片可读 |
| 全量回归 | `make verify`（WSL Ubuntu-24.04） | 通过 |

## 实施步骤

1. [x] 裁决开放问题（见评审报告第六节），更新设计文档与 ADR 状态（已完成 2026-12-13，ADR 转 Accepted）。
2. [ ] 配置与 schema：新增 mode/content_policy/retention/total/file/queue/limit 等字段，默认值与校验。
3. [ ] 审计事件契约与脱敏/摘要管线（先脱敏后截断、JSON 完整上限）。
4. [ ] 有界异步队列 + 轮转/TTL/容量清理（启动 + 惰性）。
5. [ ] SSE 单事件聚合（有界、不缓存完整响应）。
6. [ ] 指标六项接入与失败可观测。
7. [ ] 安全修复：PII/凭证零明文、加密覆盖与失败不降级、拦截先于落盘、Dashboard 鉴权与脱敏。
8. [ ] 读取端多分片/分页；同步 README 与示例配置。
9. [ ] 测试补齐并按 G2/G3 执行门禁。

## 验收

- [ ] 四模式与默认 summary 正确（或按人工裁决调整）。
- [ ] 默认不含完整 Prompt/Response；prefix 先脱敏后截断 ≤256B 且 UTF-8 完整。
- [ ] PII/凭证零明文；加密失败不写明文；reject 请求不先落明文。
- [ ] 48h/100MiB/10MiB/1h/5min 生命周期默认生效，清理不误删、不破坏活跃文件。
- [ ] 队列 1024、满丢弃可观测；六指标在 `/metrics` 可见。
- [ ] SSE 单请求一条最终事件，断连/失败也记录。
- [ ] 审计故障不影响主链路与安全拦截。
- [ ] `make verify` 与 G2/G3 脚本通过（禁止手写 PASS）。

## 回滚方案

- 配置均有默认值，`off` 等价旧 `enabled:false` 可一键停写。
- JSONL 使用 `omitempty` 增量字段，旧 reader 可解析新文件。
- 分片保留活跃文件为原路径；不可逆部分：已删除过期数据不可恢复，旧版本不理解“已裁剪”语义。

## 门禁记录

| 门禁 | 结果 | 证据 | 时间 |
|---|---|---|---|
| G1 | | | |
| G2 | | | |
| G3 | | | |
| G4 | | | |

## 决策记录（人工裁决 2026-12-13）

用户裁决：**全部采纳推荐**（Q1–Q10 均选 A）。来源：评审报告 `knowledge/reviews/2026-12-13-audit-lightweight-multi-agent-review.md` 第六节。

| # | 议题 | 裁决 |
|---|---|---|
| Q1 | 默认审计模式 | 由 off 改为 **summary**（升级即写盘，需发布说明） |
| Q2 | 后台消费者协程 | 允许受控、有界、随 Close 退出的消费者协程 |
| Q3 | 4KiB 与 full | 全模式统一 4KiB，full 为“脱敏后更长前缀” |
| Q4 | SSE 读取口径 | 本次同步改造 audit-inspect 与 Dashboard 聚合 |
| Q5 | PIIMatches 明文 | 本次强制移除明文（只留类型/计数/位置或脱敏值） |
| Q6 | full 到期语义 | 绝对到期时间持久化、重启不续期、历史按 48h 自然淘汰 |
| Q7 | 分片命名/匹配 | 文件名内嵌时间戳 + 目录内按名排序删除 |
| Q8 | 读取端多分片 | 本次同步支持多分片/分页读取 |
| Q9 | 指标命名 | 沿用 `ai_gateway_audit_*` |
| Q10 | 审计目录不可用 | 运行期降级 + 告警；配置非法仍 fail-fast |

## 人工确认

<!-- G1 门禁读取此字段；由真实用户填写，Agent 不得代填 -->
人工确认：用户 2026-12-13：同意全部采纳推荐（Q1–Q10=A）

## 发布授权

不适用（本任务不发布，发布另立任务）

## 状态

Ready for G1（开放问题已裁决；待用户填写「人工确认」字段后跑门禁）

## 验证记录

<!-- 记录真实执行的命令、环境、结果。禁止预填 -->
- 2026-12-13：创建任务（orchestrator）。依据多智能体只读验证报告，尚未执行任何实现或测试。
