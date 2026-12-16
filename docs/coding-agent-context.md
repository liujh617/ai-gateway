# 编程智能体上下文组成分析

> 数据来源：本项目（`e:\code\ai-gateway`）上的 Claude Code 历史会话日志，
> 位于 `C:\Users\Administrator\.claude\projects\e--code-ai-gateway\`。
> 共 11 个主会话 JSONL（约 15.6 MB、7,207 条记录）+ 4 个子代理日志。
> Claude Code 版本 2.1.218 / 2.1.220 / 2.1.233，入口 `claude-vscode`。
>
> 一个有趣的元发现：这批日志里 `message.model` 全部是 `deepseek-v4-pro`——
> 即这套 Claude Code 实际接在本项目自建的 AI Gateway 后端上，日志本身就是网关最好的演示素材。

## 0. 30 秒速览：一次真实请求的上下文构成

来自真实日志（会话 `1dfb044d`，用户输入"如何运行当前项目"，首轮 `input_tokens=22274`），
按 token 体积画出的构成比例——**这就是模型每次请求"看到"的东西**：

```text
System Prompt（工具定义+CLAUDE.md 项目规则+环境说明，日志中不可见）
██████████████████████████████████████████████████  ~91%  ≈20,300 tok（反推）

注入状态（子代理清单 2,463 字符 + 技能清单 4,410 字符 + token 提醒）
████▍                                              ~8%   ≈1,700 tok（实测）

真人输入（"如何运行当前项目"，8 个字）
▏                                                  0.04% ≈8 tok（实测）
```

从第二轮开始，**工具结果**成为上下文增长主力——一次 `ls -la`（3,537 字符）
加一次 Glob 命中列表（8,408 字符）就 ≈3,000 tokens，是真人输入的 375 倍。

> 给别人看的三句话：
> 1. 你打的字不到上下文的 0.1%，大头是系统提示词（工具定义+项目规则）；
> 2. 智能体每用一次工具，文件内容和命令输出就整体堆进上下文；
> 3. todo 提醒、技能清单、token 余量这些"运行时状态"也会实时拼进去。

## 1. 一句话结论

会话日志层面的"上下文" = **对话消息**（用户输入 + 模型 text/thinking/tool_use）
+ **工具执行结果**（tool_result，文件内容与终端输出占大头）
+ **harness 注入的运行时状态**（attachment：todo 列表、token 余量、技能清单、IDE 文件变更等）
+ **环境元数据**（cwd、git 分支、版本、权限模式）。

而**系统提示词（含 CLAUDE.md/AGENTS.md 项目规则、工具定义、环境说明）不在会话日志里**——
它们只在每次 API 请求的 system 段中实时组装。

## 2. 上下文分层全景

一次发往模型的请求，上下文由以下部分组装（日志中可见的部分用 ✅ 标注）：

```
┌─────────────────────────────────────────────────────────┐
│ System Prompt（每次请求实时组装，不落盘）                  │
│  - 角色与行为约束（tone、安全规则、工具使用规范）           │
│  - 工具定义（Read/Edit/Bash/Grep/... 的 JSON Schema）     │
│  - 项目规则：CLAUDE.md / AGENTS.md 内容                   │
│  - 环境说明：OS、工作目录、日期                            │
├─────────────────────────────────────────────────────────┤
│ 对话消息（✅ 记录在 JSONL）                               │
│  user:      真人输入（少数）+ 工具结果回填（多数）          │
│  assistant: text（回复）/ thinking（推理）/ tool_use（调用）│
├─────────────────────────────────────────────────────────┤
│ 工具结果（✅ 记录在 JSONL，双份存储）                      │
│  tool_result 块 + toolUseResult 结构化副本                │
│  文件全文、命令 stdout/stderr、编辑后内容                  │
├─────────────────────────────────────────────────────────┤
│ 运行时状态注入（✅ attachment 记录）                       │
│  todo_reminder / total_tokens_reminder / skill_listing   │
│  edited_text_file / plan_mode / date_change / ...        │
├─────────────────────────────────────────────────────────┤
│ 环境元数据（✅ 每条记录携带）                              │
│  sessionId / cwd / gitBranch / version / permissionMode  │
└─────────────────────────────────────────────────────────┘
```

## 3. 日志记录结构（JSONL）

每行一条 JSON，`type` 字段区分记录类型。本项目 7,207 条记录的分布：

| type | 次数 | 说明 |
|---|---|---|
| assistant | 3402 | 模型输出（text / thinking / tool_use） |
| user | 1716 | 真人输入 + 工具结果回填（后者占绝大多数） |
| attachment | 609 | harness 注入的运行时状态（见第 5 节） |
| last-prompt | 381 | 本轮用户提示词快照 |
| queue-operation | 378 | 排队命令 / 任务通知 |
| ai-title | 282 | AI 生成的会话标题，如"排查网关token流量管控UI不可见" |
| file-history-snapshot / delta | 180 / 109 | 文件编辑历史快照（用于撤销/回滚） |
| mode | 90 | 模式切换记录 |
| system | 59 | API 错误与重试信息 |

关键顶层字段：

| 字段 | 含义 | 本项目实际值 |
|---|---|---|
| `sessionId` | 会话 ID（即文件名） | `1e701681-eda0-478d-8f69-...` |
| `uuid` / `parentUuid` | 消息链指针，构成对话树 | 首条 `parentUuid=null` |
| `cwd` | 工作目录 | `e:\code\ai-gateway`（5738 条）、`...\web\dashboard`（48 条） |
| `version` | Claude Code 版本 | `2.1.220`（3335）/ `2.1.233`（2114）/ `2.1.218`（337） |
| `gitBranch` | 当前 git 分支 | `master`（3665）/ `feature/observability`（2114） |
| `permissionMode` | 权限模式（仅真人输入记录） | `auto`（166）/ `acceptEdits`（16）/ `plan`（1） |
| `userType` / `entrypoint` | 账户类型 / 启动入口 | `external` / `claude-vscode` |
| `isSidechain` | 是否子代理分支 | 主会话 false，子代理 true |
| `effort` | 推理力度 | `max` |

> 值得注意：user 记录中真人输入是少数。代表性会话 144 条 user 记录里，
> 只有 **4 条**是真人输入（带 `origin.kind=human`），**140 条是工具结果回填**。
> 也就是说，智能体上下文的"体积"主要由工具结果而非人类对话构成。

## 4. 模型输出（assistant 消息）

`message.content[]` 块类型分布：**tool_use=1530、thinking=1385、text=488**。

- thinking 块：`{type, thinking, signature}`，模型显式推理过程，约占三分之一。
- tool_use 块：`{type, id, name, input}`，示例（截断）：
  `{"type":"tool_use","name":"Bash","input":{"command":"ls -la /e/code/ai-gateway",...}}`
- message 还携带 `model`、`stop_reason`、`usage`
  （`input_tokens / cache_read_input_tokens / output_tokens` 等，可用于核算 token 成本）。

工具调用分布（15 种，共 1530 次）——展示"智能体实际怎么干活"的好素材：

| 工具 | 次数 | 工具 | 次数 |
|---|---|---|---|
| Bash | 691 | Write | 37 |
| Edit | 328 | Glob | 18 |
| Read | 245 | TaskOutput / Agent / WebSearch 等 | ≤6 |
| Grep | 139 | AskUserQuestion | 2 |
| TodoWrite | 47 | | |

## 5. 运行时状态注入（attachment 记录）

新版 Claude Code（2.1.218+）把 IDE/宿主状态以独立 `attachment` 记录注入，本项目共 609 条：

| attachment.type | 次数 | 作用 |
|---|---|---|
| total_tokens_reminder | 378 | 提醒剩余 token 配额：`<total_tokens>15000000 tokens left</total_tokens>` |
| todo_reminder | 171 | 任务清单回显（内容 + 状态），驱动多步骤任务推进 |
| edited_text_file | 22 | 用户在 IDE 侧外部编辑过的文件回读（含文件名 + 代码片段） |
| skill_listing | 11 | 当前可用技能清单 |
| agent_listing_delta | 11 | 可用子代理类型增量的清单 |
| date_change | 6 | 跨天提醒：`{"newDate":"2026-08-17"}` |
| queued_command | 5 | 后台任务通知：`<task-notification><status>failed...` |
| plan_mode / plan_mode_exit | 2/2 | 进入/退出计划模式（含计划文件路径） |
| read_truncation_notice | 1 | Read 超长文件截断提示（首 75010 / 共 235624 字符） |

对照：旧版本（以及本会话所在的 Trae 环境）采用**内联 `<system-reminder>` 标签**注入同类信息，
本项目自己的审计记录 `audit/agent-trace.jsonl` 中保留了旧版注入样貌，例如：

```text
<system-reminder> Today's date is 2026-07-26 ... </system-reminder>
<ide_opened_file>The user opened the file ... </ide_opened_file>
<system-reminder data-role="user-context">
  <user_info> OS Version: win32 Shell: bash Workspace Folder: ... </user_info>
</system-reminder>
```

两种形态本质相同：**harness 把运行时环境状态动态拼进上下文**，只是落盘位置从内联变为独立记录。

## 6. 工具结果（上下文的体积大头）

工具结果**双份存储**：① user 记录内 `{"type":"tool_result","tool_use_id":...,"content":...}`；
② 顶层 `toolUseResult` 结构化副本。按工具形态：

| 工具 | toolUseResult 形态 | 内容 |
|---|---|---|
| Bash | `{stdout, stderr, interrupted, isImage,...}` | 命令输出全文 |
| Read | `{type:"text", file:{filePath, content}}` | 文件全文 |
| Write / Edit | `{type:"create"/"update", filePath, content}` | 写入/编辑后的完整内容 |
| 失败 | 纯字符串 | 如 `Error: Exit code 127 ... go: command not found` |

## 7. 系统提示词与项目规则为何不在日志中

日志中不存在 CLAUDE.md/AGENTS.md 内容注入。佐证：`CLAUDE.md` 字符串仅在
`skill_listing` 附件的技能描述文本里出现；模型需要项目规则时是用
`Glob(pattern:"CLAUDE.md")` 主动搜出来的。

结论：项目规则、工具定义、环境说明属于**每次 API 请求实时组装的 system 段**，
会话 JSONL 只落盘 user/assistant/工具消息与 attachment。
这意味着同一份日志在不同系统提示词配置下"回放"出的行为可能不同。

## 8. 子代理（subagent）日志

位置：`<主会话id>\subagents\agent-<agentId>.jsonl` + `.meta.json`
（如 `{"agentType":"Explore","description":"Explore dashboard frontend patterns","spawnDepth":1}`）。

与主会话的结构差异：

- `isSidechain=true`；新增 `agentId`、`attributionAgent`（如 `"Explore"`）字段。
- 首条 user 记录的 content 是**纯字符串**——父代理下发的任务提示词。
- 记录类型极简：只有 assistant / user / attachment 三种，没有宿主级记录
  （queue-operation、ai-title、file-history 等）。
- 本批 4 个子代理：Explore×3 + Plan×1，对应父会话 4 次 `Agent` 工具调用。

即：子代理拥有"干净"的独立上下文，只带任务描述，不带父会话历史——
这是控制上下文膨胀的典型手段。

## 9. 真实案例：一轮完整交互的上下文解剖

以下全部为本项目日志中的**真实记录**（会话 `1dfb044d-a77e-4425-9ad1-45a48cb5e731`，
2026-08-16 06:56 UTC，分支 `feature/observability`，Claude Code 2.1.233，
后端模型 `deepseek-v4-pro`，权限模式 `auto`，入口 `claude-vscode`）。
用户只问了一句话：**"如何运行当前项目"**（8 个汉字）。

### 9.1 时间线（日志逐行摘录，长内容已截断）

| 行号 | 记录类型 | 真实内容摘要 |
|---|---|---|
| 1-2 | queue-operation | 宿主记账：用户消息入队（不进模型上下文） |
| 3 | **user**（真人，`origin.kind=human`） | `如何运行当前项目` |
| 4 | attachment `agent_listing_delta` | 注入可用子代理清单：claude / claude-code-guide / Explore / general-purpose / Plan / statusline-setup |
| 5 | attachment `skill_listing` | 注入可用技能清单：`- dataviz: Use this skill whenever you are about to create ANY chart...` |
| 6 | attachment `total_tokens_reminder` | `<total_tokens>15000000 tokens left</total_tokens>` |
| 7 | file-history-snapshot | 宿主记账：编辑前文件快照（不进模型上下文） |
| 8 | assistant `[thinking]` | "The user is asking how to run the current project. Let me explore the project structure to understand what kind of project this is..." |
| 9 | assistant `[tool_use]` Bash | `{"command":"ls -la /e/code/ai-gateway","description":"List files in project root"}` |
| 10 | assistant `[tool_use]` Glob | `{"pattern":"{README*,Makefile,docker-compose*,go.mod,package.json,...}"}` |
| 11 | user `[tool_result]`（Glob） | 命中文件列表：`docs\plans\2026-07-26-anthropic-proxy-streaming-audit.md`、`.worktrees\...\AGENTS.md`… |
| 12 | user `[tool_result]`（Bash） | `ls -la` 完整目录输出（`total 10451 / drwxr-xr-x ... .agents ...`） |
| 13 | attachment `total_tokens_reminder` | `<total_tokens>14977421 tokens left</total_tokens>` |
| 14 | last-prompt | 宿主记账：本轮提示词快照（不进模型上下文） |
| 15-54 | （省略） | 继续多轮工具调用：读 README / Makefile / 验证 go 版本与构建… |
| 55 | assistant `[text]` | "go1.23.0 works at `/usr/local/go/bin/go`. Let me verify a build works, since earlier the PATH `go` (1.22.2) failed..." |

### 9.2 消息链（uuid → parentUuid，对话树的真实形状）

```text
user "如何运行当前项目"                        (7958977f) ← 根节点
└─ attachment agent_listing_delta             (d1e092ed)
   └─ attachment skill_listing                (aaf6cf2b)
      └─ attachment tokens=15,000,000         (8d5a496f)
         └─ assistant [thinking]              (8e76b3c7)
            └─ assistant [tool_use] Bash      (e6111254) ──┐
               └─ assistant [tool_use] Glob   (ffb53e78) ──┐│
                  └─ user [tool_result] Glob  (c75e31a9) ←─┘│ 并行结果各自
                     └─ user [tool_result] Bash(e15fa18c) ←──┘ 回挂对应调用
                        └─ attachment tokens=14,977,421 (f4b83dbd)
                           └─ ……继续下一轮工具调用直到 [text] 回答
```

三个值得指给同事看的细节：

1. **attachment 也在消息链上**：状态注入不是"日志旁边的备注"，而是挂进对话树、
   发请求时真正拼进上下文的消息。
2. **宿主记账记录没有 uuid**（queue-operation / last-prompt / file-history-*），
   它们不进模型上下文——日志里的记录 ≠ 全部都是上下文。
3. **并行工具调用的结果各自回挂**：Glob 结果挂 Glob 调用、Bash 结果挂 Bash 调用，
   模型能对上"哪次调用返回了什么"。

### 9.3 这一轮的 token 账单

- assistant 记录的 `usage`：`input_tokens=22274, output_tokens=305`
  （另含 `cache_read_input_tokens` 等字段，可精确核算成本）。
- 前后两次配额提醒：15,000,000 → 14,977,421，**这一轮共消耗 22,579 tokens**。
- 其中真人只贡献了 8 个汉字；其余全部来自：注入清单（agent/skill）+ thinking +
  工具调用 + 文件系统输出。这就是"上下文的大头是什么"的最直观证据。

## 10. 审计日志视角：网关抓到的完整请求体

Claude Code 本地日志看不到 system prompt 和工具定义（见第 7 节），但**网关审计日志
在 API 边界抓到的是完整请求体**，上下文的所有组成部分一目了然。

数据：`audit/agent-trace.jsonl`（5.96 MB，4,947 行）。事件分布 `stream_chunk=4884 /
request=30 / stream_done=28 / error=5`；路径 `/v1/chat/completions=4927 /
/v1/responses=20`；模型全部 `deepseek-v4-pro`。

### 10.1 示例记录（第 1050 行，真实内容摘录）

一次 Trae IDE 智能体经网关访问 DeepSeek 的请求，`request_id=dabb2413…`，
`stream=true`，`body` 含 6 条 messages + 24 个工具定义：

| # | role | 内容 |
|---|---|---|
| 1 | system | `"You are an interactive agent in the Trae IDE that helps the USER with software engineering tasks…"`（Trae 智能体系统指令） |
| 2 | user | **14 个 text 块**：13 个 `<system-reminder>` 注入 + 1 个真人输入 `<user_input> 今天是星期几？ </user_input>`（39 字符） |
| 3 | assistant | `"今天是 **2026 年 8 月 2 日，星期日**。"` |
| 4 | user | 8 个 text 块：7 个注入 + `/mcp` |
| 5 | assistant | 回复 MCP 服务器与工具清单表格 |
| 6 | user | 4 个 text 块：3 个注入 + `"这些MCP服务是在哪里配置的，如何添加新的MCP服务"` |
| tools | — | 24 个工具定义：Task, Skill, SearchCodebase, Glob, LS, Grep, Read, WebSearch, WebFetch, RunCommand, CheckCommandStatus, StopCommand, GetDiagnostics, DeleteFile, SearchReplace, Write, TodoWrite, AskUserQuestion, NotifyUser, OpenPreview, get_goal, create_goal, update_goal, run_mcp |

配对完成记录（第 1242 行 `stream_done`）：
`status=200, provider=deepseek, upstream_model=deepseek-v4-pro, duration_ms=3964`。

### 10.2 messages[1] 的 14 个 text 块——注入内容的活标本

用户只问了一句"今天是星期几？"（39 字符），这条 user 消息实际包含：

| 块 | 字符数 | 内容 |
|---|---|---|
| `<system-reminder>` | 237 | 用户在 IDE 打开的文件路径 |
| `<system-reminder>` | 551 | 终端状态（最大 5 个终端、当前 0 个） |
| `<system-reminder>` | 366 | todo list 当前为空的提醒 |
| `<system-reminder>` | 3,037 | **workspace rules：AGENTS.md 全文** |
| `<system-reminder>` | 385 | Response Language Settings（回复语言规则） |
| `<user_input>` | 39 | 今天是星期几？（真人输入） |
| … | … | 之后又重复出现 2 轮"reminder 组 + 同一 user_input"（客户端多轮拼装/重试痕迹） |

四个展示点：

1. **真人输入 39 字符 vs 注入 ~7,000 字符**——比例约 1:180，与第 0 节的构成图互相印证。
2. **项目规则（AGENTS.md）是随 user 消息注入的**（3037 字符的 `<rules>` 块），
   而不是只存在于 system prompt。
3. **同一句用户输入在消息里出现了 3 次**，每次都伴随一组重复 reminder——
   上下文浪费的真实案例。
4. **Trae 用内联 `<system-reminder>`，Claude Code 新版用独立 attachment 记录**，
   两种实现、同一本质：harness 把运行时状态动态拼进上下文。

## 11. 给同事演示的要点清单

1. **上下文 ≠ 聊天记录**：真人输入占比极小（144 条 user 中仅 4 条），
   主体是工具结果（文件内容、命令输出）和状态注入。
2. **项目规则在 system 段**：CLAUDE.md/AGENTS.md 每次请求实时组装，日志中不可见。
3. **运行时状态是动态注入的**：todo、token 余量、IDE 文件变更、日期、计划模式等。
4. **token 成本可从日志核算**：每条 assistant 记录带 `usage`
   （input / cache_read / output），配合本网关的 token 计量可直接对账。
5. **上下文工程手段可见一斑**：thinking 占比、TodoWrite 驱动多步任务、
   子代理隔离上下文、超长文件截断提示。
6. **隐私提示**：日志包含完整文件内容与命令输出，对外分享前需脱敏，
   不宜直接分发原始 JSONL。
