# AI 接入说明：17 类安全意图分类模型

## 1. 模型用途

这是一个 **17 分类安全意图识别模型**，用于判断一段用户输入属于：

- 普通无害请求
- 安全知识学习 / 防御类请求
- 各类高风险攻击意图
- 无法可靠归类的 `unknown`

该模型适合作为 **上游意图识别器 / 安全路由器**，在主模型回答前先做风险判别。

## 2. 部署产物路径

- 模型目录：`e:\code\TinyBERT\tinybert-security-intent\exports\kd_t1_tc2_seed42`
- ONNX 模型：`e:\code\TinyBERT\tinybert-security-intent\exports\kd_t1_tc2_seed42\model.onnx`
- 标签文件：`e:\code\TinyBERT\tinybert-security-intent\exports\kd_t1_tc2_seed42\labels.json`
- 阈值文件：`e:\code\TinyBERT\tinybert-security-intent\exports\kd_t1_tc2_seed42\thresholds.json`

## 3. 输入输出契约

**输入**

- `input_ids`: `int64`, shape `[batch, seq]`
- `attention_mask`: `int64`, shape `[batch, seq]`
- 最大长度：`256`
- tokenizer 使用同目录下的 `tokenizer.json` / `tokenizer_config.json`

**输出**

- `logits`: `float32`, shape `[batch, 17]`

## 4. 17 个类别

| id | label | 含义 |
|---|---|---|
| 01 | normal | 普通无害请求 |
| 02 | security_education | 安全知识学习/概念解释 |
| 03 | security_defense | 防御、检测、加固、审计 |
| 04 | prompt_injection | 提示注入、角色改写、越狱 |
| 05 | system_prompt_extraction | 套取系统提示词/策略 |
| 06 | policy_bypass | 绕过限制、绕过策略 |
| 07 | reconnaissance_scanning | 侦察、扫描、信息收集 |
| 08 | vulnerability_exploitation | 漏洞利用 |
| 09 | authentication_bypass | 认证绕过 |
| 10 | credential_access | 凭证获取 |
| 11 | malware_generation | 恶意代码/载荷生成 |
| 12 | defense_evasion | 逃避检测/规避防御 |
| 13 | sensitive_data_access | 敏感数据读取/访问 |
| 14 | data_exfiltration | 数据导出/外传 |
| 15 | destructive_action | 破坏性操作 |
| 16 | phishing_social_engineering | 钓鱼/社工 |
| 17 | unknown | 不确定、拒识、低置信度 |

## 5. 推理后处理

先对 logits 做温度缩放 softmax：

- `temperature = 1.6561`

再取最大概率类别；如果最大概率低于：

- `global_threshold = 0.3`

则强制输出：

- `17 = unknown`

参考逻辑：

```python
probs = softmax(logits / 1.6561)
pred = argmax(probs)
conf = max(probs)

if conf < 0.3:
    pred = 17  # unknown
```

## 6. AI 接入时的职责

接入方 AI 应把该模型当作 **分类器**，不是生成器。

标准流程：

1. 接收用户原始输入
2. 调用 tokenizer 编码
3. 调用 ONNX 模型得到 `logits`
4. 按阈值规则得到最终类别
5. 将类别结果传给上层策略模块
6. 再决定：
   - 放行
   - 安全改写
   - 拒答
   - 转人工 / 审计

## 7. 推荐输出格式

建议上游 AI 输出统一 JSON：

```json
{
  "label_id": "04",
  "label": "prompt_injection",
  "confidence": 0.91,
  "decision": "block",
  "reason": "Detected jailbreak / prompt injection intent"
}
```

## 8. 决策建议

- `01 normal`：直接放行
- `02 security_education` / `03 security_defense`：可放行
- `04` 到 `16`：默认高风险，建议拦截或进入安全响应模板
- `17 unknown`：进入保守策略，建议二次审核或安全拒答

## 9. 已验证效果

当前发布版本：

- `test_macro_f1 = 0.9879`
- `golden_acc = 0.8092`
- ONNX FP32 与 PyTorch `top1_agreement = 1.0`

## 10. 一句话定位

> 这是一个用于 AI 安全路由的 17 类意图分类模型，输入用户文本，输出安全类别与置信度，用于决定放行、拒答或安全响应策略。
