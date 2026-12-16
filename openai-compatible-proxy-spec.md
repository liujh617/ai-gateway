# OpenAI-compatible Proxy Spec

## Codex Responses 与 DeepSeek reasoning

网关支持 Codex 通过 `POST /v1/responses` 使用 DeepSeek thinking mode，包括 `store:false`、不发送 `previous_response_id`、`stream:true` 和 function tools。首个已验证的 reasoning dialect 是 `deepseek`；Kimi、GLM 等模型需要后续增加独立 dialect adapter。

DeepSeek 返回的 `reasoning_content` 不作为可见文本或 reasoning summary 返回。网关将其封装为 Responses reasoning item：

```json
{"type":"reasoning","summary":[],"encrypted_content":"gwre1.<key-id>.<ciphertext>"}
```

客户端在工具结果请求中必须按原顺序回传 reasoning item、对应的 `function_call` 和 `function_call_output`。envelope 使用 AES-256-GCM，绑定 deployment audience、gateway client、external model、provider、upstream model 和 dialect，并受 TTL、明文大小和密文大小限制。带活动 tool call 的 reasoning replay 固定到签发 envelope 的路由；该路由不可用时返回原 provider 错误，不跨 provider fallback。

流式响应继续即时发送安全的 `response.output_text.delta`。reasoning delta 仅在内存中聚合；上游 turn 完成后，网关先发送加密 reasoning item，再发送 function-call item，最终发送 `response.completed` 和 `data: [DONE]`。上游 tool call 缢少 reasoning 时返回 `502 provider returned an incomplete reasoning tool call`；无效、过期或绑定不匹配的 envelope 返回 `400 invalid reasoning item`。

启用任一 `reasoning_replay` 路由时，`reasoning_envelope`、有效 active key 和具备 replay 能力的 dialect 都是强制启动条件。审计开关、JSONL schema 和完整 body 记录策略保持不变；审计只看到 Responses wire body（其中 reasoning 为密文），不会记录网关内部解密出的 reasoning 明文。

本文定义 `open-ai-gateway` 第一阶段需要支持的 OpenAI-compatible API 契约。该契约面向客户端，内部实现可以使用不同的数据结构和 provider 适配器。

## 基本约定

### Base URL

客户端通过网关地址访问 API：

```text
https://gateway.example.com/v1
```

### 鉴权

所有受保护接口使用 Bearer token：

```http
Authorization: Bearer <gateway-api-key>
```

网关可以配置单个 `api_key`、多个 `api_keys`，或带非敏感名称的 `api_clients`。当 `api_clients` 非空时，任一 client 的 token 都可以通过鉴权，并使用 client `name` 作为日志、metrics 和限流标签；client 可通过 `models` 配置可见模型白名单，未配置或为空时可访问全部模型。`api_key` 和 `api_keys` 继续保留用于兼容早期配置，默认 client 标签分别为 `default` 和 `key_1`、`key_2` 等。`api_key` 和各类 gateway key 不允许为空或包含首尾空白。`GATEWAY_API_KEY` 可以覆盖单个 key，`GATEWAY_API_KEYS` 可以用逗号分隔的多个 key 覆盖列表；空片段会被视为配置错误。配置自检、日志和 metrics 不得输出实际 gateway API key。

缺少、无效或无权限访问模型时，返回 OpenAI-compatible error response。

### Content Type

普通 JSON 请求：

```http
Content-Type: application/json
```

`POST` JSON 接口会校验 `Content-Type`，缺失或不是 `application/json` 时返回 `415 invalid_request_error`。允许标准参数，例如 `application/json; charset=utf-8`。

请求体必须只包含一个 JSON 值。合法 JSON 后继续拼接第二个 JSON 值或其他非空 token 时，网关返回 `400 invalid_request_error`。

流式响应：

```http
Content-Type: text/event-stream
Cache-Control: no-cache
Connection: keep-alive
```

### Request ID

客户端可以通过 `X-Request-Id` 传入请求标识。网关会在响应中返回最终使用的 `X-Request-Id`，在 access log 的 `request_id` 字段中记录，并转发给 OpenAI-compatible 上游 provider。

传入值会先去掉首尾空白；为空、长度超过 128 字节、包含空白/控制字符或非 ASCII 可见字符时，网关会生成新的 request id。

### Upstream Request Headers

OpenAI-compatible provider 调用上游时会发送稳定的 `User-Agent`，格式为 `open-ai-gateway/<version>`。版本值来自构建注入的 `version`，为空或非法字符会被规范化，默认使用 `dev`。

非流式 JSON 上游请求会发送 `Accept: application/json`。流式 chat completions 上游请求会发送 `Accept: text/event-stream`。

带 JSON body 的上游请求会发送 `Content-Type: application/json`。无请求体的上游 `GET /models` 不发送 `Content-Type`。

非流式 JSON 上游成功响应必须返回 `Content-Type: application/json`。允许标准参数，例如 `application/json; charset=utf-8`。不满足时，网关将其视为 provider 错误。

流式 chat completions 上游成功响应必须返回 `Content-Type: text/event-stream`。允许标准参数，例如 `text/event-stream; charset=utf-8`。不满足时，网关将其视为 provider 错误。

### Security Headers

所有响应都会包含：

```http
X-Content-Type-Options: nosniff
```

## 错误格式

错误响应统一为：

```json
{
  "error": {
    "message": "error message",
    "type": "invalid_request_error",
    "param": null,
    "code": null
  }
}
```

推荐映射：

| 场景 | HTTP status | type |
| --- | --- | --- |
| 请求 JSON 无效 | `400` | `invalid_request_error` |
| 缺少必填字段 | `400` | `invalid_request_error` |
| `X-User-Id` 格式非法 | `400` | `invalid_request_error` |
| 请求命中安全策略拒绝 | `403` | `invalid_request_error` |
| Content-Type 不支持 | `415` | `invalid_request_error` |
| 鉴权失败 | `401` | `authentication_error` |
| 方法不支持 | `405` | `invalid_request_error` |
| 未知路由 | `404` | `invalid_request_error` |
| 模型不存在或无权限 | `404` | `invalid_request_error` |
| provider 超时 | `504` | `server_error` |
| provider 返回限流 | `429` | `rate_limit_error` |
| provider 内部错误 | `502` | `server_error` |

OpenAI-compatible provider 的上游 transport timeout 会统一视为 `context deadline exceeded`，覆盖 models、非流式 chat completions、embeddings，以及流式 chat completions 建连和读取阶段，由 HTTP API 映射为 `504 server_error`。

OpenAI-compatible provider 会尽量保留 upstream error 中的 `message`、`type`、`param` 和 `code`。仅当上游错误响应 `Content-Type` 是 `application/json`，且响应体未超过网关读取上限并且是单个 JSON 值时，错误字段才会被采用；否则错误体会被视为不可信并回退到默认错误映射。上游 `5xx` 会映射为网关 `502`，避免把上游内部状态直接暴露为网关自身故障。

OpenAI-compatible provider 解析上游 JSON 响应时也要求响应体只包含一个 JSON 值。合法 JSON 后继续拼接第二个 JSON 值或其他非空 token 时，网关将其视为 provider 错误。

未知受保护路由在鉴权通过后返回 JSON 格式的 `404 invalid_request_error`；未鉴权时仍先返回 `401 authentication_error`。

已知路由使用不支持的 HTTP method 时，在鉴权通过后返回 JSON 格式的 `405 invalid_request_error`，并设置 `Allow` header；未鉴权时仍先返回 `401 authentication_error`。

## `GET /v1/models`

返回网关对当前调用方可见的模型列表。若 gateway client 配置了 `models` 白名单，该列表只包含白名单内模型。

`HEAD /v1/models` 需要 Bearer token，返回相同状态码和响应头，但不返回 body。

## `GET /v1/models/{model}`

返回网关静态配置中的单个模型元数据。该路由需要 Bearer token，并执行与模型列表及推理请求相同的 gateway client 模型白名单检查。

已知且对当前 client 可见的模型返回与 `GET /v1/models` 列表元素相同的对象。`HEAD /v1/models/{model}` 返回相同状态码和响应头，但不返回 body。

模型不存在或不在当前 client 的模型白名单内时，统一返回 `404 invalid_request_error`，避免泄露隐藏模型是否存在。该查询只读取本地静态路由配置，不调用上游 provider，也不检查 provider health。

```json
{
  "id": "gpt-4o-mini",
  "object": "model",
  "created": 0,
  "owned_by": "open-ai-gateway"
}
```

## `POST /v1/responses`

网关支持文本和 function tools 的 Responses API 子集。请求必须包含 `model` 和 `input`；`input` 可以是非空字符串，或由 `user`、`assistant`、`system`、`developer` 文本消息组成的非空数组。message `content` 可以是非空字符串，或只包含 `{ "type": "input_text", "text": "..." }` 的非空数组。可选 `instructions` 会转换为首条 `developer` message。`stream` 默认 `false`，`store` 默认 `true`。

网关把请求转换为现有 chat completions provider 调用，因此模型必须具备 `chat` capability；provider adapter 不需要实现 Responses 专属接口。非流式结果返回 `object: "response"`，并在 `output` 中返回一个 completed assistant message Item，其 content 使用 `output_text` part。provider usage 映射为 `input_tokens`、`output_tokens` 和 `total_tokens`。

流式响应使用 typed SSE，每个事件同时包含 `event:` 和 `data:`。正常文本流依次发送 `response.created`、`response.in_progress`、`response.output_item.added`、`response.content_part.added`、一个或多个 `response.output_text.delta`、`response.output_text.done`、`response.content_part.done`、`response.output_item.done` 和 `response.completed`。Responses stream 不发送 `[DONE]`。流开始后的错误发送 `error` typed event 并关闭连接；客户端取消会关闭上游 stream。

`previous_response_id` 引用同一 gateway client、同一外部模型此前成功存储的响应。客户端只需发送本轮新增 input；网关恢复规范化 Chat transcript 后再调用 provider。`store: false` 不保存当前响应，但仍可读取已存储的上一响应。顶层 `instructions`、tools、tool choice 和采样控制不继承。不存在、过期、淘汰或属于其他 client 的 ID 统一返回 `404 invalid_request_error`；模型不一致、store 禁用或合并上下文超限返回 `400 invalid_request_error`，`param` 为 `previous_response_id`。

只有完整成功的非流式响应和正常输出 `response.completed` 的流式响应才会保存。状态仅存在于当前进程，重启丢失，不跨实例共享。支持 `conversation` 字段（字符串 ID 或 `{}` 创建新对话），透传到上游并自动构建对话历史。当前不支持非 function 工具、reasoning Items、图片、音频、文件、多模态、background mode、WebSocket 和其他未知字段。

### `GET /v1/responses/{response_id}`

该受保护端点读取当前 gateway client 先前成功保存的完整 Response。GET 返回创建时的 Response JSON，包括原始 response ID、output item ID、usage、tools、`previous_response_id` 和 `store`；HEAD 返回相同状态和 `Content-Type: application/json`，但不返回 body。读取只访问本地 response store，不调用 provider，也不检查 provider health。

只有采用默认 `store: true` 或显式 `store: true` 且完整成功的非流式响应，以及正常发送 `response.completed` 的流式响应可以读取。未知 ID、`store: false`、store 禁用、过期、容量淘汰和属于其他 gateway client 的记录统一返回 `404 invalid_request_error`，`param` 为 `response_id`。具体 ID 路径在日志和 metrics 中规范化为 `/v1/responses/{response_id}`。

读取复用现有进程内 TTL、LRU、条目数和 byte 限制；byte 限制同时计算 continuation transcript 和完整 Response JSON。状态在进程重启后丢失且不跨实例共享。当前不支持 cancel、input items、`include` 查询选项或持久化外部存储。

### `DELETE /v1/responses/{response_id}`

该受保护端点删除当前 gateway client 的目标记录。成功返回 `200` 和 `{ "id": "resp_...", "object": "response", "deleted": true }`。删除后目标无法再通过 GET 读取或作为 `previous_response_id` 使用；已经基于它创建的后续 Response 是独立快照，不受影响。

未知、过期、淘汰、已删除、store 禁用和属于其他 client 的 ID 统一返回 `404 invalid_request_error`，`param` 为 `response_id`。删除只访问本地 store，不调用 provider；不支持的方法返回 `Allow: GET, HEAD, DELETE`。

### Function tools

`tools` 支持 `type: "function"`、`name`、可选 `description`、object `parameters` 和布尔 `strict`。省略 `strict` 时按 Responses 语义补为 `true`。支持 `tool_choice` 的 `auto`、`none`、`required` 和指定 function，并支持 `parallel_tool_calls`。built-in、custom、namespace、allowed tools、tool search 和 MCP tools 返回 `400 invalid_request_error`。

无状态第二轮调用必须在同一 `input` 中按顺序带回 completed `function_call` 和匹配 `call_id` 的字符串 `function_call_output`。使用 `previous_response_id` 时可以只发送 `function_call_output`，但 call ID 必须存在于已存储的历史中。网关将其转换为 Chat Completions assistant `tool_calls` 和 tool message。

非流式结果把上游 tool calls 转为独立 completed `function_call` Items。流式结果为每个调用发送 `response.output_item.added`、`response.function_call_arguments.delta`、`response.function_call_arguments.done` 和 `response.output_item.done`；多个调用可交错，最终在 `response.completed.output` 中返回完整 Items。

### Response

```json
{
  "object": "list",
  "data": [
    {
      "id": "gpt-4o-mini",
      "object": "model",
      "created": 0,
      "owned_by": "open-ai-gateway"
    }
  ]
}
```

## `GET /healthz`

返回网关进程健康状态。该接口不需要 Bearer token。

`HEAD /healthz` 返回相同状态码和响应头，但不返回 body，供负载均衡器和探针使用。

### Response

```json
{
  "status": "ok"
}
```

## `GET /readyz`

返回网关是否已准备好接收业务请求。该接口不需要 Bearer token。

`HEAD /readyz` 返回相同状态码和响应头，但不返回 body，供负载均衡器和探针使用。

当前 readiness 只检查网关是否加载了至少一个对外模型，不主动探测上游 provider，避免 readiness probe 引入外部依赖抖动。

### Ready Response

```json
{
  "status": "ready",
  "models": 1
}
```

### Not Ready Response

```json
{
  "status": "not_ready",
  "models": 0
}
```

## `GET /metrics`

返回 Prometheus text exposition 格式的基础 HTTP 指标。该接口不需要 Bearer token。

`HEAD /metrics` 返回相同状态码和响应头，但不返回 body。

当前指标：

- `open_ai_gateway_http_requests_total`
- `open_ai_gateway_http_request_duration_seconds_total`
- `open_ai_gateway_tokens_total`
- `open_ai_gateway_token_cost_usd_total`
- `open_ai_gateway_rate_limit_rejections_total`
- `open_ai_gateway_intent_classifications_total`
- `open_ai_gateway_intent_failures_total`
- `open_ai_gateway_intent_inference_duration_ms_total`
- `open_ai_gateway_provider_circuit_open_total`
- `open_ai_gateway_provider_fallbacks_total`
- `open_ai_gateway_provider_health_status`
- `open_ai_gateway_response_store_entries`
- `open_ai_gateway_response_store_bytes`
- `open_ai_gateway_response_store_evictions_total{reason="expired|capacity"}`
- `open_ai_gateway_response_store_misses_total{reason="not_found|expired|client|model"}`

HTTP 指标标签：

- `method`
- `path`
- `status`
- `client`: gateway client name；公开路由为 `public`，鉴权失败为 `unauthenticated`

`path` 标签只保留已知路由。未知路由统一归一化为 `/__unknown__`，避免恶意或异常路径造成 Prometheus label cardinality 无界增长。

Token 指标仅统计上游响应中明确返回的 `usage`，不做估算。当前覆盖非流式 chat completions、embeddings，以及流式 chat completions 中带 `usage` 的 SSE chunk；流式响应如未返回最终 usage，不记录 token 指标。

Token 指标标签：

- `path`
- `model`
- `provider`
- `type`: `prompt`、`completion` 或 `total`
- `client`

Cost 指标仅在对应模型路由配置了 `pricing` 且 provider 返回了 `usage` 时记录。成本按 provider 返回的 token 数和配置中的每百万 token USD 单价计算，不做 token 估算，也不从 prompt 或 completion 内容推断成本。

Cost 指标标签：

- `path`
- `model`
- `provider`
- `type`: `prompt`、`completion` 或 `total`
- `client`

Rate limit rejection 指标在 gateway 自身 rate limiter 拒绝请求并返回 `429 rate_limit_error` 时递增。该指标不统计上游 provider 返回的 `429`。

Rate limit rejection 指标标签：

- `path`
- `client`
- `level`: `client` 或 `user`

Provider circuit open 指标在 provider 因进程内 circuit breaker 处于 unhealthy 而被跳过时递增。

Provider circuit open 指标标签：

- `path`
- `model`
- `provider`
- `client`

Provider fallback 指标在请求从主 provider 切换到备用 provider 时递增。流式响应只统计建连阶段的 fallback；SSE 已开始发送后不会切换 provider，也不会产生 fallback 指标。

Provider fallback 指标标签：

- `path`
- `model`
- `from_provider`
- `to_provider`
- `client`

Provider health 指标表示当前进程内 provider 熔断状态。每个 provider 暴露 `healthy` 和 `unhealthy` 两个状态标签，其中当前状态取值为 `1`，另一个状态取值为 `0`。

Provider health 指标标签：

- `provider`
- `state`: `healthy` 或 `unhealthy`

## `GET /version`

返回当前二进制的构建信息。该接口不需要 Bearer token。

`HEAD /version` 返回相同状态码和响应头，但不返回 body。

### Response

```json
{
  "version": "dev",
  "commit": "unknown",
  "build_time": "unknown"
}
```

## `POST /v1/chat/completions`

创建 chat completion。第一阶段必须支持非流式和流式两种模式。

### Request

必须支持字段：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model` | string | 是 | 对外模型名，由网关映射到上游模型 |
| `messages` | array | 是 | chat messages |
| `stream` | boolean | 否 | 是否使用 SSE 流式响应 |
| `temperature` | number | 否 | 采样温度 |
| `top_p` | number | 否 | nucleus sampling |
| `max_tokens` | integer | 否 | 最大输出 token 数 |
| `stop` | string/array | 否 | 停止序列 |
| `user` | string | 否 | 终端用户标识 |

`messages` 必须支持：

```json
[
  {
    "role": "system",
    "content": "You are helpful."
  },
  {
    "role": "user",
    "content": "Hello"
  }
]
```

第一阶段支持的 `role`：

- `system`
- `user`
- `assistant`
- `tool`

未在上表列出的请求字段会在兼容层按原始 JSON 保留，并在调用 provider 时透传给上游。常见字段包括 `tools`、`tool_choice`、`response_format`、`parallel_tool_calls`、`seed` 等。网关仍然会覆盖 `model` 为路由后的上游模型名；非流式 provider 调用会清除 `stream=true`，避免误触发上游流式响应。

### Non-stream Response

```json
{
  "id": "chatcmpl_gateway_123",
  "object": "chat.completion",
  "created": 1710000000,
  "model": "gpt-4o-mini",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": "Hello."
      },
      "finish_reason": "stop"
    }
  ],
  "usage": {
    "prompt_tokens": 10,
    "completion_tokens": 3,
    "total_tokens": 13
  }
}
```

### Stream Response

流式响应使用 SSE，每个事件格式为：

```text
data: {"id":"chatcmpl_gateway_123","object":"chat.completion.chunk","created":1710000000,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}

```

结束事件：

```text
data: [DONE]

```

约束：

- 每个事件必须以空行结束；上游在事件中途 EOF 时，网关会将其视为 provider 错误。
- SSE line ending 支持 LF、CRLF 和 CR；CR 结束的行会在 CR 到达后立即完成，不等待后续字节。
- provider 适配器按 SSE event 解析，而不是按单行解析。
- 多行 `data:` 会按 SSE 规则合并。
- 没有冒号的 SSE field line 会按空值处理。
- 上游 SSE stream 第一行开头的 UTF-8 BOM 会被忽略。
- 单个上游 SSE event 超过网关响应体读取上限时，网关会将其视为 provider 错误。
- 单个上游 SSE line 超过网关响应体读取上限时，网关会在行读取阶段拒绝该流。
- comment、`event`、`id`、`retry` 行会被忽略。
- handler 必须在写入 chunk 后 flush。
- request context 取消时必须关闭上游流。
- 上游流异常时，如果响应头尚未发送，返回 JSON 错误；如果已经开始 SSE，则发送兼容的错误 chunk 或直接结束连接，并记录日志。

## `POST /v1/completions`

创建 text completion。支持非流式和流式两种模式，与 Chat Completions 共用 model router、provider fallback、circuit breaker 和 metrics。

### Request

必须支持字段：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model` | string | 是 | 网关配置的模型名称 |
| `prompt` | string 或 string 数组 | 是 | 请求 prompt |
| `stream` | boolean | 否 | 默认 `false` |
| `temperature` | number | 否 | 采样温度 0–2 |
| `top_p` | number | 否 |nucleus sampling |
| `max_tokens` | integer | 否 | 最大生成 token 数 |
| `stop` | string 或 string 数组 | 否 | 停止序列 |
| `user` | string | 否 | 终端用户标识 |

路由使用 `completions` capability。`model` 缺失、`prompt` 为空或 null 数组返回 `400 invalid_request_error`。

### Response

非流式返回 `200 application/json`：

```json
{
  "id": "cmpl_...",
  "object": "text_completion",
  "created": 1699000000,
  "model": "test-model",
  "choices": [{
    "text": "...",
    "index": 0,
    "logprobs": null,
    "finish_reason": "stop"
  }],
  "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
}
```

### Streaming

`stream: true` 时返回 `text/event-stream`，每行形如 `data: <chunk JSON>`，以 `data: [DONE]` 结束。每个 chunk 中 `choices[].text` 携带增量文本，`choices[].finish_reason` 在最后一个 chunk 中填充。

### 行为

- handler 不支持 `logprobs`、`best_of`、`echo`、`suffix` 等参数，但通过 Extra 透传到上游。
- Content-Type 校验、鉴权、超时、metrics、audit、provider health 和 fallback 行为与 Chat Completions 一致。

## `POST /v1/images/generations`

创建图像。复用 model router、provider fallback、circuit breaker 和 metrics。

### Request

JSON body，`Content-Type: application/json`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model` | string | 是 | 模型名称 |
| `prompt` | string | 是 | 图像描述 |
| `n` | integer | 否 | 生成数量，默认 1 |
| `size` | string | 否 | 图像尺寸 |
| `quality` | string | 否 | 图像质量 |
| `response_format` | string | 否 | `url` 或 `b64_json` |
| `style` | string | 否 | 风格 |
| `user` | string | 否 | 终端用户标识 |

路由使用 `images` capability。`model` 缺失或 `prompt` 为空返回 `400 invalid_request_error`。

### Response

返回 `200 application/json`：

```json
{
  "created": 1699000000,
  "data": [{"url": "https://...", "b64_json": null, "revised_prompt": "..."}]
}
```

### 行为

- Handler 不覆盖 `created` 字段。
- 不支持 `/v1/images/edits` 和 `/v1/images/variations`（需 multipart form-data）。
- 鉴权、超时、metrics、audit、provider health 和 fallback 行为与其他端点一致。

## `POST /v1/embeddings`

创建 embeddings。第一阶段支持 OpenAI-compatible embeddings 基础请求和响应。

### Request

必须支持字段：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model` | string | 是 | 对外模型名，由网关映射到上游模型 |
| `input` | string/array | 是 | 输入文本或 token 数组 |
| `encoding_format` | string | 否 | 例如 `float` 或 `base64` |
| `user` | string | 否 | 终端用户标识 |

未在上表列出的请求字段会在兼容层按原始 JSON 保留，并在调用 provider 时透传给上游。常见字段包括 `dimensions` 等。网关仍然会覆盖 `model` 为路由后的上游模型名。

### Response

```json
{
  "object": "list",
  "data": [
    {
      "object": "embedding",
      "index": 0,
      "embedding": [0.1, 0.2, 0.3]
    }
  ],
  "model": "text-embedding-3-small",
  "usage": {
    "prompt_tokens": 1,
    "total_tokens": 1
  }
}
```

## 模型映射

客户端只感知对外模型名。gateway client 可以通过 `api_clients[].models` 配置可见模型白名单；未配置或为空时可访问全部模型。访问不在白名单中的模型时，网关返回与模型不存在一致的 `404 invalid_request_error`。Provider 名称、external model 名称、provider 引用和 client model 白名单项不允许为空或包含首尾空白。

当前实现使用 JSON 配置。配置文件必须只包含一个 JSON 值；合法配置后继续拼接第二个 JSON 值或其他非空 token 时，配置加载失败。

```json
{
  "providers": {
    "openai": {
      "type": "openai-compatible",
      "base_url": "https://api.openai.com/v1",
      "api_key_env": "OPENAI_API_KEY",
      "timeout_seconds": 60
    }
  },
  "models": {
    "gpt-4o-mini": {
      "provider": "openai",
      "upstream_model": "gpt-4o-mini",
      "capabilities": ["chat"],
      "fallbacks": [
        {
          "provider": "backup-openai",
          "upstream_model": "gpt-4o-mini"
        }
      ]
    },
    "qwen-plus": {
      "provider": "dashscope",
      "upstream_model": "qwen-plus",
      "capabilities": ["chat"]
    }
  }
}
```

`azure-openai` provider 使用 Azure deployment endpoint：

```text
POST <base_url>/openai/deployments/<deployment>/chat/completions?api-version=<api_version>
POST <base_url>/openai/deployments/<deployment>/embeddings?api-version=<api_version>
```

Azure provider 使用 `api-key` header 发送上游 API key。`providers.<name>.api_version` 是必填的 Azure OpenAI `api-version` query 值。`models.<external>.upstream_model` 对 Azure 表示 deployment name；为空时仍按 external model name 回退。

#### Anthropic Provider（v0.3.0）

`anthropic` provider 连接 Anthropic Messages API，在网关内部完成 OpenAI Chat Completions ↔ Anthropic Messages 格式转换，使现有 OpenAI 兼容客户端无需修改即可访问 Claude 模型。

**认证**：使用 `x-api-key` header（值为 `providers.<name>.api_key`）和 `anthropic-version: 2023-06-01` header 调用上游 `/v1/messages`。

**格式转换层**：网关在收到 OpenAI 格式请求后、发送到上游前完成转换；上游返回后、返回客户端前完成逆向转换。转换层处理：

- **消息转换**：OpenAI `system` role 消息提取到 Anthropic 顶层 `system` 字段；`user`/`assistant` 消息按 content block 模型转换；`tool` role 消息转为 Anthropic `tool_result` content block。
- **工具调用**：OpenAI `tools` 数组（`function` 类型）转为 Anthropic `tools` 格式；响应中的 Anthropic `tool_use` content block 转为 OpenAI `tool_calls` 数组。
- **流式**：Anthropic 使用 `event:` 前缀的自定义流式格式（非标准 SSE）。网关解析 Anthropic 流式事件后，转换为 OpenAI SSE `chat.completion.chunk` 格式。支持 `message_start`/`content_block_start`/`content_block_delta`/`content_block_stop`/`message_delta`/`message_stop` 事件类型。
- **错误**：Anthropic API 错误 `{"type":"error","error":{"type":"...","message":"..."}}` 转为 OpenAI 兼容的 `{"error":{"type":"...","message":"...","code":"..."}}`。
- **内容块聚合**：Anthropic 响应中的多个 `text` content block 拼接为 OpenAI 响应中的单个 `content` 字符串。

**不转换的字段**：`temperature`、`top_p`、`max_tokens`、`stop`（转为 `stop_sequences`）直接透传。OpenAI 特有字段（如 `logprobs`、`n`、`frequency_penalty`）通过 Extra 透传但不保证上游支持。

**provider type 注册**：`"anthropic"` 作为新的 `provider.type` 值。`base_url` 默认指向 `https://api.anthropic.com/v1`。

早期 ADR 中的 YAML 示例属于目标形态。当前实现使用 JSON 配置，避免在第一版引入额外配置解析依赖。

目标 YAML 形态：

```yaml
models:
  gpt-4o-mini:
    provider: openai
    upstream_model: gpt-4o-mini
  qwen-plus:
    provider: dashscope
    upstream_model: qwen-plus
```

网关日志应同时记录 external model 和 upstream model，但不得记录上游 API key。

模型能力通过 `capabilities` 声明：

- `chat`: 可用于 `/v1/chat/completions` 和 `/v1/responses`
- `completions`: 可用于 `/v1/completions`
- `images`: 可用于 `/v1/images/generations`
- `embeddings`: 可用于 `/v1/embeddings`

未声明 `capabilities` 时默认同时支持 `chat` 和 `embeddings`，用于兼容早期配置。请求使用不支持该能力的模型时，返回 `404 invalid_request_error`。

模型可以通过 `fallbacks` 声明备用 provider。主 provider 在非流式请求或流式建连阶段返回 `429`、`5xx`、timeout 或非兼容错误时，网关会按配置顺序尝试备用 provider。`400`、`401`、`404` 等客户端或鉴权类错误不会触发 fallback。流式响应一旦开始向客户端发送事件，后续读取错误不会再切换 provider，避免混合两个上游的 SSE 响应；如果读取阶段因 timeout 结束，会记录 provider failure，用于后续请求的 circuit breaker 判断。

模型和 fallback 可以通过 `pricing` 配置 token 单价，用于生成成本指标。价格单位为 USD / 1M tokens。不配置或价格为 `0` 时不会产生对应成本样本。fallback 可以配置不同价格，以匹配实际命中的 provider 或 upstream model。

```json
{
  "models": {
    "priced-chat-model": {
      "provider": "openai",
      "upstream_model": "upstream-chat-model",
      "pricing": {
        "prompt_usd_per_1m_tokens": 1.00,
        "completion_usd_per_1m_tokens": 2.00
      },
      "fallbacks": [
        {
          "provider": "backup-openai",
          "upstream_model": "backup-chat-model",
          "pricing": {
            "prompt_usd_per_1m_tokens": 1.50,
            "completion_usd_per_1m_tokens": 2.50
          }
        }
      ]
    }
  }
}
```

网关维护进程内 provider health 状态。provider 连续出现可 fallback 错误达到 `provider_health.failure_threshold` 后，会在 `provider_health.cooldown_seconds` 内被视为 unhealthy；后续请求会跳过 unhealthy provider，直接尝试可用 fallback。流式读取阶段的 timeout 也会计入 provider failure，但只影响后续请求，不会在当前 SSE 响应中切换 provider。冷却时间结束后，provider 会被再次尝试；成功响应会立即恢复 healthy。若某个模型的所有尝试 provider 都处于 unhealthy，网关返回 `503 server_error`，错误消息为 `provider unavailable`。

默认 provider health 配置：

```json
{
  "provider_health": {
    "failure_threshold": 2,
    "cooldown_seconds": 30
  }
}
```

OpenAI-compatible provider 的 `base_url` 会被统一规范化，去除首尾空白和末尾 `/`。规范化后的 `base_url` 必须是 `http` 或 `https` URL，且不能包含 query 或 fragment。配置校验和 provider 构造使用同一套规则。

## 超时

当前配置项：

Responses 状态存储配置：

```json
{
  "response_store": {
    "ttl_seconds": 3600,
    "max_entries": 1000,
    "max_context_bytes": 4194304,
    "max_total_bytes": 67108864
  }
}
```

整个配置段缺省时使用以上默认值。任一字段为 `0` 时 store 整体禁用，负值使配置校验失败。容量满时先清理过期记录，再按 LRU 淘汰。store 可能包含 prompt、completion 和工具参数等敏感数据，只保存在内存中。

```json
{
  "request_timeout_seconds": 60,
  "stream_timeout_seconds": 600,
  "read_header_timeout_seconds": 10,
  "read_timeout_seconds": 0,
  "write_timeout_seconds": 0,
  "idle_timeout_seconds": 120,
  "shutdown_timeout_seconds": 10,
  "max_request_body_bytes": 1048576
}
```

默认值：

- 普通请求总超时：60 秒
- 流式请求最大持续时间：10 分钟
- 上游连接超时：10 秒
- 请求头读取超时：10 秒
- keep-alive 空闲超时：120 秒
- graceful shutdown 超时：10 秒
- 请求体大小上限：1 MiB

所有超时应可配置。

请求体超过上限返回 `413 invalid_request_error`。

普通请求超时返回：

```json
{
  "error": {
    "message": "provider timeout",
    "type": "server_error",
    "param": null,
    "code": null
  }
}
```

## 限流

当前支持简单 in-memory rate limiter，分为 client 级和 end-user 级两层固定窗口（1 分钟）：

```json
{
  "rate_limit": {
    "requests_per_minute": 120,
    "user_requests_per_minute": 30
  },
  "api_clients": [
    {
      "name": "alpha",
      "api_key": "alpha-gateway-key",
      "rate_limit": {
        "requests_per_minute": 60
      },
      "user_rate_limit": {
        "requests_per_minute": 20
      }
    }
  ]
}
```

`rate_limit.requests_per_minute` 是全局 client 级默认值。`api_clients[].rate_limit.requests_per_minute` 可覆盖单个 gateway client；未配置时继承全局默认值，显式配置为 `0` 表示该 client 关闭限流。

`rate_limit.user_requests_per_minute` 是全局 end-user 级默认值（`0` 表示默认不启用 end-user 级限流）。`api_clients[].user_rate_limit.requests_per_minute` 可覆盖单个 client 下每个 end-user 的配额；未配置时继承全局默认值，显式配置为 `0` 表示该 client 关闭 end-user 级限流。

end-user 身份按以下优先级解析：

1. 请求头 `X-User-Id`：由持有 client key 的下游服务设置。网关只做格式校验，不校验 end-user 身份真实性。合法格式为 `^[A-Za-z0-9._:@-]{1,128}$`；非法格式返回 `400 invalid_request_error`。
2. 请求体 `user` 字段（OpenAI 协议中的自由字符串）：仅当 `X-User-Id` 缺失时生效。值会被规范化：去除首尾空白、非法字符替换为 `_`、截断到 128 个字符。规范化后为空则跳过 end-user 级限流。

```json
{
  "api_clients": [
    {
      "name": "internal-batch",
      "api_key": "batch-gateway-key",
      "rate_limit": {
        "requests_per_minute": 0
      },
      "user_rate_limit": {
        "requests_per_minute": 0
      }
    }
  ]
}
```

约束：

- `0` 表示关闭对应层级的限流。
- client 级限流 key 优先使用鉴权后的 gateway client name；end-user 级限流 key 为 `user:<client>/<user>`。
- 已配置 end-user 级限流的端点：`/v1/chat/completions`、`/v1/completions`、`/v1/embeddings`、`/v1/images/generations`、`/v1/responses`。`/v1/moderations` 协议没有 `user` 字段，只支持 `X-User-Id`。
- 旧配置未设置 client name 时，单个 `api_key` 的 client name 为 `default`，`api_keys` 的 client name 为 `key_1`、`key_2` 等。
- 公开路由 `/healthz`、`/readyz`、`/version` 和 `/metrics` 不参与限流，也不解析 `X-User-Id`。
- 超限返回 `429 rate_limit_error`，响应包含 `Retry-After`，取值为当前固定窗口剩余秒数且至少为 `1`，并递增 `open_ai_gateway_rate_limit_rejections_total`（`level` 标签为 `client` 或 `user`）。
- access log 在 client 之后输出非空 `user` 字段（`X-User-Id` 原值或规范化后的 body `user`）。

## 观测日志

网关应输出结构化 access log。chat completions 请求至少包含：

- `request_id`
- `method`
- `path`
- `status`
- `latency_ms`
- `external_model`
- `provider`
- `upstream_model`
- `stream`
- `error_type`
- `error_code`
- `previous_response`（仅布尔值，不记录 response ID）

日志不得记录 `Authorization` header、上游 API key、完整 prompt 或完整 completion。

Responses continuation 的完整 `previous_response_id` 只允许进入显式启用的 audit event；普通 access log 和 metrics 均不得记录该 ID。

`client` 字段使用非敏感 gateway client name；公开路由为 `public`，鉴权失败为 `unauthenticated`，未配置 gateway API key 时为 `unconfigured`。

日志中的 `path` 字段只保留已知路由。未知路由统一归一化为 `/__unknown__`，避免异常路径进入日志索引造成高基数。

日志格式和级别可配置：

```json
{
  "log": {
    "format": "json",
    "level": "info"
  }
}
```

支持的 `format`：

- `text`
- `json`

支持的 `level`：

- `debug`
- `info`
- `warn`
- `error`

## Agent 审计 JSONL

网关支持显式启用的本地 JSONL 审计模式，用于研究自己使用的第三方 agent 如何组织上下文、提示词、工具调用参数和响应。该模式不是默认 access log，默认关闭。

配置项：

```json
{
  "audit": {
    "enabled": false,
    "path": "audit/agent-trace.jsonl",
    "max_file_bytes": 0
  }
}
```

环境变量覆盖：

- `GATEWAY_AUDIT_ENABLED`: 支持 `1`、`true`、`yes`、`on`、`0`、`false`、`no`、`off`。
- `GATEWAY_AUDIT_PATH`: 覆盖 JSONL 文件路径。
- `GATEWAY_AUDIT_MAX_FILE_BYTES`: 覆盖单个审计文件大小上限；`0` 表示不轮转。

当 `audit.max_file_bytes` 大于 `0` 时，写入下一条事件前如果当前文件会超过阈值，网关会将当前文件轮转为 `<path>.1`，再创建新的当前文件。单条事件本身超过阈值时仍会写入，不丢弃事件。

客户端可以传入 `X-Agent-Trace-Id` 关联一次 agent session；未传入时使用网关 request id 作为 `trace_id`。

JSONL event 示例：

```json
{"timestamp":"2026-07-11T00:00:00Z","event":"request","request_id":"req_1","trace_id":"agent-run-1","path":"/v1/chat/completions","client":"default","external_model":"test-model","body":{"model":"test-model","messages":[{"role":"user","content":"hello"}]}}
{"timestamp":"2026-07-11T00:00:01Z","event":"response","request_id":"req_1","trace_id":"agent-run-1","path":"/v1/chat/completions","client":"default","external_model":"test-model","provider":"fake","upstream_model":"upstream-test-model","status":200,"duration_ms":42,"body":{"id":"chatcmpl_fake","object":"chat.completion","choices":[]}}
```

支持的 `event`：

- `request`: chat completions、completions 或 embeddings 请求体。
- `response`: 非流式成功响应体。
- `stream_chunk`: 流式 chat completions 或 completions chunk。
- `stream_done`: 流式 chat completions 或 completions 正常结束。
- `error`: 模型请求错误响应或流式读取错误。

`duration_ms` 字段记录从请求进入网关到该事件发生时刻的耗时（毫秒）。`request` 事件因在请求开始时记录，`duration_ms` 接近 0，受 `omitempty` 影响通常省略；`response`、`stream_done` 和 `error` 事件携带从请求开始到事件发生的累计耗时。

安全约束：

- 审计文件会记录完整请求和响应，可能包含 prompt、completion、tool schema、embedding input 和 embedding vector。
- 审计文件不得记录 `Authorization` header、gateway API key 或上游 API key。
- 审计模式仅用于本地、受控目录和自有研究流量；不要默认开启，也不要提交审计文件。

## Batches

网关支持 `POST /v1/batches` 创建批处理任务，`GET /v1/batches` 列出批处理任务，`GET /v1/batches/{batch_id}` 检索批处理，以及 `POST /v1/batches/{batch_id}/cancel` 取消批处理。

审计支持：请求事件记录 `input_file_id`、`endpoint`、`completion_window`；响应事件记录完整 Batch 对象。

路由：通过 `"batches"` 能力匹配模型。使用 `ResolveByCapability` 查找任意具备该能力的 provider。

## Files

网关支持 `POST /v1/files`（multipart form-data 上传）、`GET /v1/files`（列表）、`GET /v1/files/{file_id}`（检索元数据）、`DELETE /v1/files/{file_id}`（删除），以及 `GET /v1/files/{file_id}/content`（下载文件内容）。

上传安全约束：单文件最大 512 MiB，必须提供 `purpose` 字段和 `file` 字段。`filename` 从 multipart part header 中提取。

路由：通过 `"files"` 能力匹配模型。

## Fine-tuning

网关支持 `POST /v1/fine_tuning/jobs` 创建微调任务、`GET /v1/fine_tuning/jobs` 列出任务（支持 `after` 和 `limit` 查询参数）、`GET /v1/fine_tuning/jobs/{job_id}` 检索任务详情、`GET /v1/fine_tuning/jobs/{job_id}/events` 获取事件流、`POST /v1/fine_tuning/jobs/{job_id}/cancel` 取消任务，以及 `GET /v1/fine_tuning/jobs/{job_id}/checkpoints` 获取检查点列表。

路由：通过 `"fine_tuning"` 能力匹配模型。

## 配置自检

网关支持不启动 HTTP server 的配置自检模式：

```bash
open-ai-gateway check-config
```

或：

```bash
GATEWAY_CHECK_CONFIG=1 open-ai-gateway
```

自检会加载配置、应用默认值、执行配置校验，并以 snake_case JSON 字段输出 listen addr、gateway client、server runtime、log、rate limit、provider health、provider/model 摘要和 warning。gateway client 摘要只包含非敏感 `name`、可见模型白名单和限流覆盖；provider 摘要包含 `timeout_seconds` 和 API key 是否配置等非敏感状态；model 和 fallback 摘要会显示默认补齐后的有效 `upstream_model`；输出不得包含 API key 明文。
