---
description: 查看当前研发任务、门禁状态与断点恢复入口
agent: orchestrator
---

报告当前研发状态：$ARGUMENTS

步骤：

1. 读 `tasks/_state/` 下的状态与门禁证据文件（`<id>-G1..G4.md`）；若指定了任务编号，只读该任务。
2. 读对应 `tasks/NNN-*.md` 的级别、状态、验收与验证记录。
3. 检查工作区：`git status --short`、当前分支、最近提交，确认证据里的 commit 是否仍是 HEAD。
4. 输出：

```text
任务：<NNN> <标题>
级别：L1|L2|L3
阶段：<需求/设计/G1/开发/G2/测试/G3/发布/G4/完成>
负责 Agent：<...>
门禁：G1=PASS G2=FAIL G3=NOT_RUN G4=NOT_RUN
阻塞：<...>
越界/风险：<...>
下一步：<具体动作 + 是否需要我确认>
```

5. 若门禁证据的 commit 与 HEAD 不一致，明确标注「证据已失效，需重跑」。

只读汇报，不要顺手修代码或改任务状态。
