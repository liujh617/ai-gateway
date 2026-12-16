---
description: 启动版本发布 SOP（SOP-004）
agent: release
---

按 `sop/release-management.md` 准备发布：$ARGUMENTS

执行顺序：

1. 确认版本号（SemVer）与发布范围；`CHANGELOG.md` 是唯一版本事实来源。
2. 生成变更清单：Added / Changed / Fixed / Removed，标出契约与配置变化。
3. WSL Ubuntu-24.04 执行 `make verify` 与 `make release-check VERSION=<v>`。
4. 安全：`bash scripts/gates/check-secret.sh`，`govulncheck ./...`（缺失则 `NOT_RUN` 并阻断），确认无未处理 High。
5. `make build VERSION=<v>`、`make docker-build VERSION=<v> IMAGE=open-ai-gateway:<v>`。
6. 启动产物验证 `/healthz`、`/readyz`、`/version`，确认版本、commit、build_time。
7. 写回滚方案（含不可逆部分）。
8. `make gate G4 TASK=<id>`，按 `templates/release-notes.md` 输出发布说明。

然后停止，等待我人工授权。不要执行 `git tag`、`git push`、`docker push` 或部署生产。

未执行或失败的命令要如实标注，禁止写“基本可用”。
