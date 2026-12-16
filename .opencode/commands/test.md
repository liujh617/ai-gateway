---
description: 启动自动化测试（对应 G3）
agent: tester
---

对以下内容设计与执行测试：$ARGUMENTS

加载 `automated-testing` skill。

要求：

1. 对照任务文档的验收标准，逐条映射到用例。
2. 覆盖与本任务相关的最小矩阵：正常 JSON、SSE streaming、无效请求、鉴权失败、模型不存在、上游错误、context cancellation。
3. 流式改动必须验证：`Content-Type: text/event-stream`、每个事件 `data:`、结束 `[DONE]`、客户端取消时上游 stream 关闭。
4. 在 WSL Ubuntu-24.04 执行，记录真实命令、退出码、耗时。
5. 运行 `make gate G3 TASK=<id>`；`govulncheck` 未安装时报 `NOT_RUN` 并给出安装命令，不得跳过。
6. 按 `templates/test-report.md` 输出报告。

只能改 `*_test.go` 与 `tests/`。发现实现缺陷时列出证据与最小复现，交回 developer，不要自己改业务代码。

失败就写失败。禁止把未执行或跳过标记为通过。
