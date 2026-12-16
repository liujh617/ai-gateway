# open-ai-gateway 研发 SOP

本目录是项目唯一的研发流程定义。Agent、脚本、门禁与模板都以这里为准；与本文档冲突的提示词以本文档为准。

核心理念：**把规矩写进代码，把验证做成看得见的结果。**

## 适用对象

- 人类研发者：按 SOP 推进任务，在授权节点做决定。
- AI Agent：通过 `.opencode/commands/*` 进入 SOP，通过 `.opencode/skills/*` 加载专业方法。
- 自动化脚本与 CI：复用同一套门禁，不维护第二套标准。

## 文件索引

| 文件 | 用途 |
|---|---|
| [feature-development.md](feature-development.md) | SOP-001 需求开发 |
| [issue-diagnosis.md](issue-diagnosis.md) | SOP-002 问题诊断 |
| [security-review.md](security-review.md) | SOP-003 安全审查 |
| [release-management.md](release-management.md) | SOP-004 版本发布 |
| [architecture-change.md](architecture-change.md) | SOP-005 架构变更 |
| [sop-maintenance.md](sop-maintenance.md) | SOP-006 持续改进 |
| [VERSION](VERSION) | SOP 版本号 |

配套资产：

- 质量门禁：[../quality-gates/](../quality-gates/)
- 文档模板：[../templates/](../templates/)
- 项目知识库：[../knowledge/](../knowledge/)
- 门禁脚本：[../scripts/gates/](../scripts/gates/)
- 任务文档：[../tasks/](../tasks/)

## 快速入口

| 命令 | SOP | 主要 Agent |
|---|---|---|
| `/feature` | SOP-001 | orchestrator → requirement → architect → developer → tester |
| `/diagnose` | SOP-002 | orchestrator → developer |
| `/design` | SOP-005 | architect |
| `/review` | G2 | orchestrator（非作者审查） |
| `/security` | SOP-003 | security-reviewer |
| `/test` | G3 | tester |
| `/benchmark` | G3 | tester |
| `/release` | SOP-004 | release |
| `/knowledge` | 知识沉淀 | architect |
| `/sop-review` | SOP-006 | orchestrator |
| `/status` | 断点恢复 | orchestrator |

## 任务分级

| 级别 | 适用范围 | 必做 |
|---|---|---|
| L1 | 文档、注释、低风险配置文案 | 模板化任务记录 + `make verify` + G2 密钥/范围检查 |
| L2 | 一般功能开发、问题修复 | 需求 + 影响分析 + 开发 + 审查 + G3 |
| L3 | 核心架构、安全策略、审计隐私、API 契约、发布 | 完整 SOP + 多 Agent 审查 + 人工授权 + G1–G4 |

分级只减少文档量，不降低安全与测试要求。分级由 orchestrator 在任务开始时判定并写入任务文档；判定有争议时取更高级别。

## 任务与状态

- 任务文档：`tasks/NNN-slug.md`，使用 [templates/task.md](../templates/task.md)。
- 编号规则：三位零填充递增，新任务取 `tasks/` 当前最大编号 + 1；重号禁止。
- 状态与门禁证据：`tasks/_state/<NNN>-<slug>.md`，不入库。中断后 `/status` 只读该文件与任务文档即可恢复，不必重新全仓分析。
- 一个任务一个 owner Agent。跨 Agent 交接时把输入、输出、未完成项写入任务文档，不靠对话记忆。

## 强制规则

1. 业务逻辑变更必须有自动化测试支撑；没有测试的修改按未完成处理。
2. 禁止删除测试、降低断言、跳过用例来让门禁通过。
3. 禁止把未执行的命令写成已验证；证据必须包含命令、退出码、时间。
4. 根因未确认前不得大范围试探性修改。
5. 不得擅自扩大修改范围；额外发现写成独立任务。
6. 不得擅自 `git commit`、`git push`、打 tag 或部署生产；这些动作由人工授权。
7. 门禁结果为 FAIL 时退回对应 Agent，不允许“先合入再补”。
8. 代码实质变更后，既有门禁证据失效，必须重跑对应门禁。

## 门禁总览

| 门禁 | 名称 | 阻断条件 | 执行方式 |
|---|---|---|---|
| G1 | 需求与设计 | 需求/设计/范围/测试方案缺失 | `make gate GATE=G1 TASK=<id>` + 人工确认项 |
| G2 | 代码质量 | 格式、范围越界、密钥特征、无测试 | `make gate GATE=G2 TASK=<id>` |
| G3 | 测试与安全 | 测试/race/依赖漏洞未通过或未执行 | `make gate GATE=G3 TASK=<id>` |
| G4 | 发布 | 构建、镜像、启动、冒烟、回滚、授权任一缺失 | `make gate GATE=G4 TASK=<id>` |

门禁细节见 [../quality-gates/README.md](../quality-gates/README.md)。

## 版本管理

- 当前版本见 [VERSION](VERSION)，遵循语义化版本：`MAJOR.MINOR.PATCH`。
- 修改 SOP 视为基础设施变更：需要人工确认，并在 `VERSION` 与变更记录中体现。
- 降低任何门禁标准必须由人工批准并在变更记录中说明原因；Agent 不得自行放宽。

## 变更记录

| 日期 | 版本 | 变更 |
|---|---|---|
| 2026-12-13 | 1.0.0 | 建立首版 SOP、四个质量门禁、模板、知识库与门禁脚本；收敛并取代 `docs/sop.md`。 |
