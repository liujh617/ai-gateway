# Provider 与 Dialect 适配

- 来源：`internal/provider/**`、ADR 0002
- 适用版本：2026-12
- 状态：已核对代码

## 类型

| 类型 | 说明 |
|---|---|
| `fake` | 开发与测试用，默认无配置时的 provider |
| `openai-compatible` | 通用 OpenAI 兼容上游 |
| `azure-openai` | deployment 形式 URL + `api-version` + `api-key` |
| `anthropic` | 原生 Messages API，需请求/响应/工具/流式转换 |

## dialect

- `internal/provider/dialect` 提供注册表；`deepseek` 是首个已验证 reasoning dialect。
- reasoning 请求链路：Responses items → wire codec → conversation IR → dialect registry → provider transport。
- 新增供应商应**注册 dialect**，不要在 Responses handler 里加 provider-name 分支。
- 带未完成 tool call 的 reasoning 有 route binding，API 层做 pinning，避免切到语义不兼容的 fallback。

## 适配器边界

provider adapter 负责：上游鉴权、HTTP 调用、请求响应转换、错误映射、超时与取消、必需 header。
不负责：handler 逻辑、网关侧鉴权、审计。

## 上游安全现状

- `base_url` 仅校验 scheme/host/无 query/fragment，无内网或云元数据拦截（已知 High，见 `sop/security-review.md`）。
- 上游错误 JSON 仅在 `Content-Type: application/json` 时解析。
- 上游错误体与成功体均有大小上限。

## 接入清单

1. 在 `internal/provider` 新子包实现接口。
2. 注册 dialect（如涉及 reasoning）。
3. 配置校验、schema、示例配置。
4. 冒烟脚本或 fake 上游测试。
5. 文档与 ADR。
