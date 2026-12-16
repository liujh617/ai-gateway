---
description: 检查并改进 SOP 自身（SOP-006）
agent: orchestrator
---

按 `sop/sop-maintenance.md` 复盘当前研发流程：$ARGUMENTS

检查：

1. 是否有重复人工步骤可以脚本化或进模板。
2. 是否出现新的一类工作需要新 Skill。
3. 是否有知识只存在于对话，需要写入 `knowledge/`。
4. 是否漏检了本应拦住的缺陷（补测试还是补门禁）。
5. 是否存在永远 PASS 或永远 NOT_RUN 的空转门禁项。
6. 是否有步骤被反复跳过（说明太贵或不清楚）。
7. 任务分级判断是否准确，L1 是否被滥用。

输出：问题清单 + 具体改法 + 影响评估。

改 SOP 视为基础设施变更：必须更新 `sop/VERSION` 与 `sop/README.md` 变更记录；降低任何门禁标准必须由我批准。不要自行放宽检查。
