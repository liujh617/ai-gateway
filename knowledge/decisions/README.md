# 架构决策索引

## 现有 ADR

| 编号 | 标题 | 状态 | 说明 |
|---|---|---|---|
| [0001](../../docs/adr/0001-go-openai-compatible-proxy.md) | Go + OpenAI 兼容代理 | Accepted | 语言与总体定位 |
| [0002](../../docs/adr/0002-codex-reasoning-dialect-bridge.md) | Codex reasoning dialect bridge | Accepted | reasoning 加密 envelope、dialect 注册、route pinning |
| - | [audit-encryption-design.md](../../docs/adr/audit-encryption-design.md) | 未编号 | 审计 body AES-256-GCM |
| - | [pii-detection-design.md](../../docs/adr/pii-detection-design.md) | 提议 | PII 检测 |

## 规范（新 ADR 必须遵守）

- 路径：`docs/adr/NNNN-<kebab-slug>.md`，编号连续，不复用。
- 必含：Status、Date、Context、Decision、Consequences、Alternatives（含被放弃方案与原因）。
- 模板：[templates/architecture-decision.md](../../templates/architecture-decision.md)。
- 状态取值：Proposed / Accepted / Superseded / Deprecated。

## 待补

- 现有未编号的 `audit-encryption-design.md`、`pii-detection-design.md` 应在后续任务中补编号并统一状态字段（不属本次基础设施范围）。
