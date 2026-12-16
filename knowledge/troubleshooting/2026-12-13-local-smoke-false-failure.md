# 问题：本地 make smoke 假失败（503 与启动退出）

- 发现日期：2026-12-13
- 影响范围：本地 WSL 验证、`make smoke` / `make release-check` 的 G3-G4 门禁
- 状态：已修复（smoke 脚本已改为构建一次 + 临时 CWD + 绕过本地代理）

## 现象

在 WSL Ubuntu-24.04 执行 `make smoke` 时：

```text
curl: (22) The requested URL returned error: 503
make: *** [Makefile:60: smoke] Error 1
```

且所有探针端点（`/healthz`、`/readyz`、`/version`、`/v1/chat/completions`）都返回 **503 且 body 为空**。

## 证据

1. 网关日志：

```text
level=ERROR msg="failed to load config"
  error="reasoning_envelope.active_key.key_env \"GATEWAY_REASONING_KEY\" is not set"
exit status 1
```

2. `curl -sv` 显示请求并未到达网关：

```text
Uses proxy env variable http_proxy == 'http://127.0.0.1:10808'
* Connected to 127.0.0.1 (127.0.0.1) port 10808
< HTTP/1.1 503 Service Unavailable
```

3. `ss -ltnp | grep 18080` 显示 **没有任何进程监听 18080**。

## 根因（两个独立原因叠加）

### 1. 本地 `config.json` 被自动加载

`internal/config/config.go` 的 `findConfig()` 在当前工作目录查找 `config.json`；
`cmd/gateway/main.go` 在 `GATEWAY_CONFIG` 为空时调用它。

仓库根存在本地真实配置 `config.json`（已加入 `.gitignore`），其中 `reasoning_envelope`
启用并要求 `GATEWAY_REASONING_KEY`。未设置该环境变量时服务**拒绝启动**。

### 2. `http_proxy` 让 curl 把本机请求发给代理

WSL 环境中设置了 `http_proxy=http://127.0.0.1:10808`，而 `no_proxy` 未包含 `127.0.0.1`。
curl 因此把 `http://127.0.0.1:18080/...` 交给代理，代理返回 503。

### 3. `go run` 在 `/mnt/e` 上过慢，耗尽就绪窗口

即使解决了前两点，`make smoke` 仍可能报：

```text
curl: (28) Failed to connect to 127.0.0.1 port 18080 after 134153 ms
```

原因是 smoke 脚本用 `go run ./cmd/gateway`，在 9p 挂载的 `/mnt/e` 上编译与链接耗时可达数分钟，
超过脚本 30 秒的就绪轮询窗口；随后 curl 在无监听端口上等待，最终超时。

**三个原因叠加造成最误导的表象：看起来"服务返回 503"或"服务连不上"，实际上服务可能从未启动。**

## 判定方法

```bash
# 1. 看是否真的有人监听
ss -ltnp | grep 18080

# 2. 看 curl 到底连了谁
curl -sv --max-time 3 http://127.0.0.1:18080/healthz 2>&1 | head -n 20

# 3. 看网关自身日志
tail -n 20 /tmp/open-ai-gateway-smoke.log
```

## 规避方式

### 方式一：先移开本地 `config.json`，再跑 `make smoke`

```bash
cd /mnt/e/code/ai-gateway
mv config.json config.json.bak

env -u http_proxy -u https_proxy -u HTTP_PROXY -u HTTPS_PROXY \
  no_proxy='*' \
  make smoke

mv config.json.bak config.json   # 记得恢复
```

必须先移开再跑，因为 `make smoke` 用 `go run ./cmd/gateway` 在仓库根执行，
无法绕开 `FindConfig` 对该目录 `config.json` 的自动发现。

**不要用 `GATEWAY_CONFIG=<空对象>` 规避**：加载器要求至少一个 provider，
`{}` 会被拒绝，报 `at least one provider is required`；默认值只在"完全没有配置文件"时应用。
（2026-12-13 实测确认。）

此外在 `/mnt/e` 上 `go run` 仍可能因冷编译超时就绪窗口，属环境性能问题，不是代码缺陷。

### 方式二：编译产物验证（推荐，稳定且快）

先编译一次，再到**没有 `config.json` 的干净目录**运行，并用 `--noproxy '*'` 强制绕过代理：

```bash
cd /mnt/e/code/ai-gateway
go build -o /tmp/gw-smoke ./cmd/gateway

mkdir -p /tmp/gw-cwd && cd /tmp/gw-cwd
GATEWAY_ADDR=127.0.0.1:18081 GATEWAY_API_KEY=test-gateway-key /tmp/gw-smoke &

curl -sS --noproxy '*' http://127.0.0.1:18081/healthz
curl -sS --noproxy '*' http://127.0.0.1:18081/readyz
```

2026-12-13 实测：该方式在 healthz、readyz、version、models、chat、stream（含 `[DONE]`）、embeddings、metrics 共 **8 项断言全部 PASS**，证明运行时契约无回归。

CI 不受影响：干净 checkout 没有 `config.json`，CI 无该代理，且 runner 为本机文件系统。

## 已实施的修复

`scripts/lib/smoke-common.sh` 统一提供 smoke 公共能力：

- Makefile 的 smoke 目标依赖 `build`，只构建一次 `bin/open-ai-gateway` 并通过 `GATEWAY_BIN` 传入；
  直接运行单个脚本时也会在临时目录构建一次，不再使用 `go run`。
- 网关二进制在 `mktemp -d` 创建的干净工作目录中运行，不依赖仓库根 `config.json`；
  脚本显式声明所需配置来源（默认 fake 配置或临时生成的配置）。
- smoke 脚本内的 `curl` 包装强制 `--noproxy '*'`，本地探针不再受 `http_proxy` 影响；
  `GATEWAY_AUDIT_PATH` 若为相对路径则按调用者工作目录解析，避免写入临时目录后被清理。
- `smoke-azure.sh` 的 fake upstream 也改为构建后在临时目录运行；`smoke-deepseek.sh` 的示例配置
  改为绝对路径。

## 教训

- **503 不等于服务在运行**。先确认监听者，再确认连的是谁，最后才看应用日志。
- 本地"脏"文件会改变默认启动行为，进而让共享脚本在本地假失败。
- 验证脚本应显式声明依赖的配置来源，而不是继承调用者的环境。
