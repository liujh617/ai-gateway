# G4 发布门禁

阻断点：未通过不得部署任何共享或生产环境。

## 检查项

| 项 ID | 检查内容 | 判定方式 | 通过条件 |
|---|---|---|---|
| `G4-PRIOR` | 前序门禁 | 读取 `tasks/_state/<id>-G1..G3.md` | 全部 PASS 且 `commit` 与 HEAD 一致 |
| `G4-VERIFY` | 完整回归 | `make verify` | 退出码 0 |
| `G4-RELEASE-CHECK` | 发布自检 | `make release-check` | 退出码 0 |
| `G4-BUILD` | 二进制构建 | `make build VERSION=<v>` | 产物存在且版本正确 |
| `G4-IMAGE` | 镜像构建 | `make docker-build` | 退出码 0（Docker 不可用则 `NOT_RUN`） |
| `G4-BOOT` | 默认配置可启动 | 启动二进制 + `/healthz`、`/readyz` | 均 200 |
| `G4-VERSION` | 版本注入 | `GET /version` | 版本/commit/build_time 与本次一致 |
| `G4-ROLLBACK` | 回滚方案 | 任务文档含「回滚方案」小节 | 写明步骤且可执行 |
| `G4-HUMAN` | 人工授权 | 任务文档 `发布授权：` 字段 | 确认人/时间；否则 `FAIL` |

## 执行

```bash
make gate GATE=G4 TASK=<id> VERSION=<x.y.z>
```

## 证据要求

- 每条产出实际命令、退出码、时间、commit。
- `G4-IMAGE` 需要提供镜像 tag；`G4-BOOT` 需要提供探测输出。
- `G4-HUMAN` 必须由真实用户填写。Agent 不得代填，也不得引用“之前的同意”。

## 发布前人工确认清单

1. 变更清单与 CHANGELOG 一致。
2. 对外契约变化已同步 spec 与 architecture。
3. 无未处理的 High 安全问题。
4. 回滚方案可执行，且已说明不可逆部分。
5. 目标环境、镜像 tag、发布窗口已确认。

## 说明

- G4 前序门禁的 commit 不一致时直接 FAIL：代码变了，证据就失效。
- `VERSION=dev` 或 `COMMIT=unknown` 的产物不得发布。
- 推镜像、打 tag、部署生产一律由人工执行或显式授权；`opencode.jsonc` 已禁止 Agent 推送。
