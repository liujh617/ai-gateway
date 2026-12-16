# DeepSeek 原生支持 Responses API：给 Codex 装上"大脑"，网关如何锦上添花？

> 2026年8月，DeepSeek 正式宣布 Responses API 支持，Codex 用户终于可以直接使用 DeepSeek 的 thinking 模型。但你知道吗？在 API 网关的帮助下，这不仅仅是一次"直连"，而是一场隐私保护、跨实例续接、有状态会话的技术升级。

---

## 热点速递：DeepSeek 终于对 Codex 敞开怀抱

如果你是 AI 编程爱好者，最近一定被这个消息刷屏：

**DeepSeek API 现已支持 Responses API 格式，Codex 可以直接调用 DeepSeek 模型了！**

这意味着什么？

- ✅ **无需协议转换**：Codex 原生使用 Responses API
- ✅ **DeepSeek thinking 模式**：获得完整的推理能力
- ✅ **Function calling**：支持工具调用闭环
- ✅ **流式输出**：实时看到推理过程

最关键的是：**目前仅 `deepseek-v4-flash` 支持，`deepseek-v4-pro` 将在8月初上线**。

但就在大家都兴奋地开始直连 DeepSeek API 时，我却在思考一个问题：

**如果有一个 AI 网关，能否让这个组合发挥更大的价值？**

答案是可以，而且价值远超你的想象。

---

## 先看原生方案：DeepSeek 直接对接 Codex

让我们先看看最简单的方案：直接配置 Codex 连接 DeepSeek。

### 配置示例

在 Codex 配置文件中：

```json
{
  "model": {
    "api_key": "sk-your-deepseek-key",
    "base_url": "https://api.deepseek.com",
    "model": "deepseek-v4-flash"
  }
}
```

### 原生 API 行为

发送一个简单的请求：

```python
from openai import OpenAI

client = OpenAI(
    api_key="sk-xxx",
    base_url="https://api.deepseek.com"
)

response = client.responses.create(
    model="deepseek-v4-flash",
    input="帮我写一个 Python 快排"
)
```

**响应结构**（简化版）：

```json
{
  "id": "resp_xxx",
  "object": "response",
  "output": [
    {
      "type": "reasoning",
      "content": "用户要求写快速排序，我应该先确定..."  // 🔴 明文！
    },
    {
      "type": "message",
      "role": "assistant",
      "content": [{"type": "output_text", "text": "def quicksort(arr): ..."}]
    }
  ],
  "usage": {
    "input_tokens": 10,
    "output_tokens": 150,
    "output_tokens_details": {
      "reasoning_tokens": 50  // 推理 token 单独统计
    }
  }
}
```

### 关键问题：推理过程完全暴露

看到那个 `"type": "reasoning"` 了吗？这是 DeepSeek thinking mode 的核心——但它返回的是**明文**。

这意味着：

- ❌ **客户端可见**：Codex 用户可以看到完整的推理过程
- ❌ **日志记录**：reasoning 会被记录在客户端日志、网络传输中
- ❌ **续接暴露**：工具调用续接时，reasoning 明文在请求体中传输

更关键的是，DeepSeek 文档明确说明：

> **`previous_response_id` 不支持（无状态 API）**
> **`conversation` 不支持（无状态 API）**
> **`store` 不支持。响应中恒为 `store: false`**

也就是说，DeepSeek 原生 Responses API 是**完全无状态的**。

---

## 网关的价值：让无状态变有状态，让明文变密文

现在让我们看看，如果通过一个 AI 网关，会发生什么。

### 架构对比

**原生直连**：

```text
Codex → DeepSeek API
        ↓
    明文 reasoning
    无状态会话
    单实例
```

**网关代理**：

```text
Codex → Gateway → DeepSeek API
        ↓           ↓
    加密 envelope   明文 reasoning
    有状态会话      无状态 API
    跨实例共享      单实例
```

### 加密的 Reasoning Envelope

网关在 `internal/reasoningenvelope` 中实现了 AES-256-GCM 加密：

```json
{
  "output": [
    {
      "type": "reasoning",
      "id": "env_abc123...",
      "encrypted_content": "gwre1.active.aGVsbG8..."  // 🔒 密文！
    }
  ]
}
```

**关键设计**：

1. **加密 payload 包含完整上下文**：

```json
{
  "v": 1,
  "id": "env_abc123",
  "route": {
    "dialect": "deepseek",
    "provider": "deepseek-primary",
    "upstream_model": "deepseek-v4-flash"
  },
  "client": "codex-user",
  "external_model": "codex-deepseek",
  "iat": 1722500000,
  "exp": 1722586400,
  "reasoning_content": "用户要求...",  // 解密后可见
  "assistant_content": "def quicksort...",
  "call_ids": ["call_1"]
}
```

2. **AAD 绑定四个维度**：
   - `audience`：网关实例标识
   - `client`：客户端名称
   - `external_model`：对外模型名
   - `route`：provider + model + dialect

**这意味着**：即使有人拿到一个合法的 envelope token，如果 client 或 model 不匹配——**解密直接失败**。

3. **密钥轮换**：

```json
{
  "reasoning_envelope": {
    "active_key": {
      "id": "reasoning-2026-08",
      "key_env": "GATEWAY_REASONING_KEY"
    },
    "previous_keys": [
      {"id": "reasoning-2026-07", "key_env": "GATEWAY_REASONING_KEY_OLD"}
    ]
  }
}
```

---

## 跨实例续接：无状态 API 的"魔法"

这是网关最神奇的地方。

### 问题：DeepSeek 无状态

DeepSeek 原生 API 不支持 `previous_response_id`。如果你想在第二个请求中续接对话，必须手动回传所有历史消息。

### 解决：网关进程内存储

网关提供了 `response_store`（进程内存储）：

```json
{
  "response_store": {
    "ttl_seconds": 3600,           // 1小时过期
    "max_entries": 1000,           // 最多1000条
    "max_context_bytes": 4194304,  // 4MB
    "max_total_bytes": 67108864    // 64MB
  }
}
```

**使用方式**：

第一个请求：

```python
response = client.responses.create(
    model="codex-deepseek",
    input="写一个快排",
    store=True  # 网关保存响应
)

# 响应中包含 id
response_id = response.id
```

第二个请求（续接）：

```python
response = client.responses.create(
    model="codex-deepseek",
    previous_response_id=response_id,  # 🔥 自动加载历史！
    input="修改为降序排列"
)

# 网关自动：
# 1. 从 store 中读取第一条响应
# 2. 提取加密的 reasoning envelope
# 3. 解密 reasoning_content
# 4. 构建完整对话历史发给 DeepSeek
# 5. 加密新的 reasoning envelope 返回
```

### 跨实例共享

更厉害的是：**多个网关实例可以共享 reasoning envelope**！

只要配置相同的 `reasoning_envelope` 密钥：

```json
{
  "reasoning_envelope": {
    "enabled": true,
    "audience": "ai-gateway-prod",  // 所有实例相同
    "active_key": {
      "id": "reasoning-2026-08",
      "key_env": "GATEWAY_REASONING_KEY"  // 所有实例相同密钥
    }
  }
}
```

**场景**：

- Instance A 处理第一个请求 → 返回加密的 `env_abc123`
- 客户端续接请求路由到 Instance B
- Instance B 解密 `env_abc123` → 发给 DeepSeek → 续接成功！

这就是**无状态部署 + 跨实例状态共享**的魔法。

---

## Route Pinning：保证语义正确性

还有一个容易被忽视但非常关键的设计：**Route Pinning**。

### 问题：Fallback 可能破坏语义

假设你配置了 fallback：

```json
{
  "models": {
    "codex-model": {
      "provider": "deepseek-primary",
      "fallbacks": [
        {"provider": "openai-backup"}
      ]
    }
  }
}
```

如果 DeepSeek 返回 5xx，网关会 fallback 到 OpenAI。但问题是：**OpenAI 不知道如何处理 DeepSeek 的 reasoning 格式**！

### 解决：Route Pinning

当一个请求携带 reasoning envelope（tool call IDs 非空）时：

```go
type RouteBinding struct {
    Dialect       string  // "deepseek"
    Provider      string  // "deepseek-primary"
    UpstreamModel string  // "deepseek-v4-flash"
}

// 续接请求必须路由到完全匹配的 route
// 如果该 provider 不可用 → 返回错误，不 fallback
```

**设计哲学**：

- ✅ **语义正确性优先于可用性**
- ✅ **不 fallback 到语义不兼容的 provider**
- ✅ **只有当 reasoning 过期或不存在，才恢复正常的 fallback 行为**

---

## 实战：配置网关连接 DeepSeek

### 1. 最小配置

```json
{
  "addr": "127.0.0.1:8080",
  "api_key": "your-gateway-key",
  "reasoning_envelope": {
    "enabled": true,
    "audience": "ai-gateway-local",
    "active_key": {
      "id": "reasoning-2026-08",
      "key_env": "GATEWAY_REASONING_KEY"
    }
  },
  "providers": {
    "deepseek": {
      "type": "openai-compatible",
      "base_url": "https://api.deepseek.com",
      "api_key_env": "DEEPSEEK_API_KEY",
      "timeout_seconds": 120
    }
  },
  "models": {
    "codex-deepseek": {
      "provider": "deepseek",
      "upstream_model": "deepseek-v4-flash",
      "dialect": "deepseek",  // 关键！
      "reasoning_replay": true,  // 启用加密 envelope
      "capabilities": ["chat"]
    }
  }
}
```

### 2. 生成密钥

```bash
# 生成 32 字节随机密钥（base64url 编码）
openssl rand -base64 32 | tr '+/' '-_' | tr -d '='

# 设置环境变量
export GATEWAY_REASONING_KEY="<your-key>"
export DEEPSEEK_API_KEY="sk-xxx"
```

### 3. 启动网关

```bash
# 使用预编译可执行文件
GATEWAY_CONFIG=config.json ./gateway.exe

# 或使用 Makefile
make run GATEWAY_ADDR=127.0.0.1:8080 GATEWAY_API_KEY=your-gateway-key
```

### 4. 配置 Codex

在 Codex 配置中：

```json
{
  "model": {
    "api_key": "your-gateway-key",
    "base_url": "http://127.0.0.1:8080",
    "model": "codex-deepseek"
  }
}
```

### 5. 测试流式请求

```bash
curl -N http://127.0.0.1:8080/v1/responses \
  -H "Authorization: Bearer your-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "codex-deepseek",
    "stream": true,
    "input": "解释一下快速排序的时间复杂度"
  }'
```

**SSE 事件流**：

```
event: response.created
data: {"type":"response.created",...}

event: response.output_item.added
data: {"type":"response.output_item.added","item":{"type":"reasoning"}}

event: response.reasoning_text.delta
data: {"delta":"首先考虑最坏情况...","sequence_number":1}
// 🔒 网关已加密，客户端看到的是 encrypted_content

event: response.output_text.delta
data: {"delta":"快速排序的平均时间复杂度是...","sequence_number":2}

event: response.completed
data: {"type":"response.completed","response":{...}}
```

---

## 功能对比：原生 vs 网关

| 功能 | DeepSeek 原生 | 网关支持 | 说明 |
|------|--------------|---------|------|
| **Responses API** | ✅ | ✅ | 完整支持 |
| **Thinking mode** | ✅ | ✅ | DeepSeek thinking 模型 |
| **Function calling** | ✅ | ✅ | 工具调用闭环 |
| **Streaming** | ✅ | ✅ | SSE 流式输出 |
| **Reasoning 格式** | 明文 | 加密 | 🔒 网关加密保护 |
| **Privacy 级别** | 低 | 高 | 网关隐藏推理过程 |
| **`previous_response_id`** | ❌ | ✅ | 网关进程内存储 |
| **`conversation`** | ❌ | ✅ | 网关自动维护 |
| **跨实例续接** | ❌ | ✅ | 网关加密共享 |
| **Route pinning** | ❌ | ✅ | 网关防止语义错误 |
| **多 Provider** | ❌ | ✅ | 网关统一接入 |
| **审计 & Metrics** | ❌ | ✅ | 网关可观测性 |

---

## 最佳实践建议

### 1. 生产环境密钥管理

```json
{
  "reasoning_envelope": {
    "active_key": {
      "id": "reasoning-2026-08",
      "key_env": "GATEWAY_REASONING_KEY"
    },
    "previous_keys": [
      {"id": "reasoning-2026-07", "key_env": "GATEWAY_REASONING_KEY_OLD"}
    ]
  }
}
```

**轮换流程**：
1. 将旧 active key 放入 `previous_keys`
2. 将新 key 设置为 `active_key`
3. 部署到所有网关实例
4. 等待至少一个 TTL（如 24 小时）
5. 移除旧 key

### 2. 多实例部署配置

**所有实例必须配置相同的**：
- `reasoning_envelope.audience`
- `reasoning_envelope.active_key`
- `reasoning_envelope.previous_keys`

### 3. 监控指标

```bash
curl http://127.0.0.1:8080/metrics | grep reasoning
```

关键指标：
- `open_ai_gateway_tokens_total{type="reasoning"}` - 推理 token 使用量
- `open_ai_gateway_response_store_entries` - 存储的响应数量
- `open_ai_gateway_response_store_misses_total{reason="expired"}` - 过期的 reasoning

### 4. 日志审计

启用审计（仅用于研究）：

```json
{
  "audit": {
    "enabled": true,
    "path": "audit/agent-trace.jsonl"
  }
}
```

**注意**：审计日志可能包含完整 prompt 和 completion，仅建议在本地研究时启用。

---

## 扩展思考：从 DeepSeek 到更多模型

网关的核心价值在于：**一次接入，多方受益**。

### 接入新模型只需三步

假设你要接入 Kimi：

1. **实现 Dialect 接口**：

```go
// internal/provider/kimi/dialect.go
type kimiDialect struct{}

func (d *kimiDialect) Name() string { return "kimi" }

func (d *kimiDialect) BuildChatRequest(input Request) (ChatCompletionRequest, error) {
    // 转换 conversation IR → Kimi API 格式
}

func (d *kimiDialect) ParseChatResponse(response ChatCompletionResponse) (Response, error) {
    // 转换 Kimi API 格式 → conversation IR
}
```

2. **注册 Dialect**：

```go
// cmd/gateway/main.go
registry.Register(kimi.NewDialect())
```

3. **配置路由**：

```json
{
  "models": {
    "codex-kimi": {
      "provider": "kimi",
      "upstream_model": "kimi-latest",
      "dialect": "kimi",
      "reasoning_replay": true
    }
  }
}
```

**完成！** Responses handler、streaming、加密、审计——全部复用，无需修改一行代码。

---

## 总结：AI 网关的"三层价值"

通过 DeepSeek + Codex 这个案例，我们看到了 AI 网关的三层价值：

### 第一层：协议桥接
- ✅ 让 Codex 用上 DeepSeek thinking 模式
- ✅ 无需等待官方支持，网关即可适配

### 第二层：能力增强
- 🔒 加密 reasoning envelope → 隐私保护
- 🔄 跨实例续接 → 无状态部署 + 有状态体验
- 📌 Route pinning → 语义正确性保证

### 第三层：生态统一
- 🌐 多 provider 统一接入
- 📊 审计、metrics、限流、fallback
- 🔧 扩展机制：新模型只需实现 Dialect 接口

---

## 写在最后

DeepSeek 原生支持 Responses API，是一个重要的里程碑。它标志着 AI 编程工具正式进入"thinking era"——代码助手不仅能写出代码，还能展示推理过程。

而 AI 网关的价值，在于让这个组合发挥更大的威力：

**不仅仅是一次连接，而是一次安全、可扩展、可观测的技术升级。**

如果你正在使用 Codex + DeepSeek，不妨试试在中间加一个网关。你会发现，这不仅仅是一个代理，而是一个完整的"AI 会话基础设施"。

---

**相关链接**：
- [DeepSeek Responses API 文档](https://api-docs.deepseek.com/zh-cn/guides/responses_api/)
- [构建 AI 网关的 Reasoning 桥接层](./构建AI网关的Reasoning桥接层.md)
- [项目 GitHub](https://github.com/liujh617/ai-gateway)

---

*最后更新: 2026-08-02*