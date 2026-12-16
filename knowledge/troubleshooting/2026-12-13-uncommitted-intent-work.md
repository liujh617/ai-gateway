# 问题：功能已完成但整批未入库

- 发现日期：2026-12-13
- 影响范围：intent-detection 全功能、Dashboard 静态资源、部分文档
- 状态：已确认，待 owner 决策

## 现象

`tasks/187-intent-detection.md` 状态为 `Done`，且写有详细的侧车冒烟、enforce 拦截、fail_open 验证记录。但对应实现与文档全部处于未跟踪状态：

```text
?? internal/audit/intent_client.go
?? internal/audit/intent_client_test.go
?? internal/audit/intent_policy.go
?? internal/audit/intent_policy_test.go
?? internal/config/intent_detection_config.go
?? internal/config/intent_detection_config_test.go
?? internal/dashboard/static.go
?? internal/dashboard/static_test.go
?? internal/dashboard/web/
?? internal/api/intent_detection_test.go
?? docs/superpowers/specs/2026-09-12-intent-detection-design.md
?? docs/superpowers/plans/2026-09-12-intent-detection.md
?? tasks/187-intent-detection.md
```

同时 `cmd/gateway/main.go`、`internal/api/*`、`internal/audit/audit.go` 等已跟踪文件带有未提交修改（+567/−24），与该功能耦合。

## 影响

- 在干净 checkout 上构建会失败或行为不一致（`main.go` 已引用 intent 相关符号）。
- 任务状态“Done”与仓库事实不一致，会误导后续 Agent 与门禁判断。
- 审计字段 `intent_detection` 已在事件结构中，但来源实现未入库。

## 判定方法

```bash
git status --porcelain
git ls-files internal/audit | grep intent   # 预期为空，证明未跟踪
```

## 处理建议

1. 由该功能 owner 决定：整批提交，或回退 `main.go` 引用后暂缓。
2. 提交前必须让 `make verify` 在干净工作区通过。
3. 门禁侧已增加「完成 ≠ 已提交」检查项：G2 的 `G2-SCOPE` 会把未在授权清单内的文件列为越界，避免同类情况静默通过。
4. 任务文档状态应改为 `Done (未提交)` 或 `In Review`，直到入库。

## 教训

- “验证通过”只说明行为正确，不代表交付完成。
- 任务状态必须与 Git 事实绑定；`make gate` 输出携带 commit 就是为了这个。
