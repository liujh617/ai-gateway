---
name: Go 开发
description: 在本项目内实现 Go 业务代码的规范与边界：分层、context、错误映射、容量上限、测试随行
---

# Go 开发

## 触发条件

- 实现已批准的 L2/L3 任务。
- 修复已确认根因的缺陷。

## 适用范围

`internal/**`、`cmd/**`、`web/**`、`schema/**` 的实现。不覆盖发布与部署。

## 输入

- 任务文档（含「计划修改文件」）。
- 技术设计文档。
- 相关既有测试与调用方。

## 前置条件

- G1 已通过；修改范围已批准。
- 已读相关包的测试，理解既有约定。

## 步骤

1. **摸清现状**：读目标文件与相邻测试，确认错误处理与日志字段风格。
2. **先写失败测试**：能复现新行为或缺陷。
3. **最小实现**：只改必要文件；不重构无关代码。
4. **贯穿 context**：请求、上游调用、SSE 都必须用入站 ctx。
5. **守分层**：handler 不含 provider 专属字段判断；compat 是契约守门员；provider 不写网关鉴权。
6. **错误映射**：内部细节进日志，对外错误稳定；新增错误码先查 `internal/compat/errors.go`。
7. **加上限**：新增缓存/队列/缓冲区必须有条数或字节上限，并写明淘汰方式。
8. **跑测试**：先包级，再 `make verify`（WSL Ubuntu-24.04）。
9. **写回任务文档**：改动文件、命令、结果、剩余风险。

## 本项目约定

- HTTP 用 `net/http`，JSON 用 `encoding/json`，路由元数据集中在 `internal/routes`。
- 上游请求必须带最终 request id；流式使用独立 stream timeout。
- SSE handler 必须检查 `http.Flusher`；结束发送 `[DONE]`。
- 日志禁止 Authorization、完整 prompt/completion、密钥。
- provider 专属逻辑放 `internal/provider/<name>`；reasoning 通过 dialect 注册，不写 provider-name 分支。
- 新接口要评估 fallback、熔断、metrics 与审计是否需要同步。

## 输出

代码 + 测试 + 验证记录。

## 验收标准

- 变更范围与授权清单一致。
- 新增/修改逻辑有测试且断言能失败。
- `go vet`、`go test ./...`、`-race` 通过。
- 无新增无上限对象，无密钥或敏感正文进入日志。

## 异常处理

- 发现范围外问题：记录为独立任务建议，不顺手改。
- 设计不可行：停下来说明冲突与替代方案，交 architect 修改设计。

## 禁止行为

- 删除/跳过测试、降低断言。
- 顺手格式化或重命名无关代码。
- 修改 `Makefile`、`scripts/**`、`sop/**`、`quality-gates/**`、`config.json`。
- 执行 `git commit`、`git push`、部署。
