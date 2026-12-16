# 拆了三条 Agent 通信记录后，我发现了 Skill 系统的三种设计哲学

> WorkBuddy 把 Skill 当孩子养，Claude Code 把 Skill 当同事用，Codex 把 Skill 当插件市场运营——同一个概念，三种截然不同的架构选择。

---

上篇[扒了 WorkBuddy 的 trace](https://mp.weixin.qq.com)之后，有读者问我：其他 Agent 的 Skill 机制是不是也长这样？

为了回答这个问题，我翻出了三条完整的 Agent-LLM 通信记录——WorkBuddy、Claude Code、Codex——每条都记录了从 system prompt 到最后一个 token 的全部细节。读完我发现：**Skill 这个概念在三家产品里走了三条完全不同的技术路线。**

---

## 一、三条 Trace，三个世界

先看三条 trace 的基础数据：

| | WorkBuddy | Claude Code | Codex |
|---|---|---|---|
| Trace 行数 | 2,071 | 29,032 | 425 (纯 Codex 部分) |
| API 格式 | OpenAI Chat | Anthropic Messages | Codex Responses |
| 端点 | `/v1/chat/completions` | `/v1/messages` | `/v1/responses` |
| 指令角色 | `system` | `system` | `developer` |
| 总工具数 | 40 | 26 | 14 |
| Skill 数量 | 13 | 11 | 12 |
| **Skill 调用次数** | **0** | **0** | **0** |

最后一行很讽刺——三条 trace 里，没有任何一个 Agent 真正调用过 Skill 工具。但这不是重点，重点是**它们各自用完全不同的方式把 Skill "塞"进了 LLM 的上下文中。**

---

## 二、WorkBuddy：策略与清单的双层解耦

WorkBuddy 把 Skill 拆成两层，分别注入到请求的不同位置。

**第一层——System Prompt 中的 `<agent_skills>`（7,206 字符）**：

这一段只管"行为规范"，不管具体有哪些 Skill：

```
Before replying, scan the available skill list.
If a skill matches, you MUST load it with the Skill tool.

CRITICAL — Search for Skills before giving up:
You MUST call Skill with command "find-skills" BEFORE
composing any reply. It is forbidden to say "I can't do this"
without first calling find-skills.
```

然后是三个环环相扣的机制：

- **Accumulation**：完成 8+ 步的复杂任务后，必须立即保存为 Skill——"不允许跳过，不允许问用户要不要"
- **Reflection**：如果用过 Skill，回复前必须反思——有没有过时、错误、遗漏？
- **Correction**：发现问题立即修复——"永远不要问用户，永远不要延迟"

还有 P0/P1/P2 三级安全审计。安装新 Skill 前必须加载 `skills-security-check` 做审查。

**第二层——Skill 工具描述中的 `<available_skills>`（6,189 字符）**：

这里才是真正的"产品目录"。13 个 Skill 的名称、描述、触发条件、SKILL.md 文件路径，全部嵌在 Skill 工具（40 个工具中的第 36 号）的 function description 里。

```
System Prompt  →  策略层: "什么时候用、怎么用、用完了做什么"
Skill Tool     →  清单层: "有哪些、叫什么、文件在哪"
```

**增删一个 Skill？改一下工具描述就生效。策略不变。**

---

## 三、Claude Code：一切都在 System Prompt 里

Claude Code 的选择几乎是 WorkBuddy 的镜像反转。

它的 System Prompt 只有 7,043 字符（WorkBuddy 的六分之一），但 Skill 列表**直接写在这里面**——不在工具描述中：

```
The following skills are available for use with the Skill tool:

- dataviz: Use this skill whenever you are about to create ANY
  chart, graph, plot, dashboard... Triggers on: "chart", "graph",
  "plot", "data viz", "visualization", ...

- claude-api: Reference for the Claude API / Anthropic SDK...
  TRIGGER — read BEFORE opening the target file
  SKIP only when another provider is being worked on...
```

而 Skill 工具本身是一个**纯泛化分发器**（约 1,200 字符），完全不知道有哪些具体 Skill：

```
Invoke a skill.
- skill: exact name from the listing
- args: optional arguments to pass through
Only names from the listing are valid.
```

架构图完全反过来：

```
System Prompt  →  策略 + 清单: "有哪些" + "什么时候用"
Skill Tool     →  纯管道: 接收名称和参数，转发执行
```

Claude Code 没有 Accumulation、没有 Reflection、没有安全审计、没有"强制调用"规则。Skills 的触发完全靠关键词匹配——每个 Skill 描述里都有一段 `Triggers on:`，列出触发词。有些甚至还设计了**排除触发器**，比如 `claude-api` 的：

```
SKIP only when: OpenAI/GPT/Gemini/Llama/Mistral/Cohere/Ollama
named in the query
```

**这是一种更"信任模型"的设计——Agent 告诉你工具在哪，用不用、什么时候用，你自己判断。**

---

## 四、Codex：插件生态中的一等公民

Codex 的路线又不一样。它的 Skill 机制藏在 `developer` 消息（不是 `system`）的第四层分块中。

Codex 把一条 developer 消息拆成四块独立注入：

```
Developer Message:
  Part 0: <permissions instructions>     — 沙箱策略
  Part 1: <collaboration_mode>           — 协作模式
  Part 2: <plugins_instructions>         — 插件体系
  Part 3: <skills_instructions>          — ★ Skill 目录
```

Part 3 的 `<skills_instructions>`（5,926 字符）定义了 Codex 的 Skill 体系。但这里的 Skill 不是独立概念——它**长在 Plugin 生态上**：

```
.codex/
├── skills/.system/          ← 系统 Skill
│   ├── imagegen/            ← 文生图
│   ├── openai-docs/         ← 文档检索
│   ├── plugin-creator/      ← 插件脚手架
│   ├── skill-creator/       ← Skill 脚手架
│   └── skill-installer/     ← Skill 安装器
└── plugins/cache/           ← 插件缓存
    ├── openai-bundled/
    │   └── browser/         ← 浏览器控制插件
    └── openai-primary-runtime/
        ├── documents/       ← Word 文档
        ├── pdf/             ← PDF 处理
        ├── presentations/   ← PPT/Google Slides
        └── spreadsheets/    ← Excel 表格 + 实时控制
```

Codex 为每个 Skill 定义了**源定位器类型**：

- `file` — 宿主机文件系统中的 SKILL.md
- `environment resource` — 执行环境拥有的资源
- `orchestrator resource` — 编排器管理的非文件资源
- `custom resource` — provider 自身的访问机制

Skill 命名也用了命名空间隔离（`browser:control-in-app-browser`、`spreadsheets:excel-live-control`），自然支持第三方插件贡献同名 Skill。

**最关键的差异：Codex 没有独立的 Skill 工具。** 在它的 14 个工具中，你找不到 `Skill`。Skill 推测是通过 `multi_agent_v1` namespace 或 `shell_command` 间接调用的——这也解释了为什么 Skill 是"插件生态系统的一部分"而不是"Agent 的独立能力"。

---

## 五、三向对比：同一概念，三种设计哲学

```
                     WorkBuddy            Claude Code           Codex
────────────────────────────────────────────────────────────────────────
Skill 清单位置       Tool description      System prompt         Developer msg
                                              内联列表              Part 3

Skill 工具           有 (独立 #36)         有 (泛化分发器)       无

Skill 调用方式       Skill(skill="x")      Skill(skill="x")     推测 multi_agent
                                                                或 shell_command

生命周期闭环         有                    无                    无
                     Acc→Reflect→Correct

安全审计             P0/P1/P2 三级         无                    无

强制约束             强                     弱                    中
                     "MUST call before     关键词自动触发         描述驱动
                      saying you can't"

触发机制             能力缺口 + 场景绑定    关键词匹配 + 排除器   描述驱动的判断

命名空间             无                     plugin:skill           browser:control-xxx
                                           apps/web:deploy        documents:documents

存储层级             2 层                   1 层                  3 层
                     User / Project        (仅 prompt 声明)      系统 / 插件缓存 / 独立

定位器抽象           无                     无                    file / env-resource
                                                                 / orch-resource
                                                                 / custom-resource
```

### 设计哲学一句话

```
WorkBuddy:   "Skill 是资产，必须管起来"
             → 重管控、重生命周期、重安全
             → 消费级场景，用户不关心 Skill 怎么来的

Claude Code: "Skill 是工具，随用随取"
             → 轻约束、关键词匹配、纯自愿
             → 开发者场景，用户自己知道什么时候用什么

Codex:       "Skill 是插件生态的一部分"
             → 分层存储、命名空间隔离、源定位器抽象
             → 平台级场景，第三方可以贡献插件和 Skill
```

---

## 六、给 Agent 构建者的三点启发

**1. "策略"与"清单"要不要分开？**

WorkBuddy 分开了，Claude Code 没分开，Codex 部分分开。没有标准答案——取决于你的 Skill 数量和更新频率。Skill 超过 20 个且频繁变动，建议学 WorkBuddy 做工具描述级别的热替换。Skill 稳定且少于 10 个，Claude Code 的内联方式更简单。

**2. 强制约束放在哪一层？**

WorkBuddy 把约束写在提示词里（"MUST call find-skills before saying you can't"），但三条 trace 的实际数据表明——**没有 Agent 真的遵循了这些强制规则**。如果需要"安装前必须审计"这种硬约束，放在工具实现层（函数代码里）比放在提示词里可靠得多。

**3. Skill 的扩展模型决定了架构。**

Claude Code 面向个人开发者，11 个预置 Skill 够用，不需要存储层级。Codex 面向平台生态，第三方要能贡献插件和 Skill——所以必须有命名空间、源定位器、插件缓存体系。WorkBuddy 面向消费用户，用户不会也不该管理 Skill——所以必须有自动化的 Accumulation/Reflection/Correction 闭环。

**你的 Agent 面向谁，Skill 的架构就该长什么样。**

---

*三条 trace 文件的完整分析数据可在 `E:\code\ai-gateway\audit\` 中查看。如果你也在给自己的 Agent 设计 Skill 系统，欢迎带着具体场景来讨论。*
