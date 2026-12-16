# AGENTS.md

本文件为参与 `open-ai-gateway` 的 coding agent 和自动化协作者提供工程约束。

## 项目方向

这是一个基于 Go 的 OpenAI-compatible API 代理。优先实现小而清晰的网关核心，而不是一次性覆盖全部 OpenAI API。

当前推进顺序：

1. 完成项目说明和兼容契约。
2. 完成架构概览。
3. 实现 `/v1/chat/completions`。
4. 增加 provider adapter 和集成测试。
5. 扩展 `/v1/models`、embeddings、限流和观测能力。

## 编码原则

- 优先使用 Go 标准库。
- HTTP server 默认使用 `net/http`。
- JSON 默认使用 `encoding/json`。
- 使用 `context.Context` 贯穿请求、上游调用和流式响应。
- 保持 handler、compat、router、provider 的边界清晰。
- 不在 handler 中写 provider 专属逻辑。
- 不在 provider adapter 中写外部 API 鉴权逻辑。

## 文档同步

涉及外部 API 契约的变更，必须同步更新：

- [openai-compatible-proxy-spec.md](openai-compatible-proxy-spec.md)
- [architecture/overview.md](architecture/overview.md)
- 相关 task 文档
- 必要时新增或更新 ADR

## 测试要求

标准测试与验证环境是 WSL 中的 `Ubuntu-24.04`。除非用户明确要求，最终验证命令必须在该环境中执行。

推荐命令格式：

```powershell
wsl.exe -d Ubuntu-24.04 --cd /mnt/e/code/open-ai-gateway -- bash -lc "<command>"
```

详细约定见 [Testing Environment](docs/testing-environment.md)。

优先使用 `make verify` 作为完整验证入口；服务级本地验证流程见 [Local Verification](docs/local-verification.md)。

新增行为至少覆盖：

- 正常 JSON 响应。
- SSE streaming 响应。
- 无效请求。
- 鉴权失败。
- 模型不存在。
- 上游错误。
- context cancellation。

对流式响应的测试必须验证：

- `Content-Type: text/event-stream`。
- 每个事件使用 `data:`。
- 正常结束发送 `[DONE]`。
- 客户端取消时上游 stream 被关闭。

## 安全约束

- 不提交真实 API key。
- 不在日志中输出 Authorization header。
- 不默认记录完整 prompt 或 completion。
- provider API key 只从服务端配置读取。
- 示例配置使用明显的占位值。

## 风格约束

- 文档使用中文，保留必要英文协议名和字段名。
- Go package 命名保持短小、语义明确。
- 错误信息面向调用方时保持稳定，内部细节写入日志。
- 新增依赖前先确认标准库无法合理解决。

## 长期架构约束

以下约束是产品定位的一部分，不得以“实现方便”为由绕过。违反项应在设计阶段暴露，而不是在发布后解释。

1. 轻量：默认单进程、单二进制运行，不强制依赖 Redis、MySQL、PostgreSQL、消息队列或独立前端服务。
2. 易用：默认配置必须安全且可直接启动；一键部署（Docker 单镜像）保持可用。
3. 依赖：优先 Go 标准库与现有依赖。新增第三方依赖必须在技术设计中说明必要性、体积与替代方案。
4. 容量：所有缓存、队列、缓冲区、日志和存储必须具有明确上限（条数、字节数或时间），不允许“无限增长”。
5. 审计数据最小化：默认仅记录必要元数据与结构化摘要，默认不保存完整 Prompt 和 Response；可选脱敏文本开头必须先脱敏再截断，建议上限 256 字节。
6. 审计生命周期：目标保留期 48 小时，建议最大容量 100 MiB。当前实现与目标的差距记录在知识库，修复属于独立业务任务。
7. 密钥：禁止明文 API Key、密码、Token、Cookie、私钥落盘或进入日志、审计、知识库、仓库。
8. 审计失败不得影响正常代理链路，也不得使安全拦截策略失效；两类事件都必须可观测。
9. 改旧逻辑前先理解原设计原因：读实现、读测试、读 ADR 与任务文档，能说明“为什么这样写”后再动手。
10. 修改范围收敛：只改批准方案覆盖的文件；发现额外问题时记录为独立任务，不顺手重构、不顺手扩范围。

## 任务分级

SOP 根据风险分级执行，分级只减少文档量，不降低安全与测试要求。

- **L1 简单变更**：文档、注释、低风险配置文案。至少执行 `make verify` 与 G2 的密钥/范围检查。
- **L2 常规研发**：一般功能开发与问题修复。执行需求分析、影响分析、开发、审查与 G3 测试门禁。
- **L3 重大变更**：核心架构、安全策略、审计与隐私、API 兼容性、发布。执行完整 SOP、多 Agent 审查、人工授权与 G1–G4 全门禁。

## AI 研发基础设施

- SOP 全文见 [sop/README.md](sop/README.md)，质量门禁见 [quality-gates/README.md](quality-gates/README.md)。
- 研发任务使用 `tasks/NNN-slug.md`，模板见 [templates/task.md](templates/task.md)；证据与断点见 `tasks/_state/`（不入库）。
- 快捷入口：`/feature`、`/diagnose`、`/design`、`/review`、`/security`、`/test`、`/benchmark`、`/release`、`/knowledge`、`/sop-review`、`/status`。
- 门禁必须由脚本产出真实证据：`make gate GATE=G1|G2|G3|G4 TASK=<id>`。禁止手写 PASS，禁止把未执行的测试标记为通过。
- 门禁脚本、SOP 与 `opencode.jsonc` 属于质量基础设施，修改需要人工确认，不得由 Agent 自行放宽。

<!-- OPENWIKI:START -->

## OpenWiki

This repository has a generated `openwiki/` evidence index. It is optional just-in-time context, not required startup reading.

- Treat source code and tests as authoritative. A brief's unknowns and review items are verification gaps, not automatic requirements.
- Prefer the narrowest quiet validation that proves the changed behavior. Preserve complete failure output.

The scheduled OpenWiki GitHub Actions workflow refreshes the repository wiki. Do not hand-edit generated OpenWiki pages unless explicitly asked; prefer updating source code/docs and letting OpenWiki regenerate.

<!-- OPENWIKI:END -->
