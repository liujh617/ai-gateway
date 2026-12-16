# 我扒了一条 Agent 的通信记录，发现了 Skill 系统的核心秘密

> 2071 行 JSON、17 次 API 请求、42K 系统提示词——一条 trace 文件里，藏着 Agent 构建者不想让你直接看到的架构设计。

---

最近在调试一个 AI Gateway 项目时，我发现审计日志里躺着一条 2071 行的 agent-trace.jsonl。好奇心驱使下，我开始逐行翻看这条记录了完整 Agent-LLM 通信过程的文件。

看完之后，一个问题萦绕在我脑子里：**Agent 凭什么"知道"自己有哪些技能？**

它不是魔法。每一条 Skill 信息都经过精心设计，通过两个彼此独立又互相配合的通道，注入到每一次 API 请求中。这篇文章就是我从那条 trace 里"反编译"出来的完整答案。

---

## 一、第一层：系统提示词里的"行为规范"

打开 trace 的第 4 行，是整场对话中最庞大的一条请求。它的 system message 足足有 42,593 个字符。

在这个巨大的系统提示词里，我注意到一段长达 7,206 字符的 `<agent_skills>` 段落——它是除了工具定义外，整个 prompt 中最大的单一功能模块。

这段提示词**不管具体有哪些 skill**，它只管"怎么做"。

先看这段指令：

> Before replying, scan the available skill list. If a skill matches or is even partially relevant to your task, you MUST load it with the Skill tool and follow its instructions rather than relying on general knowledge.

紧接着是一个更具侵略性的规则：

> **CRITICAL — Search for Skills before giving up**: When a task requires capabilities you do not natively have, you MUST call `Skill` with command `"find-skills"` as your FIRST action — before composing any reply to the user. **It is forbidden to say "I can't do this", "I don't have access", or any equivalent without first calling find-skills.**

什么意思？Agent 被"封口"了——在任何说"我做不到"的冲动之前，必须先走一遍技能发现流程。

`<agent_skills>` 还定义了三个形成闭环的生命周期机制：

- **Accumulation（沉淀）**：完成 8 个以上工具调用的复杂任务后，必须立即将工作流保存为 skill，"不允许跳过，不允许问用户要不要"
- **Reflection（反思）**：如果本轮对话调用过 skill，在最终回复前必须反思——这个 skill 有没有过时、错误、遗漏？
- **Correction（修复）**：发现 skill 有任何问题（typo、错误的命令、缺失步骤），立即修改，"永远不要问用户，永远不要延迟"

还有安全门禁。安装新 skill 前必须加载 `skills-security-check` 做安全审计：P0 级风险强烈警告并建议拒绝，P1 级需要用户确认，P2 级才可以正常安装。但加载已安装的 skill **不需要** 审计——这里划了一条清晰的信任边界。

到目前为止，Agent 已经被充分"训练"好该怎么做。但问题来了：**它到底有哪些 skill 可供选择？**

答案不在系统提示词里。

---

## 二、第二层：工具描述里的"产品目录"

系统提示词中 `<agent_skills>` 反复提到 `<available_skills>`，但整个 42K 的 prompt 里你找不到一个具体的 skill 名称。

真正列出所有可用 skill 的地方，是 **Skill 工具的定义本身**。

在第 3 行的请求中，一共有 40 个工具被发送给 LLM。我找到了第 36 号工具——`Skill`。它的 function description 里嵌入了一个 6,189 字符的 `<available_skills>` XML 块，里面列出了本次会话的**全部 13 个技能**：

| 技能 | 类型 | 说明 |
|------|------|------|
| wechat-cover | 用户级 | 公众号爆款封面 AI 设计 |
| khazix-writer | 用户级 | 公众号长文写作 |
| humanizer | 用户级 | 去 AI 写作痕迹 |
| neodata-financial-search | 内置 | 金融数据自然语言搜索 |
| 3D模型与视频特效 | 内置 | 文生 3D、图生 3D、视频特效 |
| cloudstudio-deploy | 内置 | 部署到 CloudStudio |
| skill-creator | 内置 | 创建新 Skill 的指南 |
| ... | ... | ... |

每个 skill 都带有三要素：**名称**（调用时的参数）、**描述**（触发条件）、**文件路径**（SKILL.md 的位置）。

我立刻意识到这个架构的精妙之处：

```
┌──────────────────────────────────────┐
│  System Prompt  →  策略层            │
│  "什么时候用、怎么用、用完了做什么"   │
│  7206 字符，不包含任何具体技能列表    │
├──────────────────────────────────────┤
│  Skill Tool Description  →  清单层   │
│  "有哪些、叫什么、文件在哪"           │
│  6189 字符，纯技能目录               │
└──────────────────────────────────────┘
```

增删一个 skill？改一下 Skill 工具的描述就行，系统提示词完全不用动。想让同一个 Agent 框架对接不同业务？替换工具描述中的 skill 列表即可。

更妙的是，这一机制在不同后端之间是**可复用的**。同一个 trace 文件的下半场，Agent 切换到了 Trae IDE 后端。它的系统提示词只有 13,699 字符，**完全不包含** `<agent_skills>` 段落——但 Skill 工具依然存在，只是 `<available_skills>` 变成了 Trae 专属的 5 个技能（code-review、debugger、generate-mini-app…）。骨架不变，目录替换。

---

## 三、但剧本没按写好的演

剖析完机制，我继续往下看 trace，想看看这套精密的系统在实际对话中怎么运转。

用户的第一条消息是：

> 今天天气怎么样？

按照系统指令的路由规则：模型无法获取天气 → 触发"能力缺口" → 必须先调 `find-skills` → 搜索是否有天气相关 skill → 确认没有 → 才能告诉用户做不到。

**但模型的实际回复是：**

> 我无法获取实时天气信息，因为我没有访问天气服务的连接。不过你可以帮我通过其他方式查看……

直接跳过了 skill 发现流程。7,206 字符的 `<agent_skills>` 指令被忽略了。

第二段会话也类似——用户让 Agent 探索 MCP 配置，模型全程使用内置的 `LS`、`Read` 工具完成了任务，**16 次请求中，Skill 工具的调用次数为 0**。

这不是说这套机制"没用"，而是揭示了 Prompt Engineering 的一个基本事实：**提示词是软约束，不是硬规则。** 模型对指令的理解和执行存在不确定性，尤其是面对嵌套多层、相互引用的复杂指令时。

---

## 四、从这条 Trace 能学到的

抛开具体实现，这三个设计思路值得任何在构建 AI Agent 的团队参考：

**1. 分离关注点是提示词工程的第一原则。** 策略和清单天然该分开——策略希望稳定、"不动脑子"，清单则需要高频更新。把它们拆成系统提示词和工具描述两个载体，各自独立演进，互不锁死。

**2. "热插拔"需求在设计阶段就要想清楚。** 同一个 Agent 框架，上午在 WorkBuddy 里帮用户写公众号封面，下午在 Trae IDE 里帮开发者 review 代码。Skill 列表随场景替换，但 Skill 工具和系统指令的骨架是同一套。这种灵活度不可能是事后补丁——它一定是设计之初就考虑好的。

**3. 强约束放工具层，软约束放提示词。** 像"安装 skill 前必须审计"这种安全需求，如果只是写在提示词里——模型不执行，你也没办法。更好的做法是把关键检查做到工具实现中（让 `install_skill` 函数直接拒绝未审计的安装），提示词只做引导和提醒。指令写了 ≠ 模型执行了，这个教训在 7,206 个字符的精心设计中有最直观的印证。

---

## 写在最后

一个 2071 行的 trace 文件，让我看到了 Agent 构建者在 Skill 系统上花的设计心思。它不是一个"把列表贴进 prompt 就完事"的糙活——分层架构、声明周期闭环、安全门禁、跨后端适配、策略与清单的分离关注——这些概念在传统软件工程里司空见惯，但被系统地运用到"给 LLM 写提示词"这件事上，说明 AI Agent 的工程化之路正在快速走向成熟。

下次如果你构建的 Agent 也在引入 Skill/Plugin 机制，不妨想想这两个问题：

- 你的"策略"和"清单"是放在一起还是分开了？
- 如果你的 Skill 数量翻十倍，改多少行代码？

答案可能会让你重新审视自己的设计。

---

*下一篇预告：当 Skill 被实际调用时会发生什么？从同一条 trace 看 Skill 的"加载-执行-反思"闭环。*
