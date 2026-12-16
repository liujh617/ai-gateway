# SOP-004 版本发布

适用：发布新版本、交付镜像、部署到任何共享或生产环境。**未经人工授权不得部署生产。**

## 流程

```text
发布需求
  → 变更清单
  → 回归测试
  → 安全扫描
  → 编译
  → 打包（镜像）
  → 部署冒烟测试
  → 回滚验证
  → G4 发布门禁
  → 人工授权发布
```

## 步骤

### 1. 发布需求与变更清单

- 确认版本号（SemVer）与发布范围。
- 从 `CHANGELOG.md` 的 `Unreleased` 生成变更清单，按 Added/Changed/Fixed 分类。
- 列出对外契约变化、配置项变化、默认值变化、迁移要求。
- `CHANGELOG.md` 是唯一版本事实来源；`docs/release-notes/` 按 `vX.Y.Z-<slug>.md` 归档说明，不再使用会被覆盖的单文件。

### 2. 回归测试

在 WSL `Ubuntu-24.04` 执行：

```bash
make verify
```

包含行尾检查、gofmt、`go test ./...`、`go test -race ./...`、`go vet ./...`。

### 3. 安全扫描

- 密钥特征扫描：`bash scripts/gates/check-secret.sh`
- 依赖漏洞：`govulncheck ./...`（未安装时记录 `NOT_RUN`，G4 不得通过）
- 安全审查结论：SOP-003 的输出必须存在且无未处理 High。

### 4. 编译与打包

```bash
make build VERSION=<version>
make docker-build VERSION=<version> IMAGE=open-ai-gateway:<version>
```

确认：

- 二进制可执行，`CGO_ENABLED=0`。
- 镜像基于 distroless、非 root、单进程。
- 镜像内不含源码、配置、审计文件、密钥。

### 5. 部署冒烟测试

使用默认配置或发布配置启动，验证：

```bash
curl -sS http://127.0.0.1:8080/healthz
curl -sS http://127.0.0.1:8080/readyz
curl -sS http://127.0.0.1:8080/version
```

- `/version` 的 `version` = 目标版本，`commit` = 发布 commit，`build_time` 为 UTC。
- `make release-check` 全绿（含 7 个 smoke）。
- 默认配置无真实 API key 也能启动（fake provider）。

### 6. 回滚验证

- 记录回滚方式：回退镜像 tag / 回退二进制 + 配置。
- 确认回滚后 `/healthz`、`/readyz` 正常。
- 若本次变更涉及存储格式或加密 key，写清不能简单回滚的部分与前置条件。
- reasoning envelope key 轮换按 README 顺序执行：旧 key 先入 `previous_keys`，全实例同步后再切换 active，至少一个 TTL 后才移除旧 key。

### 7. G4 门禁

```bash
make gate GATE=G4 TASK=<id>
```

检查：G1–G3 通过、编译成功、镜像构建成功、默认配置可启动、部署冒烟通过、回滚方案存在、人工授权已记录。

### 8. 人工授权发布

- 列出待发布 artifact、目标环境、变更摘要、回滚方式。
- 由真实用户明确批准后才可推送镜像、打 tag、部署。
- Agent 不得自行批准，也不得把“用户之前同意过类似发布”当作本次授权。

## 交付物

- 发布变更清单
- 回归与安全扫描结果（真实命令与退出码）
- 构建产物与镜像标识（含 commit）
- 冒烟与回滚验证记录
- G4 证据与授权记录

## 禁止行为

- 未跑 `release-check` 就发布。
- 用 `VERSION=dev` 或 `COMMIT=unknown` 的产物发布。
- 在 artifact 中包含 `config.local.json`、`config.json`、审计文件或任何真实密钥。
- 跳过回滚方案，或声称“不需要回滚”。
- 由 Agent 自行执行 `git push`、打 tag 或部署生产。
