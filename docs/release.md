# Release

本文记录 `open-ai-gateway` 的自动发布与手工发布流程。

## Versioning

使用 SemVer：

```text
MAJOR.MINOR.PATCH
```

示例：

```text
0.4.0
```

## 自动发布

推送 `v*` tag 会触发 `.github/workflows/release.yml`：

```bash
git tag -a v0.4.0 -m "Release v0.4.0"
git push origin v0.4.0
```

流水线会执行：

1. `make release-check` 完整验证。
2. 构建本地镜像并运行容器级 smoke（探活、鉴权、非流式 chat、SSE）。
3. 生成 `linux/amd64` 与 `linux/arm64` 二进制包、Docker Compose 部署包和 `SHA256SUMS`，并创建 GitHub Release。
4. 构建并推送多架构镜像 `ghcr.io/liujh617/open-ai-gateway:<version>`、`<major>.<minor>` 和 `latest`。

部署包产物：

```text
open-ai-gateway-deploy_<version>.tar.gz
open-ai-gateway_<version>_linux_amd64.tar.gz
open-ai-gateway_<version>_linux_arm64.tar.gz
SHA256SUMS
```

部署包用于一键安装，详见 [Deployment](deployment.md)。若 GHCR 包可见性为 private，下拉前需先 `docker login ghcr.io`；首次发布后可在 GitHub Packages 设置中改为 public。

## Preflight

在 WSL `Ubuntu-24.04` 中执行：

```bash
make release-check VERSION=0.1.6
```

`release-check` 会执行：

- `make verify`，包含 shell line ending 检查、普通测试、race 和 vet
- `make check-config`
- `make check-config-examples`
- `make build VERSION=<version>`
- `make smoke`
- `make smoke-responses-state`，离线验证文本和 function `previous_response_id` continuation
- `make smoke-rate-limit`
- `make smoke-azure`
- `make smoke-deepseek-skip`

reasoning 功能发布前还必须确认所有实例使用相同 audience 和 key 集合，旧 active key 已先加入 `previous_keys`，并在至少一个 envelope TTL 后再移除。`make smoke-deepseek` 的离线部分为必跑项；真实 DeepSeek smoke 在安全提供 `DEEPSEEK_API_KEY` 时运行。

## Changelog

发布前更新 [CHANGELOG.md](../CHANGELOG.md)：

1. 将 `Unreleased` 中的条目移动到目标版本。
2. 将版本日期改为发布当天日期。
3. 保留新的空 `Unreleased` 小节。

## Build

构建二进制：

```bash
make build VERSION=0.1.6
```

构建发布包与校验和：

```bash
make release-artifacts VERSION=0.4.0
```

输出位于 `dist/`，包含双架构二进制包、Docker Compose 部署包和 `SHA256SUMS`；脚本会拒绝把 `.env` 或本地 `config.json` 打入压缩包。

构建并验证本地镜像：

```bash
make docker-build VERSION=0.4.0 IMAGE=open-ai-gateway:0.4.0
make docker-smoke IMAGE=open-ai-gateway:0.4.0
```

## Verify Runtime Version

启动服务后检查：

```bash
curl -sS http://127.0.0.1:8080/version
```

确认：

- `version` 是目标版本。
- `commit` 是发布 commit。
- `build_time` 是 UTC 构建时间。

## Git Tag

```bash
git tag -a v0.1.6 -m "Release v0.1.6"
git push origin v0.1.6
```

## Notes

- 不要在 release artifact 中包含 `.env`、`config.local.json` 或任何真实 API key；`scripts/package-release.sh` 会检查并拒绝 `.env` 与 `config.json`。
- Docker 镜像发布前必须确认基础镜像来源符合部署环境要求；多架构镜像由 `docker/build-push-action` 构建并推送到 GHCR。
- 自动发布依赖 `GITHUB_TOKEN` 的 `contents: write` 与 `packages: write` 权限；工作流已声明。
