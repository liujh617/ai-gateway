# 质量门禁

质量门禁不是提示词，是**可重复执行的检查 + 可追溯的证据**。凡是能用程序判断的，一律用脚本判断；脚本判断不了的，留人工确认字段，并把“未确认”也视为未通过。

## 门禁与阻断点

| 门禁 | 名称 | 阻断的下一阶段 | 文档 |
|---|---|---|---|
| G1 | 需求与设计 | 业务代码开发 | [G1-requirement-design.md](G1-requirement-design.md) |
| G2 | 代码质量 | 合并与测试验收 | [G2-code-quality.md](G2-code-quality.md) |
| G3 | 测试与安全 | 交付与发布 | [G3-testing-security.md](G3-testing-security.md) |
| G4 | 发布 | 生产部署 | [G4-release.md](G4-release.md) |

## 执行方式

```bash
make gate GATE=G1 TASK=<id>
make gate GATE=G2 TASK=<id>
make gate GATE=G3 TASK=<id>
make gate GATE=G4 TASK=<id>
```

等价于：

```bash
bash scripts/gates/gate.sh G2 <id>
```

统一输出字段：

```text
task=<id> gate=<G1|G2|G3|G4> item=<ITEM-ID> status=<PASS|FAIL|NOT_RUN|NOT_APPLICABLE> \
  detail="<证据摘要>" exit=<退出码> time=<RFC3339 UTC> commit=<short sha>
```

- 结果同时写入 `tasks/_state/<id>-<gate>.md`，供 `/status` 断点恢复。
- `commit` 用于让证据与代码版本绑定；代码实质变更后旧证据自动失效，必须重跑。

## 状态语义

| 状态 | 含义 | 对门禁的影响 |
|---|---|---|
| `PASS` | 已执行且通过 | 不阻断 |
| `FAIL` | 已执行且失败 | 阻断 |
| `NOT_RUN` | 应执行但未执行（工具缺失、跳过） | **阻断**，不得当作通过 |
| `NOT_APPLICABLE` | 明确不适用，且给出了理由 | 不阻断 |

门禁整体结论：任一 `FAIL` 或 `NOT_RUN` → 门禁 `FAIL`。

## 强制规则

1. 禁止手写门禁结果；报告必须由脚本生成。
2. 禁止把 `NOT_RUN` 改写成 `PASS`；工具未安装时按 G3/G4 的安装说明处理。
3. 禁止 Agent 修改 `scripts/gates/*`、`quality-gates/*` 来放宽检查；相关修改需要人工确认（见 `opencode.jsonc` 权限）。
4. 人工批准必须是真实用户的明确表态，Agent 不得代填、不得引用历史同意。
5. 门禁 `FAIL` 时退回对应 Agent（G1→requirement/architect，G2→developer，G3→tester/developer，G4→release）。

## 与既有资产的关系

- G3 直接复用 `make verify` 与既有 `make smoke*`，不另建测试体系。
- G4 直接复用 `make release-check` 与 `make docker-build`。
- 已有任务文档（`tasks/NNN-*.md`）不强制回改；新任务使用 [templates/task.md](../templates/task.md)。
