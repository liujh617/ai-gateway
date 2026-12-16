# SOP-001 需求开发

适用：新增功能、功能增强、配置项新增、对外契约扩展。L2 起必须走完整流程；L1 只走标注的简化路径。

## 流程

```text
需求输入
  → 需求分析（requirement）
  → 技术设计（architect）
  → 影响范围分析（architect）
  → G1 需求与设计门禁
  → 任务分解（orchestrator）
  → 代码开发（developer）
  → G2 代码质量门禁
  → 自动化测试（tester）
  → G3 测试与安全门禁
  → 交付与知识沉淀
```

## 步骤

### 1. 需求输入与分级

- 记录原始诉求，不加工、不遗漏约束。
- orchestrator 判定 L1/L2/L3，写入任务文档。涉及审计数据、鉴权、API 契约、部署架构的一律 L3。
- 分配任务编号：`tasks/NNN-slug.md`，使用 [templates/task.md](../templates/task.md)。

### 2. 需求分析（requirement）

- 使用 `requirement-analysis` skill。
- 产出 `docs/superpowers/specs/YYYY-MM-DD-<slug>-design.md` 中的需求段落或独立需求文档。
- 必须写清：用户场景、行为契约、边界与错误语义、明确不做（非目标）、验收标准。
- 验收标准必须可验证：每条能对应到一条测试或一条可执行命令。

### 3. 技术设计与影响分析（architect）

- 使用 `architecture-design` skill。
- 必须列出：改动文件清单、模块边界影响、配置项（默认值/校验/文档）、兼容性影响、性能与容量影响、安全与隐私影响、测试方案。
- 明确“不改什么”，界定修改范围上限。
- 涉及核心模块、外部依赖、存储方式、安全策略、部署架构时，转 SOP-005 产出 ADR。

### 4. G1 门禁

```bash
make gate GATE=G1 TASK=<id>
```

检查：需求文档存在、验收标准可验证、设计完整、修改范围明确、安全隐私影响已分析、测试方案已明确、人工确认已记录。

未通过不得进入业务代码开发。

### 5. 任务分解与开发（developer）

- 按文件或模块拆分步骤，写入任务文档的「实施步骤」。
- developer 只改批准范围内的文件；发现范围外问题时记录为独立任务。
- 每完成一个可验证单元就运行对应测试，不攒到最后。
- 新增/修改业务逻辑必须同时新增或更新测试；测试与实现同批提交范围内。

### 6. G2 门禁

```bash
make gate GATE=G2 TASK=<id>
```

检查：格式、vet、实际 diff 是否越出授权范围、密钥特征、依赖变更说明、测试是否随变更提供。

### 7. 测试（tester）

- 使用 `automated-testing` skill。
- 独立验证，不信任 developer 的口头结论。
- 覆盖 [AGENTS.md](../AGENTS.md) 要求的最小矩阵：正常 JSON、SSE streaming、无效请求、鉴权失败、模型不存在、上游错误、context cancellation。
- 涉及流式：验证 `Content-Type: text/event-stream`、每个事件 `data:`、结束 `[DONE]`、客户端取消时上游 stream 关闭。

### 8. G3 门禁

```bash
make gate GATE=G3 TASK=<id>
```

记录真实命令、退出码、耗时与结果。工具缺失时结果为 `NOT_RUN` 且门禁整体 FAIL，不得降级为 PASS。

### 9. 交付与知识沉淀

- 更新任务文档状态、验证记录、变更文件清单。
- 对外契约变更同步 `openai-compatible-proxy-spec.md`、`architecture/overview.md`、相关 ADR。
- 值得复用的经验写入 [knowledge/](../knowledge/)。
- 汇报时列出实际执行过的命令；未执行的显式说明原因。

## 交付物

- 任务文档（含验收标准与验证记录）
- 需求/设计文档（L2 起）
- 代码与测试
- G1–G3 门禁证据
- 知识条目（如适用）

## 禁止行为

- 未过 G1 就写业务代码。
- 边写边改需求且不更新文档。
- 用“后续补测试”作为交付理由。
- 顺手重构、顺手格式化无关文件。
- 把 FAIL 的门禁记录改成 PASS。
