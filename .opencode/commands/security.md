---
description: 启动安全审查 SOP（SOP-003）
agent: security-reviewer
---

执行安全审查：$ARGUMENTS

按 `sop/security-review.md` 的 12 项检查表逐项核对，加载 `security-review` 与 `audit-privacy-review` skill。

必查重点：

- 密钥：配置、日志、审计、错误响应、示例文件、仓库历史。
- 鉴权：公开路径清单、凭据为空时的行为、常量时间比较、handler 自鉴权。
- SSRF：`base_url`、intent sidecar endpoint、重定向、内网与云元数据地址。
- 审计与隐私：默认记录内容、脱敏是否先于截断、48h/100MiB 目标、失败降级是否静默、PII 明文是否被复制进审计。
- 资源耗尽：请求/响应体、SSE 单行与单事件、连接数、队列长度上限。
- 依赖：`go.mod` 变更与 `govulncheck`。

输出按 `templates/security-review.md`：等级、触发条件、影响范围、证据、修复建议、验证方式、是否阻断。

只读审查，不改任何文件。已知的 High 项（Dashboard 无鉴权、base_url 无 SSRF 防护、PII 明文入审计）要单独确认是否被本次变更扩大。
