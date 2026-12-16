# G3 测试与安全门禁

阻断点：未通过不得交付或进入发布流程。

## 检查项

| 项 ID | 检查内容 | 判定方式 | 通过条件 |
|---|---|---|---|
| `G3-UNIT` | 单元/集成测试 | `go test ./...` | 退出码 0 |
| `G3-RACE` | 并发竞争 | `go test -race ./...` | 退出码 0，且非缓存结果 |
| `G3-SMOKE` | 运行时契约 | `make smoke` | 退出码 0 |
| `G3-RESPONSES` | Responses 契约 | 任务涉及 `/v1/responses` 时 `make smoke-responses` | 退出码 0 |
| `G3-STREAM` | 流式契约 | 任务涉及流式时运行相关 smoke 并核对 SSE 断言 | `Content-Type: text/event-stream`、`data:`、`[DONE]`、取消关闭 |
| `G3-VULN` | 依赖漏洞 | `govulncheck ./...` | 无 High/Critical，或已批准风险接受 |
| `G3-EVIDENCE` | 证据完整 | 校验任务文档「验证记录」 | 含命令、结果、环境 |

## 执行

```bash
make gate GATE=G3 TASK=<id>
```

## 最小测试矩阵（任何业务变更都要对照）

| 场景 | 要求 |
|---|---|
| 正常 JSON 响应 | 有成功路径断言 |
| SSE streaming | 事件格式、结束标记、取消传播 |
| 无效请求 | 400 且错误格式稳定 |
| 鉴权失败 | 401 且不泄露内部细节 |
| 模型不存在 | 404 语义正确 |
| 上游错误 | 映射为稳定错误码 |
| context cancellation | 上游连接被关闭，无 goroutine 泄漏 |

任务只影响其中一部分时，在任务文档写明未覆盖项及理由；理由不成立则视为缺测试。

## govulncheck

未安装时：

```bash
go install golang.org/x/vuln/cmd/govulncheck@latest
```

无法安装时结果为 `NOT_RUN`，门禁 `FAIL`，并在交付说明中写明原因与影响。**禁止跳过。**

## 说明

- G3 复用 `make verify` 的能力，但不使用其中的 `gofmt -w`（G2 已负责格式检查）。
- race 结果必须是本次执行产生，不接受“昨天跑过”。
- 测试失败时先判断是实现错误还是测试错误；禁止改断言迁就实现。
