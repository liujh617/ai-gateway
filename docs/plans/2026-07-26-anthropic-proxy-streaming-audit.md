# Anthropic Proxy: Streaming Response + Audit

## 问题

`handleAnthropicMessages` 当前实现：

```
Client ←[一次性写入]← bytes.Buffer ←[io.ReadAll]← Upstream Stream
                                              ↓
                                          audit EventResponse
```

1. **客户端阻塞**：`io.ReadAll(upstreamResp.Body)` 等上游流全部结束才返回，Claude Code 收不到实时 SSE 事件
2. **审计延迟**：`EventResponse` 在流结束后才记录，长时间运行的流式请求看不到响应审计

## 方案

### 数据流

```
Client ←[实时 SSE + flush]← TeeReader ←[io.Copy chunk]← Upstream Stream
                                   ↓
                            bytes.Buffer (capped)
                                   ↓
                            audit EventResponse
```

### 关键设计决策

| 决策 | 选择 | 理由 |
|---|---|---|
| 响应体传输 | `io.TeeReader` + chunk write + flush | 客户端收到实时 SSE 流 |
| 审计粒度 | 流结束后单个 `EventResponse` | 透传代理不需要 chunk 级别审计，与现有非流式行为一致 |
| 审计体大小 | 默认 1MB 上限，可配置 | 防止超长会话撑爆审计文件 |
| Flush 策略 | 每次 write 后立即 flush | SSE 协议要求逐帧推送 |
| 流中断处理 | 已发送数据不可撤回，记录 `EventError` | HTTP 响应头已发送，只能记录错误 |

### 实现步骤

1. **修改 `handleAnthropicMessages`**
   - 移除 `io.ReadAll(upstreamResp.Body)` + `w.Write(respBody)`
   - 改用 `io.TeeReader` + chunked write + flush 循环
   - 用 `bytes.Buffer` 收集审计体（上限 1MB）
   - 流结束后记录审计 `EventResponse`

2. **不需要改动的部分**
   - 认证逻辑（保持不变）
   - `extractModelFromBody`（保持不变）
   - 路由解析（保持不变）
   - `ProxyAnthropicRequest`（保持不变）
   - 审计事件模型（保持不变）

### 伪代码

```go
// 1. Proxy request (unchanged)
upstreamResp, proxyErr := rp.ProxyAnthropicRequest(r)

// 2. Copy headers to client (unchanged)
for key, values := range upstreamResp.Header { ... }
w.WriteHeader(upstreamResp.StatusCode)

// 3. Stream to client + capture for audit (NEW)
flusher, _ := w.(http.Flusher)
var auditBuf bytes.Buffer
teeReader := io.TeeReader(
    io.LimitReader(upstreamResp.Body, maxAuditBodySize+1),
    &auditBuf,
)

buf := make([]byte, 32*1024)
for {
    n, err := teeReader.Read(buf)
    if n > 0 {
        w.Write(buf[:n])
        if flusher != nil {
            flusher.Flush()
        }
    }
    if err != nil {
        break
    }
}

// 4. Record audit (unchanged pattern, partial body if capped)
responseEvent.Body = auditBuf.Bytes()
s.audit.Record(r.Context(), responseEvent)
```

### 边界情况

| 场景 | 处理 |
|---|---|
| 响应体 > 1MB | 审计截断，客户端收到完整响应 |
| 流中网络中断 | 客户端收到部分数据，审计记录 `EventError` |
| 客户端断开 | `w.Write` 返回错误，停止复制，审计记录已收集部分 |
| 非流式响应 | `TeeReader` 行为相同，无 flush 也可工作 |

### 不建议的方案

- **chunk 级别审计（EventStreamChunk）**：适用于需要解析/转换每个 chunk 的场景（如 OpenAI 格式转换），透传代理不需要
- **ReverseProxy**：`httputil.ReverseProxy` 不支持自定义审计注入点
- **仅审计不流式**：用户体验差，Claude Code 无法实时展示生成内容
