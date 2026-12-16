# 构建 AI 网关的 Reasoning 桥接层：让 Codex 用上 DeepSeek 的思考模式

> 如何在一个 AI 网关上，用加密信封、厂商无关的中间表示、和可拔插的方言适配器，打通 OpenAI Responses API 与 DeepSeek thinking mode 之间的 reasoning 状态传递——同时保持无状态部署、跨实例续接、和安全第一的启动校验。

---

## 背景：两种 Reasoning 状态模型的对撞

如果你同时使用 Codex（OpenAI 的 AI 编程工具）和 DeepSeek，并且通过一个 AI 网关做协议转换，你很快就会撞上一堵墙。

Codex 使用 OpenAI 的 **Responses API**，它以无状态方式工作：`store:false`，不依赖服务端保存对话历史，而是在每次请求中重放先前返回的 Items。当 DeepSeek 返回 thinking mode 的推理内容后，Codex 将 reasoning item 原样回传——它把这个当成不透明的加密状态。

DeepSeek 的 **thinking mode** 则完全不同：它要求你在工具调用续接时，**原样回传** assistant 消息中的 `reasoning_content` 字段。这是明文，不是 opaque token。如果你把它丢了，DeepSeek 直接给你：

```text
The `reasoning_content` in the thinking mode must be passed back to the API.
```

问题很清晰：**两种截然不同的状态模型，如何在一个网关上打通？**

简单方案：
- ❌ **进程内缓存**：`store:false` 不保存、重启丢失、多实例不共享
- ❌ **每个 provider 独立实现 Responses bridge**：validation、SSE、工具关联、错误处理全部重复
- ❌ **配置化字段映射引擎**：thinking/tool-call 是有状态协议，不是字段重命名

我们需要的是一个安全、可扩展、无状态的架构。

---

## 架构：三层解耦，厂商无感

核心设计是 **"规范化 Conversation IR → Provider Dialect Adapter → HTTP Transport"** 三层流水线：

```text
Codex Responses Items（OpenAI wire format）
        ↓
  Responses Wire Codec（解析/生成 OpenAI 格式）
        ↓
  Gateway Conversation IR（厂商无关中间表示）
        ↓
  Provider Dialect Adapter（语义转换）
        ↓
  OpenAI-compatible HTTP Transport（传输）
        ↓
  DeepSeek Chat Completions
```

关键约束：**Responses handler 中不允许出现任何 DeepSeek 条件分支**。所有厂商差异被隔离在 Dialect 层。

### Conversation IR：一种语言，五种表达

中间表示只表达五类 Item，定义在 [internal/conversation/types.go](internal/conversation/types.go)：

```go
type Message struct {      // system / user / assistant 文本
    Role string
    Text string
}

type Reasoning struct {    // 网关内存中的推理明文 + 关联工具调用
    EnvelopeID       string
    Content          string      // DeepSeek reasoning_content 原文
    AssistantContent string
    CallIDs          []string    // 此轮推理关联的所有 tool call ID
    Route            RouteBinding // 固定到特定 provider
}

type FunctionCall struct {
    CallID              string
    Name                string
    Arguments           string
    ReasoningEnvelopeID string   // 反向引用所属的 reasoning
}

type FunctionOutput struct {
    CallID string
    Output json.RawMessage
}

type Opaque struct {           // 扩展点：未来 dialect 可定义专属元数据
    Kind string
    Data json.RawMessage
}
```

IR 层自带严格的校验逻辑（[validate.go](internal/conversation/validate.go)）：
- call ID 唯一性
- function call/output 配对
- reasoning envelope 的 call ID 集合必须与后续 function call turn **完全一致**
- 不允许跨 turn 配对、不允许重复 output、不允许丢失 call
- 旧的 tool history 缺少 reasoning → 返回明确错误，不伪造数据

你会发现 166 行校验代码没有一行知道 DeepSeek 或 Codex 的存在。它只对 conversation 语义负责。

### Dialect：一个接口，无限模型

```go
type Dialect interface {
    Name() string
    Capabilities() Capabilities
    BuildChatRequest(Request) (ChatCompletionRequest, error)
    ParseChatResponse(ChatCompletionResponse) (Response, error)
    NewStreamDecoder() StreamDecoder
}
```

首期注册了两个 dialect：

- **`openai-compatible`**：保持现有行为，不自动启用 thinking
- **`deepseek`**：处理 reasoning_content、thinking 参数、role 映射、tool_choice 约束

新增 Kimi 或 GLM？**只需注册一个新 dialect，不改 Responses handler 一行代码。**

---

## Reasoning Envelope：密文承载推理状态

这是整个方案中最"硬核"的部分。我们需要把 DeepSeek 返回的明文 `reasoning_content`，安全地交还给 Codex，让它在后续请求中原样回传。

### Wire 形状

网关返回给 Codex 的 reasoning item 长这样：

```json
{
  "id": "rs_...",
  "type": "reasoning",
  "summary": [],
  "encrypted_content": "gwre1.active.aGVsbG8..."
}
```

`gwre1` 是网关 reasoning envelope v1 的前缀。key ID（`active`）只用于选择解密密钥，不包含密钥材料。

### 加密方案：AES-256-GCM

严格的设计约束，全部基于 Go 标准库 `crypto/aes` + `crypto/cipher`：

```go
// 每次签发使用独立的随机 nonce
nonce := make([]byte, gcm.NonceSize())
io.ReadFull(rand.Reader, nonce)

// 加密
sealed := gcm.Seal(nil, nonce, plaintext, associatedData(binding))

// 组装 token
token := "gwre1." + keyID + "." + base64.RawURLEncoding.EncodeToString(nonce|sealed)
```

**AAD（附加认证数据）**绑定四个维度，使用长度前缀编码：

```go
func associatedData(binding Binding) []byte {
    // 依次追加: tokenPrefix, audience, client, externalModel
    // 每个字段: 4字节大端长度 + 内容
}
```

这意味着即使有人拿到一个合法的 envelope token，如果 audience、client name、或 external model 不匹配——**解密直接失败，统一返回 `invalid reasoning item`**，不泄露任何内部细节。

### Payload 结构

解密后的 payload 包含完整的上下文：

```json
{
  "v": 1,
  "id": "env_a1b2c3...",
  "route": {
    "dialect": "deepseek",
    "provider": "deepseek-primary",
    "upstream_model": "deepseek-v4-pro"
  },
  "client": "alpha-client",
  "external_model": "codex-model",
  "iat": 1722500000,
  "exp": 1722503600,
  "reasoning_content": "完整的 DeepSeek reasoning 原文...",
  "assistant_content": "助手可见的回复文本",
  "call_ids": ["call_1", "call_2"]
}
```

### 密钥轮换

Config 支持 active key + previous keys：

```json
{
  "reasoning_envelope": {
    "enabled": true,
    "audience": "ai-gateway-prod",
    "ttl_seconds": 3600,
    "active_key": {
      "id": "reasoning-2026-08",
      "key_env": "GATEWAY_REASONING_KEY"
    },
    "previous_keys": [
      {
        "id": "reasoning-2026-07",
        "key_env": "GATEWAY_REASONING_PREVIOUS_KEY"
      }
    ]
  }
}
```

- **active key**：签发 + 解密
- **previous keys**：仅解密
- 轮换后旧 key 保留至少一个 TTL，保证飞行中的 envelope 不失效

---

## Route Pinning：推理历史必须回到同一个 Provider

这是 reasoning 桥接中一个容易被忽视但其实非常关键的决策。

当一个请求携带了 reasoning envelope（tool call IDs 非空），说明这是一个**工具调用的续接**。此时，envelope 的 payload 中已经记录了它来自哪个 dialect/provider/model：

```go
type RouteBinding struct {
    Dialect       string
    Provider      string
    UpstreamModel string
}
```

**规则**：续接请求必须路由到完全匹配的 provider 和 model。如果该 provider 不可用——返回错误，不 fallback 到其他 provider。因为 reasoning content 是 DeepSeek 特定格式，换一个 provider 根本不知道如何处理。

只有当客户端不再携带任何 reasoning envelope（新 task 或旧 reasoning 已过期），才恢复正常的主路由 + fallback 行为。

```go
// PinnedRoute checks if the request is pinned to a specific route
func (request Request) PinnedRoute() (RouteBinding, bool, error) {
    // 遍历所有 Reasoning items，确认 route 一致
    // 如果有多个不同的 route → 报错
    // 如果有一个确定的 route → 固定到该 route
}
```

---

## Streaming：先缓冲，再签发

流式场景下，reasoning item 的发放有一个天然的时序矛盾：

- DeepSeek 在流式返回时，`reasoning_content` delta 和 `tool_calls` delta 交织出现
- reasoning envelope 需要绑定**全部** tool call IDs
- 但在收到最后一个 delta 之前，你不知道完整的 call ID 列表

我们的选择是 **buffer-until-finish**：

```go
if activeDialect.Capabilities().BufferStreamUntilFinish {
    // 将 text delta 全部缓冲
    // reasoning delta 只在内存中累计，不对外暴露
    // 等待上游 stream 完成
}
// Finish() 返回后，先签发 reasoning envelope
// 再按序发送: reasoning item → assistant message → function call items
```

这意味着 DeepSeek streaming 在 reasoning + tool call 场景下，Codex 客户端会先看到一个短暂的停顿（上游 turn 完成），然后连续收到所有事件。首期以语义正确性为优先，不追求最低的 tool-argument 延迟。

```go
// 固定输出顺序
// 1. response.output_item.added + done (reasoning)
// 2. response.output_item.added → content_part → text.delta → text.done (message)
// 3. response.output_item.added → arguments.delta → arguments.done (function_call, 按稳定顺序)
```

---

## 安全第一：启动时校验，不静默降级

这个项目的安全哲学在启动校验中体现得很彻底。

`buildReasoningSupport` 函数在网关启动时执行：

```go
func buildReasoningSupport(cfg *config.Config) (...) {
    // 1. 注册所有 dialect
    // 2. 遍历所有 model route，检查 reasoning_replay=true 的 route
    //    - dialect 必须存在
    //    - dialect 必须声明 ReasoningReplay 能力
    // 3. 如果任何 route 启用 reasoning_replay:
    //    - reasoning_envelope.enabled 必须为 true
    //    - active key env 必须存在且可解析为 32 字节
    //    - previous keys 同理
    // 配置错误 → os.Exit(1)，不启动
}
```

**设计原则**：配置错误导致启动失败，绝不静默关闭 reasoning 或降级为明文。这避免了"你以为 reasoning 在工作，实际上已经被静默丢弃"的隐蔽故障。

---

## 错误契约：粗粒度防探测

所有 envelope 打开失败对外暴露统一的错误信息：

| 内部原因 | 对外 HTTP | 对外消息 |
|---------|----------|---------|
| 格式/密钥/认证/过期错误 | 400 | `invalid reasoning item` |
| client/model/route 绑定不匹配 | 400 | `invalid reasoning item` |
| envelope call IDs 与 function calls 不匹配 | 400 | `reasoning item does not match function calls` |
| thinking tool history 缺少 reasoning | 400 | `reasoning item is required for this tool call` |
| 上游 tool call 缺少 reasoning | 502 | `provider returned an incomplete reasoning tool call` |

同一个 `invalid reasoning item` 覆盖了至少 5 种内部失败原因——这是有意为之，避免形成 token/key 探测 oracle。内部日志只记录 key ID 和 envelope ID 等非秘密元数据，不输出密钥、nonce、明文或完整 envelope。

---

## 测试覆盖

提交记录中几乎每个 `feat` 都配了对应的 `_test.go`。测试金字塔覆盖：

- **Envelope 单元**：AES-GCM round trip、随机 nonce 唯一性、active/previous key 轮换、tamper 检测、过期拒绝、binding 不匹配拒绝、大小限制
- **Conversation / Compat**：reasoning → function call → output 保序、并行 call ID 关联、output-before-call 拒绝、旧 tool history 缺失 reasoning 拒绝
- **DeepSeek Dialect**：reasoning effort 映射、thinking 参数发送、`tool_choice` 移除、assistant content 非 null、非流式输出顺序
- **集成测试**：`httptest` DeepSeek upstream 完成两轮 thinking + tool call、`stream:true` + `store:false`、双实例交替续接、不同 client/model 续接拒绝、route 不跨 provider fallback

```go
// 真实环境 smoke 测试：无 DEEPSEEK_API_KEY 时跳过，有 key 时覆盖 thinking + function tool
func TestResponsesDeepSeekStreamSealsReasoningBeforeFunctionCall(t *testing.T) {
    // 验证：
    // 1. raw reasoning 没有泄露到 SSE 中
    // 2. reasoning item 在 function call 之前发送
    // 3. envelope ID 匹配
}
```

---

## 可扩展性：从 1 到 N

整个架构的设计目标之一是：新模型接入**不需要修改核心 Responses handler**。

要接入一个新模型（比如 Kimi），你需要做的：

1. 在 `internal/provider/kimi/` 下实现 `Dialect` 接口
2. `ParseChatResponse` 中把 Kimi 的响应格式转为 conversation IR
3. `BuildChatRequest` 中把 conversation IR 转为 Kimi 的请求格式
4. 在 `cmd/gateway/main.go` 中注册：`registry.Register(kimi.NewDialect())`
5. 在配置中声明 route：

```json
{
  "models": {
    "codex-model": {
      "provider": "kimi",
      "upstream_model": "kimi-latest",
      "dialect": "kimi",
      "reasoning_replay": true
    }
  }
}
```

**完成。** Responses handler、streaming 逻辑、envelope 加密、审计、限流——所有这些都不需要碰。

---

## 关键设计决策回顾

| 决策 | 理由 |
|------|------|
| 规范化 IR 而非 provider-specific handler | 避免 validation/SSE/错误处理在每个 provider 中重复 |
| 加密 envelope 而非进程内缓存 | 支持 `store:false`、重启、多实例交替处理 |
| AES-256-GCM + AAD 绑定而非 Base64/明文 | 提供保密性、完整性、租户隔离 |
| stream buffer-until-finish 而非实时交付 | 保证 reasoning envelope 绑定所有 call ID |
| route pinning 而非跨 provider fallback | 语义完整性优先于可用性 |
| 启动时崩溃而非运行时静默降级 | reasoning 缺失是数据正确性问题，不应被吞掉 |
| 粗粒度外部错误而非精确诊断 | 防止 reasoning envelope 成为侧信道探测工具 |

---

## 总结

两天时间，20 个提交，约 5000 行新增代码。这条提交链从架构设计文档开始，经过加密信封、中间表示、方言适配器、API 编排，最终以流式加固和输出顺序修复收尾。

从工程角度看，这提供了一个完整的参考模板：**当你需要在多个 LLM provider 之间构建协议桥接时，如何设计一个既安全又可扩展的中间层**——规范化 IR 负责"说什么"，Dialect 负责"怎么说"，Envelope 负责"如何安全地携带跨轮次状态"，而启动校验保证"要么正确运行，要么不运行"。

---

*最后更新: 2026-08-02*
