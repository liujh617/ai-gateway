# 当前架构与运行期边界

- 来源：代码只读审查（`internal/**`、`cmd/gateway/main.go`）
- 适用版本：`feature/observability` 分支，2026-12
- 状态：已核对代码，非推测

## 模块地图

```text
cmd/gateway/main.go            装配：config → router → detectors → intent → audit → limiter → api → dashboard
internal/routes                路径常量、方法表、public 标记（鉴权/限流/405/metrics 归一化共用）
internal/middleware            auth、rate_limit、logging、metrics、recovery、request_id、security_headers、user_context
internal/api                   handler：chat/completions/responses/embeddings/images/audio/moderations/files/batches/finetuning/realtime/anthropic_proxy
internal/compat                OpenAI 兼容类型、错误、Responses 转换
internal/conversation          规范化会话 IR 与 reasoning 校验
internal/router                外部模型 → provider / fallback
internal/provider              接口 + openai、azureopenai、anthropic、deepseek、dialect、httpx、fake
internal/reasoningenvelope     reasoning 加密信封（AES-256-GCM, TTL/大小上限）
internal/responsestore         Responses 进程内状态（TTL + LRU + 条数 + 字节上限）
internal/audit                 审计 JSONL、加密、PII、内容安全、intent client/policy
internal/alert                 告警队列、存储、限流、webhook/email/slack
internal/telemetry             OTel + Prometheus
internal/wsproxy               Realtime WebSocket 代理、连接限制、配额、observer
internal/dashboard             管理 API + go:embed 前端产物
internal/upstreamurl           base_url 规范化/校验
```

## 容量与生命周期现状

| 对象 | 上限 | 淘汰方式 | 备注 |
|---|---|---|---|
| Responses store | TTL 3600s / 1000 条 / 单条 4MiB / 总 64MiB | LRU + 惰性过期 | 达标，可作为其他组件的参照实现 |
| 审计 JSONL | 默认 `max_file_bytes=0`（不轮转） | 无 TTL；轮转仅保留当前 + `.1` | **不满足 48h / 100MiB 目标** |
| 告警存储 | 单文件 100MiB | 轮转文件不删除、无总量上限 | 长期累积；文件权限 0644 |
| 告警队列 | 硬编码 100 | 满时拒绝 | 不可配置 |
| 限流器 | 1 分钟固定窗口 | 惰性清理过期桶 | buckets map 无显式数量上限 |
| Realtime token | TTL 300s（上限 3600s） | 30s ticker 清理 | 条目数无上限 |
| wsproxy 配额 | 由配置传入，0 = 不限 | per-client map 只增不删 | 长跑进程需注意 |
| Reasoning envelope | TTL 3600s / 1MiB / 明文 512KiB / 256 items / 64 tool calls | 超限拒绝 | 默认关闭 |
| 请求体 | 1MiB（上传 512MiB，音频 25MiB） | MaxBytesReader | |
| 上游响应 | 10MiB | LimitReader | |
| Dashboard 审计读取 | 单行 16MiB | Scanner 上限 | |

## 已知文档漂移

- `architecture/overview.md` 的 provider 列表仍写 fake/openai/azure，实际已有 anthropic、deepseek、dialect、httpx。
- `go.mod` 为 Go 1.25；CI、Dockerfile、测试环境文档曾写 1.22，已于 2026-12 统一为 1.25。
- `RELEASE_NOTES.md`（v1.1.0）与 `CHANGELOG.md`（0.3.0 体系）版本号体系不一致；现以 CHANGELOG 为准。

## 维护方式

改动容量相关实现后，同步更新本表并运行 `bash scripts/gates/check-caps.sh` 复核。
