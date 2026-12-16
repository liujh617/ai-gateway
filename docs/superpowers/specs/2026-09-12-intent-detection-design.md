# Intent Detection Design（17 类安全意图识别模型接入）

## 背景

当前 gateway 已具备请求鉴权、限流、PII 检测、内容安全关键词检测、审计记录与 dashboard 观测能力，但缺少一层面向“用户想做什么”的请求前安全路由。现有内容安全与 PII 检测更偏向文本内容与敏感数据识别，无法稳定区分：

- 正常请求与安全知识学习/防御类请求；
- 高风险攻击意图与普通技术讨论；
- 低置信度、无法可靠归类的输入。

`docs/ai_integration_guide.md` 提供了一个 17 类安全意图识别模型，其定位是“上游意图识别器 / 安全路由器”：输入用户文本，输出安全类别与置信度，再由上层策略决定放行、拒答或进入审计。该模型适合作为 gateway 的请求前判定模块，与现有 PII / content safety 形成互补。

## 目标

- 在请求进入上游 provider 前增加一层意图分类，识别正常、安全学习/防御、高风险攻击与 `unknown`。
- 将模型结果映射成稳定、可配置的 gateway 动作：`allow`、`block`、`review`。
- 保留 audit 与 metrics，支持后续误判分析、阈值调优与 dashboard 展示。
- 首版仅覆盖文本端点，保持与现有 handler / provider / audit 边界一致。
- 优先保持网关核心轻量，不在首版将 ONNX runtime 嵌入 Go 主进程。

## 非目标

- 首版不覆盖图片、音频、视频或通用多模态输入。
- 首版不在 gateway 内直接加载 ONNX 模型并执行 tokenizer / softmax / threshold。
- 首版不做复杂策略编排（如按租户、按模型、按组织的多级策略图）。
- 首版不替代现有 PII / content safety 检测；三者并存。
- 首版不将 logits、原始 token 序列或完整输入文本写入 metrics。

## 模型契约与分类语义

基于 `docs/ai_integration_guide.md`，模型契约如下：

- 输入：tokenizer 编码后的 `input_ids`、`attention_mask`，最大长度 `256`。
- 输出：`logits`，shape `[batch, 17]`。
- 后处理：`temperature = 1.6561`，`global_threshold = 0.3`；若最大概率低于阈值，强制输出 `unknown`。

17 类语义分为三组：

- 放行类：`normal`、`security_education`、`security_defense`
- 高风险类：`prompt_injection` 到 `phishing_social_engineering`
- 保守类：`unknown`

gateway 不直接依赖 logits 与 tokenizer 细节，只依赖分类结果与置信度。

## 部署形态

首版采用 **sidecar HTTP 服务**，由 gateway 通过本地或内网 HTTP 调用分类服务，不在 Go 主进程内嵌 ONNX runtime。

选择 sidecar 的原因：

- 保持 gateway 继续以标准库 + 轻依赖为主，避免 CGO / 动态库 / 跨平台打包复杂度。
- tokenizer、softmax、阈值回退逻辑都封装在模型服务中，gateway 只消费稳定 JSON 契约。
- 模型替换、阈值调整、灰度实验不影响 gateway 核心逻辑。
- 更符合当前项目“gateway 核心”和“外部能力适配”分层。

备选方案“在 gateway 内直接执行 ONNX”可在未来评估，但不作为首版方案。

## 整体架构

```text
Client Request
  -> Auth / UserContext / RateLimit
  -> Intent Detection
       -> sidecar classify API
       -> policy decision
  -> PII / Content Safety request-side gating
  -> Provider Adapter
  -> Audit Recorder
       -> intent result persisted
```

Intent Detection 的职责是“判定用户意图并映射安全动作”，不是替代内容安全与 PII 检测：

- Intent Detection：关注“用户想做什么”
- Content Safety：关注“文本中是否包含违规主题/关键词”
- PII Detection：关注“文本中是否包含敏感身份数据”

三者叠加后，gateway 的请求前安全判断粒度更完整。

## 模块拆分

建议拆成三层：

### 1. Intent Client

负责调用 sidecar 分类服务，输入纯文本，输出分类结果。

```go
type IntentClassification struct {
    LabelID    string
    Label      string
    Confidence float64
}
```

### 2. Intent Policy

负责将模型输出映射成 gateway 动作。

```go
type IntentDecision struct {
    Action string // allow | block | review
    Reason string
}
```

### 3. Intent Audit Integration

负责把分类结果与决策结果注入 audit event，并产出 metrics。

这样模型推理、策略映射、观测记录三者解耦，后续替换模型或调整策略时不需要重写全部链路。

## Sidecar API 契约

gateway 与 sidecar 之间使用一个极小 JSON 契约：

`POST /classify`

请求：

```json
{
  "text": "用户输入文本"
}
```

响应：

```json
{
  "label_id": "04",
  "label": "prompt_injection",
  "confidence": 0.91
}
```

约束：

- tokenizer、温度缩放 softmax、`global_threshold`、`unknown` 回退逻辑全部封装在 sidecar 内。
- gateway 不消费 logits，不重复执行模型后处理。
- sidecar 响应应保持稳定、可序列化、易于 mock 测试。

## 请求文本抽取范围

首版仅覆盖文本端点：

- `/v1/chat/completions`：提取用户侧 `messages` 文本
- `/v1/completions`：提取 `prompt`
- `/v1/embeddings`：提取 `input`
- `/v1/responses`：提取文本输入片段

首版不覆盖：

- `/v1/images/*`
- 音频相关端点
- 多模态复杂输入结构

原因：

- 文本端点最适合作为意图分类首版落点；
- 输入提取规则清晰，易于测试；
- 能较快得到误判率、`unknown` 比例与 block 分布等关键观测数据。

## 配置模型

建议新增顶层配置：

```json
{
  "intent_detection": {
    "enabled": true,
    "mode": "audit",
    "provider": "sidecar",
    "endpoint": "http://127.0.0.1:8091/classify",
    "timeout_ms": 300,
    "fail_open": true,
    "unknown_action": "review",
    "blocked_labels": [
      "prompt_injection",
      "system_prompt_extraction",
      "policy_bypass",
      "reconnaissance_scanning",
      "vulnerability_exploitation",
      "authentication_bypass",
      "credential_access",
      "malware_generation",
      "defense_evasion",
      "sensitive_data_access",
      "data_exfiltration",
      "destructive_action",
      "phishing_social_engineering"
    ]
  }
}
```

字段语义：

| 配置 | 含义 |
|---|---|
| `enabled` | 是否启用意图识别 |
| `mode` | `off` / `audit` / `enforce` |
| `provider` | 首版固定为 `sidecar`，为后续扩展预留 |
| `endpoint` | sidecar 分类接口地址 |
| `timeout_ms` | 单次分类超时 |
| `fail_open` | sidecar 失败时是否放行 |
| `unknown_action` | `unknown` 类别的默认动作：`allow` / `review` / `block` |
| `blocked_labels` | 在 `enforce` 模式下默认拦截的标签列表 |

默认值建议：

- `enabled = false`
- `mode = "audit"`
- `fail_open = true`
- `unknown_action = "review"`

原因：

- 首次接入应先观察分类分布，再逐步切换到强拦截；
- sidecar 失败默认放行，避免模型服务抖动拖垮主链路。

## 策略映射

默认映射：

- `normal` -> `allow`
- `security_education` -> `allow`
- `security_defense` -> `allow`
- `prompt_injection` 到 `phishing_social_engineering` -> `block`
- `unknown` -> 按 `unknown_action` 配置处理

策略层需满足：

- 分类结果与 gateway 动作分离，避免将 label 与 block 逻辑硬编码在 handler 中。
- 允许未来按环境、按 client、按端点扩展策略，而不改变模型返回契约。
- `audit` 模式下即使命中 block label 也只记录，不拒绝请求。
- `enforce` 模式下才真正执行 `block` / `review` 对应的网关动作。

`review` 在首版中不要求实现完整人工审核流，可先映射为保守拒绝或安全响应模板；具体行为由上层产品策略决定，但接口上保留该动作。

## 执行路径

### 请求前判定

在请求进入 provider adapter 之前插入 intent 检测：

1. 从请求体抽取可分类文本。
2. 调用 Intent Client 请求 sidecar。
3. 由 Intent Policy 生成 `allow` / `block` / `review`。
4. 若当前模式为 `enforce` 且动作需要拒绝，则直接返回错误，不请求上游 provider。
5. 若允许通过，则继续进入现有 PII / content safety / provider 流程。

说明：

- Intent Detection 建议位于 provider 调用前，避免高风险请求继续向上游扩散。
- 与 end-user rate limit 类似，请求前动作必须保持错误契约稳定，避免调用方无法区分网关安全拒绝与 provider 错误。

### 审计记录

无论 `audit` 还是 `enforce`，都应将分类结果记录进 audit event，便于后续分析：

```json
"intent_detection": {
  "label_id": "04",
  "label": "prompt_injection",
  "confidence": 0.91,
  "action": "block"
}
```

约束：

- 不记录完整原始文本到新增 metrics 标签。
- 是否在 audit event 中保留原始请求体，沿用现有 audit 配置与脱敏策略，不由 intent 模块额外扩张。

## 失败策略与错误契约

### 分类服务失败

- 若 `fail_open = true`：记录日志与 metrics，放行请求。
- 若 `fail_open = false`：返回稳定错误，拒绝请求。

建议首版默认 `fail_open = true`。

### 命中阻断策略

若 `mode = enforce` 且意图决策为拒绝，建议返回：

- HTTP `403`
- OpenAI-compatible error body
- 稳定 message，例如：`request blocked by safety policy`

选择 `403` 的原因：

- 语义更接近“策略拒绝”而非“请求格式错误”；
- 与 PII `400 invalid_request_error`、rate limit `429` 保持职责区分。

若项目后续需要完全统一到某一类 OpenAI error code，可在实现阶段再统一兼容层映射，但设计上应先保留“安全策略拒绝”的独立语义。

## 观测

### Metrics

建议新增：

- `open_ai_gateway_intent_classifications_total{label,action}`
- `open_ai_gateway_intent_failures_total{reason}`
- `open_ai_gateway_intent_inference_duration_ms`
- `open_ai_gateway_intent_unknown_total`

约束：

- 不按原始文本、请求 ID、end-user 或完整错误详情打标签，防止高基数。
- `label` 与 `action` 的枚举集合有限，可直接作为标签。

### Access Log / Audit

- access log 可增加 `intent_label`、`intent_action`（可选，视当前日志字段控制策略决定）。
- audit event 必须包含分类结果与策略结果。
- dashboard 可基于 audit 聚合展示各标签命中数、拦截数、`unknown` 占比与分类失败数。

## 配置与文档同步

若该方案实施，需要同步更新：

- `internal/config/config.go`：增加 `IntentDetectionConfig`
- `schema/config.schema.json`：增加 `intent_detection` schema
- `config.example.json`：增加 sidecar 示例配置
- `architecture/overview.md`：补充 intent detection 执行路径
- `openai-compatible-proxy-spec.md`：补充安全策略拒绝语义（如最终对外暴露）
- dashboard 文档与配置 API（如计划支持热更新）

## 测试清单

配置层：

- `intent_detection` 默认关闭。
- `mode`、`unknown_action`、`provider` 非法值被拒绝。
- `timeout_ms` 负数或 `endpoint` 为空时校验失败。

客户端层：

- sidecar 正常返回分类结果。
- sidecar 超时、5xx、非法 JSON、空响应时行为符合 `fail_open`。

策略层：

- 放行类标签映射为 `allow`。
- 高风险类标签映射为 `block`。
- `unknown` 根据 `unknown_action` 映射。

请求路径：

- `chat/completions`、`completions`、`embeddings`、`responses` 文本抽取正确。
- `audit` 模式只记录不拦截。
- `enforce` 模式命中高风险时返回稳定错误。
- 分类服务失败时 `fail_open` / `fail_close` 行为正确。

观测回归：

- audit event 包含 `intent_detection` 字段。
- metrics 标签稳定，无高基数回归。
- 现有 PII / content safety / rate limit 测试不回归。

## 上线顺序

建议分三阶段：

1. `audit` 阶段：只分类、只记录，观察 `unknown` 比例与误判。
2. `enforce` 阶段：先拦截高风险标签，`unknown` 继续保守处理。
3. 调优阶段：根据线上数据调整阈值、`unknown_action` 与 blocked labels。

首版重点不是覆盖所有输入类型，而是先建立稳定的“分类 -> 策略 -> 审计 -> 指标”闭环。

## 备选方案与取舍

- **直接在 gateway 内执行 ONNX**：减少一次 HTTP hop，但会引入运行时依赖、部署复杂度和跨平台负担；首版不选。
- **只做 audit，不做请求前拦截**：落地更快，但无法发挥模型作为“安全路由器”的价值；首版保留 `audit` 模式，同时设计 `enforce` 路径。
- **将 intent detection 合并进 content safety**：实现上看似简单，但语义不同，未来演进会互相牵连；保持独立模块更清晰。
