---
okf_version: "0.2"
---

# 文件

- [OpenAI 兼容端点与错误语义](api.md) - 网关对外提供的 OpenAI 风格端点清单、统一错误结构、HTTP 状态码映射，以及鉴权与限流的返回语义。
- [模块边界与请求链路](architecture.md) - 从客户端请求到上游模型的完整分层路径、各包职责边界，以及路由元数据集中维护带来的复用方式。
- [配置、审计与容量边界](operations.md) - 配置加载来源与优先级、审计数据的现状与 48 小时/100 MiB 目标之间的差距，以及主要缓存与队列的容量上限。
- [open-ai-gateway 总览](overview.md) - 一个 Go 实现的 OpenAI 兼容 API 代理，用统一内部模型隔离多家上游 provider，并承担鉴权、限流、审计、可观测与 Responses reasoning 桥接。
- [Provider 与 Dialect 适配](providers.md) - 上游 provider 的类型划分、adapter 的职责边界，以及用 dialect 注册表扩展 reasoning 方言而不是在 handler 里写供应商分支。
- [快速上手](quickstart.md) - 在 WSL Ubuntu-24.04 中启动网关、发出第一个非流式与流式请求，并运行标准验证命令；同时标注两个会让人误判的本地陷阱。
- [SSE 流式契约](streaming.md) - 下行 SSE 的格式要求与结束语义，以及上游 SSE 解析在行尾、事件边界、大小上限与取消传播上的处理规则。
