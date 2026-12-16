# SOP-003 安全审查

适用：功能上线前安全评审、安全事件响应、周期性安全巡检、涉及鉴权/审计/上游配置的变更。

执行者：`security-reviewer`（只读）。开发 Agent 不得自审自己的安全改动。

## 检查表

| # | 检查项 | 关注点 |
|---|---|---|
| 1 | 密钥泄露 | 配置、代码、日志、审计、错误响应、仓库历史、示例文件 |
| 2 | 鉴权绕过 | 公开路径清单、空凭据行为、常量时间比较、handler 自鉴权 |
| 3 | 越权访问 | client 模型白名单、per-end-user 配额、Responses 按 client 隔离 |
| 4 | Prompt Injection | 系统提示词与用户输入边界、工具调用参数可信度 |
| 5 | SSRF | `base_url`、sidecar endpoint、重定向、内网与云元数据地址 |
| 6 | 敏感信息落盘 | 审计 body、PII 命中值、告警存储、临时文件、Dashboard 导出 |
| 7 | 日志注入 | 用户可控字段进入日志的编码与长度、header 注入 |
| 8 | 上游请求安全 | API key 传递方式、header 覆盖、超时与大小限制 |
| 9 | 管理接口控制 | Dashboard 鉴权、CORS、配置 CRUD 权限 |
| 10 | 工具与 MCP 风险 | 工具描述可信度、命令拼接、工作区外访问 |
| 11 | 依赖漏洞 | `go.mod` 变更、`govulncheck` 结果 |
| 12 | 资源耗尽 | 请求体/响应体/SSE 单行与单事件/连接数/队列长度上限 |

## 输出格式

每条发现必须包含：

```text
[等级] 标题
位置：<文件:行> 或 <模块>
触发条件：<如何被利用>
影响范围：<数据/权限/可用性>
证据：<代码片段或命令输出，脱敏>
修复建议：<最小且正确的改法>
验证方式：<如何确认已修复>
```

等级：`Critical`（可直接接管/大规模泄露）、`High`（越权或敏感数据落盘）、`Medium`（可观测泄露或可被放大）、`Low`（加固建议）。

只读审查，不边审边改。修复由 developer 在批准范围内执行，事后由 security-reviewer 复验。

## 当前基线（2026-12-13，只读审查结论，未修复）

以下为已确认的现状差距，属于独立业务任务，本 SOP 建设阶段只登记不改代码。修复前不得在文档或对外说明中声称已解决。

| 等级 | 发现 | 位置 | 影响 |
|---|---|---|---|
| High | Dashboard 管理面 `/api/v1/*` 无鉴权，配置 CRUD（provider/audit）与读日志同挂，CORS 为 `*` | `cmd/gateway/main.go`、`internal/dashboard/api.go`、`config_api.go` | 本机以外暴露即可被改配置、读审计 |
| High | `base_url` 无 SSRF 防护：仅校验 scheme/host/无 query，不拦截内网/回环/云元数据，无 DNS 后校验与重定向限制；intent sidecar endpoint 仅校验非空 | `internal/upstreamurl/base_url.go`、`intent_detection_config.go` | 配置可控时指向内网服务；与上一条叠加构成实际利用链 |
| High | PII 检测把命中明文写入审计事件（`PIIMatch.Value`），`RedactPII()` 在生产链路零调用，`log_pii/redact_pii` 配置未被读取 | `internal/audit/pii_auditor.go`、`pii_detector.go`、`pii_detection_config.go` | 检测反而扩大敏感数据落盘面 |
| Medium | 鉴权 fail-open：凭据列表为空时放行；`/metrics` 未鉴权公开；`/v1/messages`、`/v1/realtime` 依赖 handler 自鉴权且 Anthropic 用非常量时间比较 | `internal/middleware/auth.go`、`routes/routes.go`、`anthropic_proxy.go` | 部署误配即匿名可用 |
| Medium | 审计加密失败降级为明文落盘（仅 Debug 日志） | `internal/audit/audit.go` | 加密不可用时静默失去保护 |
| Medium | 告警存储轮转文件永不删除、无总量上限、文件权限 0644（审计为 0600） | `internal/alert/storage.go` | 磁盘与敏感数据长期累积 |
| Low | 安全响应头仅 `X-Content-Type-Options: nosniff`，无 CSP/HSTS | `internal/middleware/security_headers.go` | 缺少纵深防御 |

## 审计与隐私专项（L3 必查）

对照 [AGENTS.md](../AGENTS.md) 的长期约束逐项核对：

1. 默认是否只记元数据与结构化摘要，是否默认保存完整 Prompt/Response。
2. 脱敏是否先于截断；截断上限是否为 256 字节量级。
3. 保留期是否 48 小时、容量是否 100 MiB 量级，是否可配置且默认生效。
4. API Key / 密码 / Token / Cookie / 私钥是否可能进入任何落盘通道。
5. 审计异常是否影响代理链路；安全拦截是否依赖审计可用性。
6. 所有落盘数据是否都有生命周期与容量上限。

任一项不满足时，结论为“不符合目标约束”，并给出改造建议；不得用“默认关闭”作为唯一缓解而不记录。

## 通过标准

- 本次变更未引入新的 Critical/High 发现。
- 既有 High 发现未因变更而扩大影响面。
- 依赖漏洞扫描结果为已通过或已记录风险接受（需人工批准）。
- 审查结论、证据与复验结果写入任务文档。

## 禁止行为

- 开发 Agent 自审自己的安全改动。
- 只写“已检查，无问题”而不给证据。
- 把已知 High 发现描述为“可接受风险”而不经人工批准。
- 为通过审查而删除日志、关闭检测或放宽限制。
