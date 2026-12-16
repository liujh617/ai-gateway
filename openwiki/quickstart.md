---
type: guide
title: 快速上手
description: 在 WSL Ubuntu-24.04 中启动网关、发出第一个非流式与流式请求，并运行标准验证命令；同时标注两个会让人误判的本地陷阱。
tags: [quickstart, setup, wsl, verification]
verified:
  - by: openwiki/0.5.1
    at: 2026-12-13T08:34:51.719Z
sources:
  - id: openwiki-source-27aa50fb429d4d6620ab98df
    resource: repo://docs/local-verification.md
  - id: openwiki-source-d538a59f4a0d94c98c54d2a1
    resource: repo://docs/testing-environment.md
  - id: openwiki-source-a8910515ddd14810ad43f5c1
    resource: repo://internal/config/config.go
  - id: openwiki-source-e7c5bcbc8df9c3ef03d6d3be
    resource: repo://knowledge/troubleshooting/2026-12-13-local-smoke-false-failure.md
  - id: openwiki-source-012f2c78e3b1446dfc35803f
    resource: repo://Makefile
  - id: openwiki-source-23775c3de52f3ab95a13cb8b
    resource: repo://README.md
generated: { by: "opencode", at: "2026-12-13T08:34:51.719Z" }
---

# 快速上手

## 环境

- Host：Windows
- 发行版：WSL `Ubuntu-24.04`
- Go：以 `go.mod` 为准（当前 1.25）
- 工作目录：仓库在 WSL 中的挂载路径，例如 `/mnt/e/code/ai-gateway`

从 PowerShell 进入：

```powershell
wsl.exe -d Ubuntu-24.04 --cd /mnt/e/code/ai-gateway
```

或执行单条命令：

```powershell
wsl.exe -d Ubuntu-24.04 --cd /mnt/e/code/ai-gateway -- bash -lc "go test ./..."
```

## 启动（无需任何凭据）

```bash
make run
```

等价于用默认配置启动：fake provider、监听 `127.0.0.1:8080`、测试 key `test-gateway-key`、测试模型 `test-model`。

## 第一个请求

非流式：

```bash
curl -sS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer test-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","messages":[{"role":"user","content":"hello"}]}'
```

流式（应看到 `data: ...` 事件并以 `[DONE]` 结束）：

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer test-gateway-key" \
  -H "Content-Type: application/json" \
  -d '{"model":"test-model","stream":true,"messages":[{"role":"user","content":"hello"}]}'
```

## 探针与指标

```bash
curl -sS http://127.0.0.1:8080/healthz
curl -sS http://127.0.0.1:8080/readyz
curl -sS http://127.0.0.1:8080/version
curl -sS http://127.0.0.1:8080/metrics | head
```

## 标准验证

```bash
make verify                 # 行尾检查 + gofmt + test + race + vet
make check-config           # 默认配置自检
make check-config-examples  # 仓库示例配置自检
make smoke                  # fake provider 运行时契约
```

更多离线 smoke：`make smoke-responses`、`make smoke-responses-tools`、`make smoke-responses-state`、`make smoke-rate-limit`、`make smoke-azure`、`make smoke-deepseek-skip`。

## 两个本地陷阱

这两点会让人误以为代码坏了，实际是环境问题：

**1. `config.json` 会被自动加载。** 网关在没有 `GATEWAY_CONFIG` 时会在当前目录查找 `config.json`。仓库根若放有本地真实配置（例如启用了 `reasoning_envelope` 却未设置 `GATEWAY_REASONING_KEY`），服务会直接拒绝启动。

**2. `http_proxy` 会让本机 curl 走代理。** 若 shell 设置了 `http_proxy` 且 `no_proxy` 未包含 `127.0.0.1`，请求会被送到代理并返回 `503`，看起来像"服务返回 503"，实际服务可能根本没启动。

可靠的判定顺序：先 `ss -ltnp | grep 8080` 确认有监听，再 `curl -sv` 确认连的是谁，最后看网关日志。规避方式见[本地 smoke 假失败记录](../knowledge/troubleshooting/2026-12-13-local-smoke-false-failure.md)。

## 下一步

- 端点与错误语义：[OpenAI 兼容端点与错误语义](api.md)
- 分层结构：[模块边界与请求链路](architecture.md)
- 配置与容量：[配置、审计与容量边界](operations.md)
