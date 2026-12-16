---
description: 启动问题诊断 SOP（SOP-002）
agent: orchestrator
---

按 `sop/issue-diagnosis.md` 诊断问题。现象：$ARGUMENTS

要求：

1. 先把现象写成可验证描述：条件、预期、实际、版本/commit、环境。
2. 收集只读证据：访问日志、`/metrics`、trace、审计摘要（用 audit-inspect，不导出完整 body）。
3. 沿 `routes → middleware → api → compat → router → provider → upstream` 读实际代码，不凭印象。
4. 列出根因假设，每条写清“如果成立应观察到什么”和最小验证方法。区分事实/假设/结论。
5. 根因未确认前禁止大范围修改。
6. 根因确认后给出最小修复方案与修改范围，再交 `developer` 修复，`tester` 回归，`make gate G2` 与 `G3`。
7. 按 `templates/issue-analysis.md` 输出分析记录，值得复用的写入 `knowledge/troubleshooting/`。

停下等待我确认的节点：根因结论、修复方案与范围、需要触碰审计/鉴权/契约时。

不要用增加日志或忽略错误代替定位，不要删除失败测试。
