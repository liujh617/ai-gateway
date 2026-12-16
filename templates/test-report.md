# 测试报告 - <任务/版本>

- 任务：<NNN>
- 执行人：tester
- 环境：WSL Ubuntu-24.04，Go <version>
- 代码版本：<commit>
- 执行时间：YYYY-MM-DD HH:MM UTC

## 执行记录

| # | 命令 | 退出码 | 结果 | 备注 |
|---|---|---|---|---|
| 1 | `make verify` | | PASS/FAIL | |
| 2 | `make smoke` | | | |
| 3 | `make smoke-responses` | | | |
| 4 | `go test -race ./...` | | | |

## 用例覆盖

| 场景 | 用例 | 结果 |
|---|---|---|
| 正常 JSON | | |
| SSE streaming | | |
| 无效请求 | | |
| 鉴权失败 | | |
| 模型不存在 | | |
| 上游错误 | | |
| context cancellation | | |

## 流式专项（如适用）

- [ ] `Content-Type: text/event-stream`
- [ ] 每个事件以 `data:` 开头
- [ ] 正常结束发送 `[DONE]`
- [ ] 客户端取消后上游 stream 关闭

## 未覆盖项

| 项 | 原因 | 风险 |
|---|---|---|
| | | |

## 结论

- 是否满足验收标准：
- 阻断问题：
- 建议：
