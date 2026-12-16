# SSE 契约与实现要点

- 来源：`openai-compatible-proxy-spec.md`、`internal/provider/httpx`、`internal/api/*stream*`
- 适用版本：2026-12
- 状态：已核对代码与任务文档

## 对客户端（下行）

- `Content-Type: text/event-stream`。
- 每个事件以 `data: ` 开头，事件之间空行分隔。
- Chat Completions / Completions 正常结束发送 `data: [DONE]`。
- Responses typed SSE 使用事件类型语义，结束时同样发送 `[DONE]`（见 spec 与任务 185）。
- 必须检查 `http.Flusher` 可用性，不可用时报错而不是静默降级。
- 流式超时使用独立的 `stream_timeout_seconds`，不能被普通请求超时截断。
- 客户端断开时 context 取消，必须关闭上游响应体。

## 对上游（上行解析）

已实现且被测试覆盖的边界（见 `tasks/043-056`）：

- 成功响应必须校验 `Content-Type`。
- 单个 SSE event 有大小上限；单行分片读取并有行上限。
- 支持 LF、CRLF、CR 三种行尾；CR 结束的行不等待后续字节。
- 拒绝未以空行结束的 event。
- 无冒号的 field line 按 SSE 规则处理。
- 忽略首行 UTF-8 BOM。

## 常见坑

| 现象 | 原因 | 判定 |
|---|---|---|
| 客户端收不到结束 | 未发 `[DONE]` 或未 flush | 抓包/curl `-N` |
| 首字延迟高 | 缓冲未 flush | 检查每事件 flush |
| 偶发截断 | 上游 event 未以空行结束 | 上游 content-type 与行尾 |
| 卡住不返回 | 流式被 request timeout 截断 | 检查两套 timeout 是否混用 |
| 取消后上游仍跑 | 未传播 context | 检查 provider 是否用入站 ctx |

## 测试要求

任何流式改动必须覆盖：正常结束、`[DONE]`、取消关闭上游、单事件/单行上限。
