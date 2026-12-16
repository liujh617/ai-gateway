# 191 - 修复 /v1/responses 流冗余 [DONE] 输出

- 级别：L2
- 负责 Agent：orchestrator（实现由 developer）
- 创建日期：2026-12-13
- 关联：任务 189 的 G3 门禁发现（G3-RESPONSES FAIL）；证据见 tasks/_state/189-G3.md

## 背景

G3 门禁 `G3-RESPONSES` FAIL：`scripts/smoke-responses.sh:39-40` 断言 `/v1/responses` 流不应包含 `[DONE]`。实测响应流在 `event: response.completed` 之后还多输出 `data: [DONE]\n\n`（`internal/api/responses_stream.go:284`，经 `git diff HEAD` 确认非任务 189 引入，HEAD 既有）。

OpenAI Responses 流式协议以 `event: response.completed` 作为终止信号，不使用 chat-completions 的 `[DONE]` 哨兵；当前实现偏离协议。

存在冲突的单元测试（固化了错误行为，需一并修正）：

- `internal/api/responses_test.go:750-752`：断言含 `data: [DONE]\n\n`。
- `internal/api/responses_stream_reasoning_test.go:59-61`：断言含 `data: [DONE]\n\n`。
- 正确示例：`responses_stream_reasoning_test.go:111`：取消时断言无 `[DONE]`。

## 目标

- `/v1/responses` 流以 `event: response.completed` 结束，不再输出 `[DONE]`。
- 更新冲突的单元测试为断言“不含 `[DONE]`”。
- `make smoke-responses` 通过。

## 范围

- `internal/api/responses_stream.go`（移除 `data: [DONE]` 写入）
- `internal/api/responses_test.go`（第 750-752 行断言）
- `internal/api/responses_stream_reasoning_test.go`（第 59-61 行断言）
- 如 `openai-compatible-proxy-spec.md` 文档了 responses 的 `[DONE]`，同步修正

## 非目标

- 不改 chat-completions / completions 的 `[DONE]`（二者按协议应保留）。
- 不改审计、provider、config。

## 技术设计

1. `internal/api/responses_stream.go`：删除 `response.completed` 事件写入之后的 `data: [DONE]\n\n` 输出（当前第 284 行），流以 `event: response.completed` 结束。
2. `internal/api/responses_test.go:750-752`：将“必须包含 `data: [DONE]\n\n`”断言改为“不得包含 `[DONE]`”。
3. `internal/api/responses_stream_reasoning_test.go:59-61`：改为“不得包含 `[DONE]`”；取消用例（:111）保持“不得包含 `[DONE]`”。
4. chat-completions / completions 的 `[DONE]` 写入保持不变（协议要求保留）。

## 计划修改文件

- internal/api/responses_stream.go
- internal/api/responses_test.go
- internal/api/responses_stream_reasoning_test.go

## 安全与隐私影响

- 鉴权/权限：无变化。
- 敏感数据：无。
- 资源上限：无。
- 结论：无新增风险（仅流终止协议修正）。

## 测试方案

| 场景 | 用例/命令 | 预期 |
|---|---|---|
| 流正常结束 | `go test ./internal/api -run TestResponsesStream` | 含 `response.completed`、不含 `[DONE]` |
| dialect reasoning 流 | `go test ./internal/api -run TestResponsesDialectStream` | 同上 |
| 取消不完成 | 既有取消用例 | 仍无 `[DONE]` |
| smoke | `make smoke-responses` | 通过 |
| 回归 | `make verify` | 通过 |

## 实施步骤

1. [ ] 移除 `responses_stream.go` 的 `data: [DONE]` 写入。
2. [ ] 更新两处冲突断言为“不含 `[DONE]`”。
3. [ ] 跑单元测试 + `make smoke-responses` + `make verify`。

## 验收

- [ ] `/v1/responses` 流不含 `[DONE]`，含 `event: response.completed`。
- [ ] `make smoke-responses` PASS；`make verify` PASS。
- [ ] chat-completions / completions 的 `[DONE]` 不受影响（回归不破坏）。

## 回滚方案

- 恢复 `responses_stream.go` 的 `[DONE]` 写入与测试断言即可；无数据/密钥迁移。

## 门禁记录

| 门禁 | 结果 | 证据 | 时间 |
|---|---|---|---|
| G1 | | | |
| G2 | | | |
| G3 | | | |
| G4 | | | |

## 人工确认

<!-- G1 门禁读取此字段；由真实用户填写，Agent 不得代填 -->
人工确认：用户 2026-12-14 指示：实现任务 191

## 发布授权

不适用（随下一发布）

## 状态

Open

## 验证记录

<!-- 记录真实执行的命令、环境、结果。禁止预填 -->
- 2026-12-13：创建任务（orchestrator）。依据 189 的 G3-RESPONSES FAIL 证据（tasks/_state/189-G3.md）与 responses_stream.go:284 / smoke-responses.sh:39-40 的协议冲突。
