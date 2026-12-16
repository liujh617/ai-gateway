# 190 - 修正文档 WSL 验证路径与实际工作目录不一致

- 级别：L1
- 负责 Agent：orchestrator
- 创建日期：2026-12-13

## 背景

`AGENTS.md`（及 `docs/testing-environment.md`、`docs/local-verification.md` 的示例命令）给出 WSL 验证路径 `/mnt/e/code/open-ai-gateway`。但该目录是 2026-07 的旧副本：`Makefile` 仅 1602 字节、无 `scripts/gates/gate.sh`，运行 `make gate` 报 `No rule to make target 'gate'`。

实际工作仓库为 `/mnt/e/code/ai-gateway`（= `E:\code\ai-gateway`，go module `open-ai-gateway`），脚本齐全且为当前代码。本任务仅澄清并修正文档路径，不改代码与门禁。

## 目标

- 统一文档中的 WSL 验证路径为实际可执行路径，或明确哪个目录是权威仓库。

## 范围

- 文档示例路径：`AGENTS.md`、`docs/testing-environment.md`、`docs/local-verification.md`。

## 非目标

- 不改代码、不改 `scripts/gates/*`、不动 `/mnt/e/code/open-ai-gateway` 旧目录。

## 计划修改文件

- AGENTS.md
- docs/testing-environment.md
- docs/local-verification.md

## 安全与隐私影响

- 鉴权/权限：无变化。
- 敏感数据：无。
- 资源上限：无。
- 结论：无新增风险（仅文档）。

## 测试方案

- 无需自动化测试；人工核对文档路径与 `make gate`/`make verify` 实际可执行路径一致即可。

## 实施步骤

1. [ ] 确认权威仓库路径（`/mnt/e/code/ai-gateway` 还是 `/mnt/e/code/open-ai-gateway`）。
2. [ ] 修正相关文档中的路径示例。

## 验收

- [ ] 文档中 WSL 路径与 `make gate`/`make verify` 可执行路径一致，可复现运行。

## 回滚方案

- 文档回退即可。

## 门禁记录

| 门禁 | 结果 | 证据 | 时间 |
|---|---|---|---|
| G1 | | | |
| G2 | | | |
| G3 | | | |
| G4 | | | |

## 人工确认

<!-- G1 门禁读取此字段；由真实用户填写，Agent 不得代填 -->
人工确认：

## 发布授权

不适用（文档任务，不发布）

## 状态

Open

## 验证记录

<!-- 记录真实执行的命令、环境、结果。禁止预填 -->
