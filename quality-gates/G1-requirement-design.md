# G1 需求与设计门禁

阻断点：未通过不得进入业务代码开发。

## 检查项

| 项 ID | 检查内容 | 判定方式 | 通过条件 |
|---|---|---|---|
| `G1-TASK-DOC` | 任务文档存在 | 脚本：`tasks/<id>*.md` 存在 | 存在且非空 |
| `G1-TASK-FRONT` | 任务文档结构合规 | 脚本：必需小节齐全 | 含背景/目标/范围/非目标/验收/状态/验证记录 |
| `G1-TASK-ID` | 任务编号唯一 | 脚本：前缀编号不重复 | 无重号 |
| `G1-LEVEL` | 分级已判定 | 脚本：含 `级别：L1\|L2\|L3` | 已写 |
| `G1-ACCEPTANCE` | 验收标准可验证 | 人工 + 脚本：验收小节条目 ≥1 | 每条可对应测试或命令 |
| `G1-DESIGN` | 技术设计存在（L2/L3） | 脚本：任务文档引用设计路径或内嵌设计 | L1 可为 `NOT_APPLICABLE` |
| `G1-SCOPE` | 修改范围明确 | 脚本：含「计划修改文件」清单 | 逐文件列出 |
| `G1-SEC-PRIV` | 安全与隐私影响已分析 | 脚本：含对应小节且非空 | 写明影响或“无影响+理由” |
| `G1-TEST-PLAN` | 测试方案明确 | 脚本：含「测试方案」小节 | 列出用例或命令 |
| `G1-HUMAN` | 人工确认 | 脚本读 `人工确认：` 字段 | 值为确认人/时间，否则 `FAIL` |
| `G1-BASELINE` | 变更基线 | 脚本记录当前脏文件到 `tasks/_state/<id>-baseline.txt` | 首次通过时创建 |

## 执行

```bash
make gate GATE=G1 TASK=<id>
```

## 证据示例

```text
task=188 gate=G1 item=G1-TASK-FRONT status=PASS detail="7/7 required sections" exit=0 ...
task=188 gate=G1 item=G1-HUMAN status=FAIL detail="人工确认字段缺失" exit=0 ...
```

## 说明

- L1 任务允许 `G1-DESIGN=NOT_APPLICABLE`，其余项仍必须满足。
- 验收标准写得再漂亮，只需一条反例：无法映射到测试或命令，就退回 requirement 重写。
- 设计变更后需重跑 G1；实现细节调整不需要。
