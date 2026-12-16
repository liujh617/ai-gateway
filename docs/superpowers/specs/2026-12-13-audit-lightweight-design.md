# 设计输入：审计日志轻量化与保留期

- 任务：188（保留期设计）、189（轻量化实现）
- 关联需求：`docs/task00.md` 第五节（5.1–5.8）
- 关联 ADR：`docs/adr/0003-audit-lightweight-retention.md`（Accepted，2026-12-13）
- 关联验证报告：`knowledge/reviews/2026-12-13-audit-lightweight-multi-agent-review.md`
- 日期：2026-12-13
- 状态：Design（裁决已定 2026-12-13，待 G1 门禁）

> 本文件为 G1 设计输入。第六节「开放问题」已由用户 2026-12-13 裁决「全部采纳推荐（Q1–Q10 均选 A）」，ADR 已推进为 Accepted；本文为 Design，未经 G1 门禁批准，实现前仍须通过 G1。

---

## 0. 现状与设计动因（为什么这样改）

现有实现的关键路径与设计原因（文件级证据，详见 ADR Context）：

- `internal/audit/audit.go:41` `Event.Body json.RawMessage`：审计以「原始 body 透传」为中心设计，`request`/`response`/`stream_chunk` 事件直接落 `rawBody(req)` / `rawBody(resp)`（`internal/api/chat_completions.go:56/83`）。
- `internal/audit/audit.go:150-161` 同步写：`Record` 内持锁 `file.Write`，失败仅 `Debug`。设计原因是「审计是旁路，失败不阻断请求」，但代价是主链路承担写盘延迟且失败静默。
- `internal/audit/audit.go:164-185` 单文件轮转：`maxFileBytes>0` 时保留当前 + `.1` 两个文件。默认 `0` 即永不轮转（`internal/config/config.go:165-172/499-506`），无 TTL、无总量上限。
- `internal/audit/audit.go:132-142` 加密降级：加密失败「继续记录但标记未加密」，语义上是「审计可用性优先于保密」，但这与 AGENTS.md 约束 7（凭证不落盘）冲突，必须改为「失败即丢弃」。
- `internal/audit/pii_detector.go:41/166` `PIIMatch.Value` 存原始命中子串，`internal/audit/pii_auditor.go:129` 将其整体写入 `PIIMatches`，形成二次明文泄露源。
- `internal/api/chat_completions.go:55-63` 先 `audit.Record(requestEvent)` 后 `gateRejections`，被拦截请求的完整 body 已落盘。
- `internal/dashboard/log_reader.go:88-90` 读取端 512B **字节级**截断 body，无脱敏；`internal/dashboard/stats.go:243` 将 `log.Body` 原文作为 PII 样本回显；`internal/dashboard/api.go:65-78` 审计路由无鉴权中间件。
- `cmd/gateway/main.go:93-97` 审计装配失败 `os.Exit(1)`；`cmd/gateway/main.go:416` 生产用 `PIIAuditorRecorder` 在 `PIIActionReject` 下仍「始终记录」。
- `internal/audit/metrics_integration.go:111-148` 现仅有 `audit_logs_total / audit_log_size_bytes / audit_errors_total`，缺 task00 §5.8 六指标中的 `dropped / queue_depth / storage_bytes / cleanup_total`，命名前缀沿用 `ai_gateway_audit_*`（已裁决，见 §5 Q9）。

改造方向：把「旁路原样落盘」改造成「分层管线：模式裁剪 → 脱敏 → 摘要 → 上限 → 入队 → 加密落盘」，写入路径异步化、内容最小化、生命周期有界化。

---

## 1. 需求契约（可验证行为）

### 1.1 四模式行为表

| 模式 | 落盘内容 | 是否落 Body 原文 | 备注 |
|---|---|---|---|
| `off` | 不建文件、不落任何事件 | 否 | 等价旧 `enabled:false` |
| `metadata` | 仅默认字段清单（§1.2） | 否 | 无文本预览、无摘要 |
| `summary`（默认） | 元数据 + 本地规则结构化摘要（§1.4） | 否 | 默认模式 |
| `full` | 元数据 + 摘要 + 脱敏后文本预览（prefix，受 4KiB/256B 约束） | 仅脱敏后更长前缀 | 显式开启，到期回落 summary；语义为「脱敏后更长前缀」，非完整请求/响应 |

约束：`full` 必须脱敏、受全模式统一 4KiB 硬上限与容量限制、支持自动恢复默认模式；语义为「脱敏后更长前缀」，不再追求完整请求/响应；`mode_change` 事件记录 `full → summary` 回落（含时间戳、原因）。

### 1.2 默认字段清单（task00 §5.3）

请求时间、Request ID、Trace ID（存在时）、Client ID、Agent 类型（可识别时）、请求模型、实际调用模型、Provider、请求状态、错误分类、请求耗时、输入 Token 数、输出 Token 数、请求大小、响应大小、消息数量、工具调用名称及数量、安全检测结果、风险等级、安全拦截原因。

约束：无法获取的字段使用空值或省略（`omitempty`），**不伪造统计数据**。

### 1.3 默认禁止保存清单（task00 §5.4）

完整 System Prompt、完整历史对话、完整用户请求、完整 AI 响应、Reasoning Content、完整 Tools 定义、Tool Arguments、Tool Results、文件内容、源代码、HTTP 原始请求头。

补充（任何模式均禁止持久化明文）：API Key、Authorization、Access Token、密码、Cookie、私钥等凭证。

### 1.4 内容采集策略 none/prefix/summary 与 8 条 prefix 规则

| 策略 | 语义 |
|---|---|
| `none` | 不保存任何原始文本 |
| `prefix` | 保存脱敏后的有限文本开头 |
| `summary`（默认） | 保存规则生成的结构化摘要 |

摘要由本地规则生成：消息数量、工具名称、请求规模、安全风险标签等。**禁止默认调用外部 LLM 生成摘要。**

prefix 启用时 8 条规则（task00 §5.5）：
1. 优先提取**最新一条 user message**（不是整个 HTTP JSON）。
2. 不直接截取整个请求 JSON。
3. **先执行敏感信息检测及脱敏，再执行截断**。
4. 默认最多保留 **256 字节**。
5. 保证 **UTF-8 字符完整性**（不在多字节字符中间截断）。
6. **标记是否发生截断**（`truncated: true`）。
7. AI 响应预览**默认关闭**。
8. 无法可靠解析或脱敏时，**不保存文本预览**（弃存）。

### 1.5 SSE 7 条契约（task00 §5.6）

1. 默认禁止对每一个 SSE Chunk 单独生成审计日志（移除/禁用 `record_stream_chunks` 语义）。
2. 不允许为了审计缓存完整响应。
3. 使用有限内存进行增量统计（Token、消息数、字节数）。
4. 正常结束、请求失败、客户端断开时各生成**最终审计事件**（断开也记录）。
5. 保证单个请求默认只生成**一条最终请求审计记录**。
6. 独立安全事件允许单独记录，但必须避免重复记录与日志风暴。
7. 不影响 SSE 实时转发。

### 1.6 生命周期默认值表与规则（task00 §5.7）

| 配置项 | 默认值 |
|---|---|
| 审计模式 | `summary` |
| 日志保留周期 | 48 小时 |
| 最大审计存储容量 | 100 MiB |
| 单文件容量 | 10 MiB |
| 文件滚动周期 | 1 小时 |
| 清理检查周期 | 5 分钟 |
| 文本预览上限 | 256 字节 |
| 平均单条日志目标 | ≤ 2 KiB |
| 单条日志硬上限 | 4 KiB |
| 异步写入队列 | 1024 条 |
| 启动时清理 | 开启 |
| 退出时限时刷盘 | 开启 |

清理规则（时间/容量优先级与误差）：
- **先时间后容量**：先删除超过 48h 的记录；若仍超 100MiB，按**最旧优先**继续删除，直到回落 100MiB 以下。
- **不误删非审计文件**：清理只匹配「本审计路径派生出的分片」命名，不触碰目录内其它文件。
- **活跃文件最后处理**：正在写入的活跃文件不参与「最旧优先」删除排序，仅在无其它可删对象且仍超限时才处理。
- **重启恢复**：分片命名**文件名内嵌时间戳**，清理按目录内**文件名排序删除**（不依赖 mtime）；`full` 到期采用**绝对到期时间持久化、重启不续期**，重启后可恢复且不续期。
- **误差说明**：惰性清理（等价 5min）+ 分片粒度导致实际保留时间介于 48h 与 `48h + 5min + 单文件滚动周期` 之间；文档需明确此误差范围。

### 1.7 异步与异常矩阵（task00 §5.8）

| 异常 | 行为 | 可观测信号 |
|---|---|---|
| 队列满 | 丢弃当前事件，不阻塞 | `ai_gateway_audit_events_dropped_total` 递增 |
| 磁盘写满 | 丢弃事件，主链路继续 | `ai_gateway_audit_write_errors_total` 递增 |
| 文件写入失败 | 丢弃事件 | `ai_gateway_audit_write_errors_total` 递增 |
| 文件权限不足 | 丢弃事件 | `ai_gateway_audit_write_errors_total` 递增 |
| 并发写入 | 单消费者串行，行完整无半行 | 行数一致性 |
| 日志清理失败 | 保留文件，下次再试 | `ai_gateway_audit_cleanup_total` / 错误日志 |
| 进程异常退出 | 队列内未刷盘事件丢失（有界窗口） | 下次启动清理 + 日志 |
| 审计目录不可用（运行期） | 降级运行 + 告警，不阻塞主链路 | 运行日志 + 告警 |
| 配置非法（未知模式 / 加密密钥错误） | 启动 fail-fast（配置校验） | 启动日志 |

约束：审计异常**不阻塞**正常 AI 请求，也**不绕过**安全拦截策略；两类事件都必须可观测。

### 1.8 六指标语义（task00 §5.8）

| 指标 | 类型 | 语义 |
|---|---|---|
| `ai_gateway_audit_events_total` | Counter | 成功写入（含入队成功）事件总数 |
| `ai_gateway_audit_events_dropped_total` | Counter | 因队列满/超限/加密失败丢弃的事件总数 |
| `ai_gateway_audit_write_errors_total` | Counter | 写盘失败次数 |
| `ai_gateway_audit_queue_depth` | Gauge | 当前队列长度 |
| `ai_gateway_audit_storage_bytes` | Gauge | 审计目录当前总字节数 |
| `ai_gateway_audit_cleanup_total` | Counter | 清理删除的分片/字节数 |

命名前缀（已裁决）：沿用 `ai_gateway_audit_*`（在 `ai_gateway_` 命名空间下加 `audit_` 子前缀）。

---

## 2. 目标架构

### 2.1 分层管线

```text
调用方向：handler → compat → router → provider → upstream
审计插入点：handler 侧的 Recorder 接口调用（接口层不变，实现层重构）

Event(原始)
  → ①模式裁剪(mode)             off: 丢弃；metadata/summary/full: 保留元数据字段
  → ②脱敏(redact)               PII/凭证检测 → 替换为占位/位置，无明文
  → ③摘要(summary)              本地规则生成结构化摘要（summary/full）
  → ④上限(cap)                  字段级裁剪至 ≤4KiB，保持 JSON 完整
  → ⑤入队(enqueue)              有界队列(1024)，满则丢弃+计数
  → ⑥消费者协程：加密(敏感字段) → 分片滚动 → 落盘
                                 消费者随 Close() 退出并刷盘
```

**Recorder 接口层不变**：`Recorder{ Record(ctx, Event); Close() error }` 签名保持，`NoopRecorder` 仍用于 off 与不可用降级。改动集中在 `JSONLRecorder` 内部与 `Event` 字段增量，handler 侧仅调整「何时、以何内容」调用 `Record`（SSE 单事件化、拦截先于落盘）。

### 2.2 插入点

- `internal/audit`：新增脱敏/摘要管线（`redact*.go`、`summary*.go`、`sizing*.go`）、分片命名与清理（`rotation*.go`/`retention*.go`）、有界队列与消费者（`queue*.go`）、指标接入（改 `metrics_integration.go`）。
- `internal/api` 各 handler：仅改审计写入点（`chat_completions.go`、`completions.go`、`embeddings.go`、`responses*.go`、`realtime.go`、`anthropic_proxy.go`、`server.go` 中的 `s.audit.Record` 调用点），不触碰 compat/router/provider 逻辑。
- `internal/config` + `schema/config.schema.json`：新增配置项。
- `cmd/gateway/main.go`：装配（队列/消费者/清理/加密）、`audit-inspect` 多分片/分页读取。
- `internal/dashboard`：`log_reader.go`/`stats.go`/`api.go` 多分片/分页读取、读取端脱敏、鉴权。

### 2.3 配置 schema 草案

```jsonc
"audit": {
  "type": "object",
  "additionalProperties": false,   // 注意：需把下列新字段全部加入，否则校验失败
  "properties": {
    "mode": { "type": "string", "enum": ["off","metadata","summary","full"], "default": "summary" },
    "path": { "type": "string", "minLength": 1, "default": "audit/agent-trace.jsonl" },
    "content_policy": { "type": "string", "enum": ["none","prefix","summary"], "default": "summary" },
    "prefix_max_bytes": { "type": "integer", "minimum": 0, "maximum": 4096, "default": 256 },
    "retention": {
      "type": "object", "additionalProperties": false,
      "properties": {
        "ttl_hours": { "type": "integer", "minimum": 1, "default": 48 },
        "max_total_bytes": { "type": "integer", "minimum": 1048576, "default": 104857600 },
        "cleanup_interval_minutes": { "type": "integer", "minimum": 1, "default": 5 },
        "cleanup_on_start": { "type": "boolean", "default": true }
      }
    },
    "file": {
      "type": "object", "additionalProperties": false,
      "properties": {
        "max_bytes": { "type": "integer", "minimum": 1048576, "default": 10485760 },
        "rotate_interval_minutes": { "type": "integer", "minimum": 1, "default": 60 }
      }
    },
    "queue": {
      "type": "object", "additionalProperties": false,
      "properties": {
        "capacity": { "type": "integer", "minimum": 1, "default": 1024 },
        "max_event_bytes": { "type": "integer", "minimum": 512, "maximum": 65536, "default": 4096 },
        "target_avg_event_bytes": { "type": "integer", "minimum": 256, "default": 2048 }
      }
    },
    "full_mode": {
      "type": "object", "additionalProperties": false,
      "properties": {
        "ttl_hours": { "type": "integer", "minimum": 1, "default": 1 },
        "revert_to": { "type": "string", "enum": ["summary"], "default": "summary" }
      }
    },
    "encryption": { /* 保持现有 enabled/algorithm/key_env，语义改为“失败不降级明文” */ },
    "record_stream_chunks": { "type": "boolean", "default": false, "description": "废弃：由 SSE 单事件化取代，保留字段仅为兼容旧配置" }
  }
}
```

校验规则：
- `mode=full` 时 `full_mode.ttl_hours` 必填且 > 0；`full` 到期回落 `revert_to`（默认 summary）。到期语义为**绝对到期时间持久化、重启不续期**，过期后历史数据按 48h 自然淘汰。
- `content_policy=prefix` 时 `prefix_max_bytes` 生效；`prefix_max_bytes ≤ max_event_bytes`。
- `max_total_bytes` 必须 ≥ `file.max_bytes`（避免单个活跃文件超过总量上限的不可达状态）。
- 旧字段兼容：`enabled` 映射为 `mode`（`enabled:true → summary`，`enabled:false → off`，出现旧字段时以 `mode` 显式值为准并在配置自检提示弃用）；`max_file_bytes` 映射为 `file.max_bytes`。

同步项：`schema/config.schema.json`（`additionalProperties:false` 需新增全部字段）、示例配置、`README.md`、`openai-compatible-proxy-spec.md`（契约变化时）、`architecture/overview.md`。

### 2.4 分片命名与清理算法

命名（派生自活跃路径，便于「只匹配审计文件」）：
```text
audit/agent-trace.jsonl                 # 活跃文件（原路径，保持兼容）
audit/agent-trace.jsonl.<yyyyMMdd-HHmmss>   # 滚动产生的只读分片（按轮转时间命名）
```
- 活跃文件为**原路径**，保证旧 `audit-inspect` / Dashboard 单文件读取路径与冒烟脚本不破坏。
- 分片以「前缀 `agent-trace.jsonl.` + 时间戳」识别；清理**只匹配**该前缀，绝不 glob 整个目录，从而不误删非审计文件。

清理算法（启动 + 写路径惰性触发，触发间隔用上次清理时间戳判断，等价 5min）：
1. 枚举「审计分片」集合（精确前缀匹配），读取文件名内嵌时间戳与字节数。
2. 删除**文件名内嵌时间戳**早于 `now - ttl_hours` 的分片（时间维度，按文件名排序，不依赖 mtime）。
3. 若总字节（含活跃文件）仍 > `max_total_bytes`，按**文件名时间戳最旧优先**删除分片（容量维度）；**活跃文件最后处理**。
4. 每删一个更新 `ai_gateway_audit_cleanup_total` 与 `ai_gateway_audit_storage_bytes`。

### 2.5 SSE 有界聚合器

- 以 Request ID 为键维护一个**有界**的聚合表（容量 = 队列容量或独立上限，超出按 LRU 淘汰）。
- 聚合器只累计增量统计（消息数、Token 数、字节数、首个/最新文本片段），**不缓存完整响应**。
- 流结束/失败/断开时由聚合器产出一条最终事件进入管线。

---

## 3. 影响分析

| 维度 | 影响 | 处理 |
|---|---|---|
| `audit-inspect` | 单文件读取 → 需支持多分片/分页（已裁决，本次同步改造）；`auditInspectSummary.BodyBytes` 仍可解析新字段 | `cmd/gateway/main.go` 多分片/分页读取；新字段 `omitempty` 不破坏解析 |
| Dashboard `LogReader` | 512B 字节级截断 + 无脱敏；需改为结构化摘要 + 读取端脱敏 | `log_reader.go` 解析新事件、`stats.go` 移除 `Sample: log.Body` 明文 |
| 既有 JSONL 格式 | 新增字段 `omitempty` 增量；活跃文件路径不变 | 旧 reader 可解析新文件；`mode_change` 为新事件类型，旧 reader 忽略未知 `event` 值即可 |
| 配置 schema | `additionalProperties:false` 导致新增字段必须显式声明，否则校验失败 | 同步 `schema/config.schema.json` 全部新字段与默认值 |
| 性能（锁竞争） | 现状每事件持锁同步写盘；改造后消费者单协程串行写，请求路径仅入队（无锁或轻量锁） | 锁竞争从「主链路写盘锁」降为「入队操作」；写放大集中在消费者 |
| 性能（写放大） | 分片滚动 + 清理枚举带来额外文件 IO | 惰性触发 + 启动清理一次；滚动仅 10MiB/1h 触发 |
| 内存 | 新增队列(1024×≤4KiB≈4MiB 上限) + SSE 聚合器(有界) | 均有明确上限，见 ADR 容量小节 |
| 安全/隐私 | PII 明文、加密降级、拦截先于落盘、Dashboard 鉴权为本次修复重点 | 见第四节清单 |
| 可观测性 | 六指标接入，替换现有三指标命名 | `metrics_integration.go` 改造 |
| 部署 | 无新增依赖、无外部服务、目录权限 0700 | 单二进制/单镜像保持不变 |

---

## 4. 安全修复清单（必备）

| # | 修复项 | 证据（现状问题） | 目标 |
|---|---|---|---|
| 1 | PII 零明文 | `pii_detector.go:41/166` `Value` 存原文；`pii_auditor.go:129` 整体落盘 | `PIIMatches` **强制移除** `Value` 明文，仅保留 type/name/start/end/confidence 与计数；检测结果以类型+计数+位置或**脱敏值**表达，并纳入加密覆盖范围 |
| 2 | 加密失败不降级 | `audit.go:132-142` 失败继续写明文 | 加密失败**丢弃事件**并计数，绝不写明文 |
| 3 | 拦截先于落盘 | `chat_completions.go:55-63` 先 `Record` 后 `gateRejections` | 安全拦截判定先于审计落盘；reject 请求不先写明文 body |
| 4 | Dashboard 鉴权与读取端脱敏 | `api.go:65-78` 无鉴权；`stats.go:243` 明文回显 | 审计路由加独立鉴权中间件；只返回结构化摘要，不返回原文/明文样本 |
| 5 | 目录权限 0700 | `audit.go:100` `MkdirAll 0755` | 审计目录 `0700`（文件 `0600`） |
| 6 | 凭证零明文 | 全链路 | 落盘/日志/审计/知识库/仓库均不出现 API Key/Authorization/Cookie/私钥明文 |
| 7 | 加密覆盖敏感字段 | `audit.go:132` 仅覆盖 Body | 加密覆盖所有敏感字段（Body + 保留的任何文本预览 + 摘要中的敏感片段 + PII 命中脱敏值） |
| 8 | 审计故障不影响拦截 | `main.go:416` PII 拦截路径依赖审计记录器 | 安全拦截独立于审计可用性，审计故障下拦截仍生效 |
| 9 | 密钥语义一致 | `config.go:1026-1033` 32 字节 vs base64 解码不一致 | 统一为 base64 解码后 32 字节（`main.go:428-444` `loadEncryptionKey` 为准），配置自检校验 |
| 10 | 审计目录不可用策略 | `main.go:93-97` `os.Exit(1)` | 运行期降级 + 告警，不阻塞主链路；配置非法（未知模式 / 加密密钥错误）仍启动 fail-fast |

---

## 5. 已裁决（2026-12-13）

来源：评审报告第六节 10 项。用户 2026-12-13 裁决「全部采纳推荐」，Q1–Q10 均选 A，见任务 189「决策记录」。以下逐项记录选定方案（A）与对设计的落点。

| # | 议题 | 裁决（A） | 对设计的落点 |
|---|---|---|---|
| Q1 | 默认审计模式 | off → **summary**（升级即写盘，需发布说明） | §1.1/§2.3：默认 `mode=summary`；发布说明标注行为变更 |
| Q2 | 后台消费者协程 | 允许受控、有界、随 `Close()` 退出的消费者协程 | §2.1：单消费者协程，随 `Close()` 退出并刷盘，非常驻 ticker |
| Q3 | 4KiB 与 full | 全模式统一 4KiB；full = 「脱敏后更长前缀」 | §1.1/§2.1：`full` 不再追求完整请求/响应，语义为脱敏后更长前缀 |
| Q4 | SSE 读取口径 | 本次同步改造 audit-inspect 与 Dashboard 聚合口径 | §1.5/§3：读取端按最终事件聚合，单请求一条最终事件 |
| Q5 | PIIMatches 明文 | 本次强制移除明文（只留类型/计数/位置或脱敏值），纳入加密覆盖 | §4 #1/#7：`PIIMatches` 移除 `Value`，脱敏值纳入加密 |
| Q6 | full 到期语义 | 绝对到期时间持久化、重启不续期；历史按 48h 自然淘汰 | §1.6/§2.3：`full_mode.ttl_hours` 为绝对到期，持久化、不续期 |
| Q7 | 分片命名/匹配 | 文件名内嵌时间戳，目录内按文件名排序删除（不依赖 mtime） | §2.4：清理按文件名时间戳排序删除 |
| Q8 | 读取端多分片 | 本次同步支持多分片/分页读取 | §3/§6.1：`audit-inspect` 与 Dashboard 多分片/分页 |
| Q9 | 指标命名 | 沿用 `ai_gateway_audit_*` | §1.8：六指标前缀 `ai_gateway_audit_` |
| Q10 | 审计目录不可用 | 运行期降级 + 告警，不阻塞主链路；配置非法仍 fail-fast | §1.7/§4 #10：目录不可用降级；未知模式/密钥错误 fail-fast |

---

## 6. 测试方案与回滚

### 6.1 测试方案（引用任务 189 测试矩阵）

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
| 读取兼容 | `TestLogReaderParsesNewEvents` + `./gateway audit-inspect` | 新事件可解析、多分片/分页可读 |
| 全量回归 | `make verify`（WSL Ubuntu-24.04） | 通过 |

时间相关测试优先用可注入时钟 / 伪时钟，不真实等待 48h。

### 6.2 回滚

见 ADR「回滚」节：`mode: off` 等价旧 `enabled:false` 一键停写；JSONL `omitempty` 增量字段向后兼容；密钥仅环境变量读取。不可逆部分：已清理的过期/超容量数据不可恢复；旧二进制不识别「已裁剪/已脱敏」语义。

---

## 7. 不改什么（G2 范围门禁依据）

本设计**明确不触碰**以下内容，改动文件清单（见任务 189「计划修改文件」）之外的一律视为范围外：

- **不改 PII / 内容安全 / 意图检测的判定策略与阈值**：仅修复其落盘与取消路径，检测算法、正则、阈值、分类表不变。
- **不改 provider / router / compat 层**：不改 provider 接口、dialect、reasoning envelope、路由语义、compat 类型。
- **不引入外部存储与第三方依赖**：不引入 Redis/MySQL/PostgreSQL/消息队列/外部日志系统/新第三方库；所有新增能力用标准库 + 现有依赖实现。
- **不改变审计加密算法与密钥来源方式**：仍为 AES-256-GCM、密钥仍仅从环境变量读取；只修复失败降级语义与 base64 长度校验不一致。
- **不更换 JSONL 存储格式**：仅增字段与分片，不改格式本质。
- **不实现审计查询/设置管理界面**（属 task00 任务五）。
- **不顺手重构既有模块**：发现额外问题记录为独立任务建议（如 `NoopEncryptor` 名不符实、测试恒真断言等，见评审报告 tester 结论）。

---

## 附：改动文件清单（G2 范围门禁依据，与任务 189 一致）

- `internal/audit/audit.go`、`pii_auditor.go`、`content_safety_auditor.go`、`metrics_integration.go`、`encryption.go`、新增 `redact*.go`/`summary*.go`/`sizing*.go`/`queue*.go`/`retention*.go`/`rotation*.go`
- `internal/config/config.go`
- `schema/config.schema.json`
- `internal/api/{chat_completions,completions,embeddings,responses,responses_stream,responses_nonstream,realtime,anthropic_proxy,server}.go`
- `cmd/gateway/main.go`
- `internal/dashboard/{log_reader,stats,api}.go`
- 测试：`internal/audit/*_test.go`、`internal/api/*_test.go`、`internal/config/*_test.go`、`internal/dashboard/*_test.go`
