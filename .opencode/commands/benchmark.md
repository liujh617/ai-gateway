---
description: 性能与资源分析（benchmark、内存、SSE 开销）
agent: tester
---

对以下对象做性能分析：$ARGUMENTS

要求：

1. 先明确指标：吞吐、P50/P95 延迟、分配次数、常驻内存、单请求开销。
2. 仓库当前 **0 个 Go benchmark**；需要基准时在对应包新增 `_test.go` 中的 `Benchmark*`，并说明基线。
3. 关注本项目已知热点：SSE 逐事件写入与 flush、审计 body 序列化与加密、responsestore 深拷贝、限流桶清理、JSON 严格解析。
4. 用 `go test -bench . -benchmem -run '^$' ./internal/<pkg>` 执行，记录 `ns/op`、`B/op`、`allocs/op`。
5. 涉及容量的验证：新增对象是否受上限约束，长时间运行是否会累积（限流桶、wsproxy 配额、审计文件、告警轮转文件）。
6. 结论必须包含：是否引入退化、基线数据、复现命令。没有对比基线时不要宣称“优化了”。

只改 `*_test.go`。不要为了跑分修改业务代码；需要优化时输出建议与预期收益，交 developer 在独立任务中处理。
