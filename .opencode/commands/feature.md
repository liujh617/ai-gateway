---
description: 启动需求开发 SOP（SOP-001）
agent: orchestrator
---

按 `sop/feature-development.md` 启动需求开发。需求：$ARGUMENTS

执行顺序：

1. 判定级别 L1/L2/L3，说明理由；涉及审计隐私、鉴权、API 契约、部署架构一律 L3。
2. 在 `tasks/` 分配编号（取现有最大编号 + 1，禁止重号），用 `templates/task.md` 建任务文档。
3. 调用 `requirement` 子代理做需求分析与验收标准（加载 `requirement-analysis` skill）。
4. 调用 `architect` 子代理做技术设计与影响分析（加载 `architecture-design` skill），列出「计划修改文件」。
5. 运行 `make gate G1 TASK=<id>`。G1 未通过则停止，说明缺什么。
6. G1 通过后调用 `developer` 实现（加载 `go-development` skill），随后 `make gate G2 TASK=<id>`。
7. 调用 `tester` 独立验证（加载 `automated-testing` skill），随后 `make gate G3 TASK=<id>`。
8. 收尾：更新任务文档、同步 spec/architecture 文档、按需写知识条目。

停下等待我确认的节点：G1 通过后、需要扩大修改范围时、需要改 API 契约时、需要提交代码时。

不要修改批准范围外的文件，不要执行 git commit / git push。
