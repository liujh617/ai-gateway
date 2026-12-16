# G2 代码质量门禁

阻断点：未通过不得进入测试验收与合并。

## 检查项

| 项 ID | 检查内容 | 判定方式 | 通过条件 |
|---|---|---|---|
| `G2-FMT` | 格式 | `gofmt -l cmd internal` | 输出为空 |
| `G2-VET` | 静态检查 | `go vet ./...` | 退出码 0 |
| `G2-SCOPE` | 修改范围 | 对比 `git status` 与任务授权清单 + 基线快照 | 无越界文件 |
| `G2-SECRET` | 密钥特征 | `scripts/gates/check-secret.sh` | 无命中 |
| `G2-DEPS` | 依赖变更 | 对比 `go.mod`/`go.sum` 变更 | 未变更，或设计已说明必要性 |
| `G2-TESTS` | 测试支撑 | 业务 `.go` 变更时检查测试变更 | 有测试变更，或任务文档写明豁免并人工确认 |
| `G2-BUILD` | 可编译 | `go build ./...` | 退出码 0 |

## 执行

```bash
make gate GATE=G2 TASK=<id>
```

## 范围判定

- 授权清单来自任务文档的「计划修改文件」小节（支持 glob）。
- 基线来自 `tasks/_state/<id>-baseline.txt`，由 G1 首次通过时记录。
- 越界文件（不在授权清单且非基线内）→ `G2-SCOPE=FAIL`，并在 detail 中列出。
- 元数据文件（`tasks/_state/**`）不计入范围。

## 密钥检查覆盖

- 高置信特征：`sk-`、`AKIA`、`ghp_`、`xox[baprs]-`、PEM 私钥头、`Bearer <长串>`。
- 项目真实配置文件名：`config.json` 不得被跟踪（`.gitignore` 已覆盖，脚本复核）。
- 审计产物：`audit/**`、`*.jsonl` 不得被跟踪。
- 占位符白名单：`test-gateway-key`、`<your-key>`、`example`、`changeme` 等。

## 说明

- `make fmt` 会改写文件；G2 用只检查不改写的 `make fmt-check`。
- 依赖变更一律需要人工确认，不仅看测试是否通过。
- 本门禁不替代代码审查；`/review` 由非作者 Agent 执行，关注正确性、边界与回归风险。
