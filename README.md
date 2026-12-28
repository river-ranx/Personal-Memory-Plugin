# memory — 本机的长期记忆

给 AI Agent 用的长期记忆，存在这台电脑上。Claude Code、Codex、Antigravity、Pi、OpenCode 共用一份：
一个 SQLite 文件、一个命令行 `memory`、一个教 Agent 怎么用的 skill、两个 Hook。
写代码、做研究、写作、分析、管理都适用。

```
Hook ──┬─ 会话开始：告诉 Agent 它有记忆、什么时候查、什么值得记
       └─ 每一轮：提醒它回顾——有没有要记的、有没有要确认的

Agent ── memory search / add / confirm ──▶ ~/.memory/memory.db
```

## 安装

```sh
curl -fsSL https://raw.githubusercontent.com/river-ranx/Personal-Memory-Plugin/main/install.sh | sh
```

支持 macOS 和 Linux（arm64、amd64），不需要 Go，也不需要装 SQLite。脚本会：

1. 下载对应平台的 `memory`，用发布里的 `SHA256SUMS` 校验，放到 `~/.local/bin/memory`；
2. 给本机找得到的 Agent（有配置目录或命令的）装好 skill 和两个 Hook；
3. 记忆库 `~/.memory/memory.db` 在第一次使用时自动创建。

可选的环境变量：`MEMORY_AGENTS="claude codex"` 只装这几家，`MEMORY_VERSION=v0.1.0` 装指定版本，
`MEMORY_BIN_DIR` 改放命令的目录。再跑一次就是升级，记忆不受影响。Codex 装完要在 Codex 里跑一次 `/hooks` 信任新 Hook。

**自动升级**：任何 `memory` 命令运行时（包括 Hook），每天最多一次，在后台另起一个进程检查最新发布；有新版就下载、
校验 SHA256、替换程序，再用新程序给已装的 Agent 重装 skill 和 Hook。命令本身不等它。上次检查的结果在
`~/.memory/update-check`。`MEMORY_AUTO_UPDATE=off` 关掉自动检查；`memory update` 立即手动升级（并迁移数据库）；`memory migrate` 只迁移数据库；`memory version`
看当前版本。从源码编译的版本（`dev`）视为比任何发布版都旧，同样会被最新发布版替换；在源码上改东西时设 `MEMORY_AUTO_UPDATE=off`，否则一天内就被覆盖。

卸载：`memory uninstall claude codex antigravity pi opencode && rm ~/.local/bin/memory`（记忆库不删，要删就删 `~/.memory`）。

| Agent | Skill | Hook 配置 |
| --- | --- | --- |
| Claude Code | `~/.claude/skills/memory/` | `~/.claude/settings.json` 的 `hooks` |
| Codex | `$CODEX_HOME/skills/memory/` | `$CODEX_HOME/hooks.json`；装完在 Codex 里跑一次 `/hooks` 信任它们 |
| Antigravity | `~/.gemini/config/skills/memory/` | `~/.gemini/config/hooks.json` 的 `memory` 项 |
| Pi | `~/.pi/agent/skills/memory/` | 扩展 `~/.pi/agent/extensions/memory.ts`（Pi 没有 hook 配置，见下）；目录可用 `PI_CODING_AGENT_DIR` 改 |
| OpenCode | `~/.config/opencode/skills/memory/` | 插件 `~/.config/opencode/plugins/memory.ts`（OpenCode 没有 hook 配置，见下）；目录可用 `OPENCODE_CONFIG_DIR` 改，否则跟 `XDG_CONFIG_HOME` |

安装只动自己的条目，其余配置原样保留；第一次改某个配置文件前，原文件存为 `<文件>.memory-backup`。

## 用法

```sh
memory search 报销 流程 OA [--limit N]
memory add "<一句话>" --kind rule|decision|preference|practice|fact [--keywords a,b,c] [--source user|inferred|external] [--supersedes ID[,ID…]] [--global]
memory edit <id> [--kind K] [--keywords a,b,c | --add-keywords a,b,c] [--content TEXT] [--global | --set-project DIR] [--supersedes ID[,ID…]]   # 原地改，id 不变
memory confirm <id…> [--outcome used|verified|contradicted] [--note N]
memory show <id…> | list [--kind K] [--archived] [--limit N] | audit [--days N]
memory archive <id…> | restore <id…> | delete <id…>
memory --help | memory <命令> --help
```

- id 是自增数字，写 `12` 或 `#12`，删除后不复用。每个命令都接受 `--json` 和 `--project DIR`。
- 项目就是调用时的工作目录：同一目录、它的子目录和上级目录算同一个项目，排在前面；别的项目的照样查得到，
  并标出来自哪里。`--global` 写的记忆不属于任何项目：不加成、不打折，头部标 `global`，`list --project` 也会带上它们。
  换到哪个项目都成立的结论（账号权限、工具脾气）用它；`--supersedes` 重写默认沿用旧项目，加 `--global` 才去掉。
- 数据库位置用 `MEMORY_HOME` 改，默认 `~/.memory/memory.db`。
- 退出码：0 做完了；1 没做成（输出说明原因）；**2 记忆库根本用不了**（打不开、或要写的命令写不进去）。
  2 不是“没有相关记忆”：错误里有路径、失败的步骤和这句提醒，Agent 应告诉用户，而不是当作查过了继续做。

## 设计

- **判断交给 Agent。** 查不查、记什么，由 Agent 读了提示词和 skill 之后自己决定。Hook 不看用户说了什么，
  写入只拦两种：太短（不到 3 个词）和重复。
- **记学到了什么，不记发生了什么。** 偏好和纠正、结论和决策（连同理由）、概念和口径、资料来源及出处、
  试过不行的思路、人和组织的背景——这些值得记；进展、已发给谁、已合并之类的流水账，没做完的事、待办和进度
  （会过期）不记，里面有教训就只记教训。写之前先查同一件事是否已有记忆，有就 `--supersedes` 取代或 `memory edit` 改。
  这条标准在提示词、skill、`memory add --help` 里是同一套说法，靠提示而不是靠程序拦。
- **记忆是线索，不是事实。** 结果的头部先说明怎么对待正文：类型、多久以前写的、有没有核对过或被反驳过、
  是不是别的目录的。信任顺序：用户现在说的 > 眼前看到的 > 记忆；不一致时以前者为准，并修正那条记忆。
- **为 Agent 设计的命令行。** 输出是头部行加正文；参数打错直接报错并列出能用的；每个错误都带下一步
  （用法行、现成的 `--supersedes` 命令、换个说法再搜）；帮助分总览和单条命令两层；输出有上界。
- **库在本机。** 写进去的就是存下的，不拦、不脱敏凭证和联系方式。

## 写入

- 正文和 `--kind` 必填（取代旧记忆时类型可省，沿用旧的）；一条最多 1000 字。类型以前默认 `fact`，
  结果 Agent 几乎从不写，用户偏好也被记成会过时的 `fact`，所以改成必须选。
- 写错了（类型、关键词、错字）用 `memory edit <id>` 原地改，不换 id、不改写入时间、不换项目（要换项目用 `--set-project`，`--project` 不会搬动记忆）；内容变了才用
  `--supersedes`。取代时旧记忆的项目、类型会继承；新关键词与旧关键词合并，不再被当前目录悄悄改掉。
- 关键词去重、最多 10 个，权重是正文的两倍。正文本来就逐词可搜，关键词只在补正文里没有的词（同义词、
  另一种语言的叫法、缩写）时有用；全在正文里的关键词照样存下，但答复会点出来。`edit --keywords` 是整个替换，
  事后发现该补一个词时用 `edit --add-keywords`：原有的保留、新的接在后面，超出上限的会点名。
- **写入提示**（只说，不拦；与超过 250 字的提醒同一种做法）：正文里独立的数字达到 6 个（日期、版本号、`utf8`
  这种词里的数字不算；`28高`、`150ms` 这种紧贴单位的算），读起来像一张规格表；或出现“已实现”“未改”“仍是旧”
  “待用户”“待确认”这类状态词，读起来像进度。两者都照存，回执里点出来并给出 `memory edit <id> --content`。
  不拦的理由同上一节：没有哪条规则能分清“记录发生了什么”和“学到了什么”，会误拦该留的。
  取代一条不到一小时前写的记忆时也提示：多半是写错或写早了，该 `edit`；内容真变了才取代。
- **取代与归档的连带**：删除或归档一条取代过别的记忆的记忆，被它取代的那条会重新生效；回执会点名这一条
  （`restore` 则说它又被取代了），免得下一次搜索才发现。
- 没有标题：正文就一句话、结果里整句显示，标题只会重复正文开头。早期的库打开时自动迁移：标题的词并入关键词，
  删掉该列并重建全文索引。
- **重复**：和最接近的 5 条比词的 Jaccard 相似度，≥ 0.4 就不写，给出已有的那条和取代它的现成命令。
- **取代**（`--supersedes ID`，可以一条顶多条：`--supersedes 12,15,18`）：没写的类型继承旧的（多条时按第一个，项目也是），
  新关键词与旧关键词合并。只有新记忆记着它取代了谁；新的在用时旧的不返回，新的被归档或删除，旧的立刻重新可用。
  其中任何一条已归档或已被取代，整次写入都不做。现状已经写在另一条记忆里时，用 `memory edit <新id> --supersedes <旧id>`
  把两条已有记忆关联起来，不必再写一遍；两条不能互相取代。
- **来源提示**：没带 `--source` 照存，回执里提醒补上。
- **确认**（`confirm`）：同一条记忆、同一种结果，一天只算一次；被相反的结果回应过的不算重复（反驳之后当天核实
  照样生效，反过来也一样）。自上次被反驳以来（不论隔多久）在三个不同的日子核对过，才标为 `verified`；被反驳一次就撤销，
  之后重新累计。核对过但还不到 `verified` 的，头部标 `checked <日期>`。
- **反驳不过期**：`contradicted` 标记和降权一直在，直到之后重新核实，或这条被取代。已修好、已废弃而没有新说法可写的，用 `archive`。
  `--note` 写的发现会跟在这条记忆后面显示（`↳ reported wrong <日期>: …`）；反驳时回执给出让它退出搜索的命令，
  `memory audit` 列出还没处理的。

## 搜索

- 分词：中日文按两字窗口（`报销` 能在「这次报销怎么走」里命中），索引和查询另加三字窗口，
  让整个词（`エンジニア`）排在只凑齐了其中几组二字的记忆前面；英文按词，两个字母的缩写也算（`ci`、`oa`），
  单个字母和 `to`、`the` 这类虚词不算；中英文紧挨着写时在边界切开（`用CI跑` 里的 `ci`）。
- 切词前先归一：全角转半角（`ＣＩ` = `ci`）、半角片假名转全角、平假名当片假名（`らーめん` = `ラーメン`）、
  组合形和分解形统一。简体和繁体不互转。
- 打分：FTS5 的 bm25（关键词 2、正文 1），精确标识符单独优先；同项目/global 先于其他项目，
  再乘使用次数、核对、反驳几个因子（使用和核对的权重都是 0.4，一次使用 ×1.28，低于同项目的 ×1.5）；
  衰减从最近一次真实使用或核对算起，90 天减半，最低三成。
- 四个以上概念的查询至少要命中两个概念；单词查询仍可用，但 `GATE_API_KEY` 这类标识符先走整串匹配。
- 被取代的、已归档的不返回。活跃记忆 ≥ 30 条时，只靠一个无关词沾边的结果（弱于最佳的 10%）会被裁掉。
- `--limit` 之外的，要达到最佳匹配的 40% 才算进「还有 N 条相关」并列出；返回的结果不受这道线影响。这个值是回放
  一个月的检索日志定的：直接抬高 10% 那道线会丢掉后来实际用到的结果。
- 「被搜到」只作为曝光记录（每条每天最多记一次），不延长衰减，也不算使用；使用次数只算 Agent 用 `confirm` 报告的。
  所以一条记忆不会因为常被搜出来就自己越排越前。
- 记「被搜到」是记账，失败（库只读、写锁被占过了等待时限）不影响答案：搜到的照常返回。
- 库所在目录不可写时（沙箱、只读挂载），`search`/`list`/`show` 改用只读方式打开，仍然能查，stderr 说明这次什么都没记；
  先照常打开，不行再按只读、再按 `immutable`（目录里没有 `-wal`/`-shm` 且建不出来时，主文件本身就是完整的）。
  写入类命令不降级，直接退出码 2。

## 存储

一个 SQLite 文件，五张表和一个视图。建表只在 `PRAGMA user_version` 低于代码里的 `schemaVersion` 时做一次，
已是最新的库打开时不写任何东西（搜索因此能在写不了的目录里启动，多个读命令也不再为一个写锁排队）。

**迁移**：每个迁移都是一个幂等的小函数，先在事务外看列在不在，要改才开写事务，事务里再看一次（两个进程可能同时打开旧库）：
去掉早期的标题列（`dropTitles`，见「写入」）；加 `memories.source`（`addSource`，v4）；v7 加 `also_supersedes`、
`replacements` 和 `command_log.left_ids`。旧记忆的 `source` 是 NULL，表示
「来源未知」，不会替它们猜一个。什么时候迁移：

- **任何能写的命令打开库时**，也就是升级后的第一条命令（包括只读的 `search`/`show`/`list`，它们先按可写打开）自动迁移，
  不用另跑脚本。库所在目录不可写时旧库迁移不了，也不会按新结构去读：命令答 `memory unavailable`（退出码 2），写明原因。
- **`memory update`**：装好新版本后，用新程序跑 `memory migrate`（旧程序不认识新结构），再给已装的 Agent 重装 skill 和 Hook；
  没有新版本、或更新失败（比如没网）时，也用当前这份程序迁移一次。
- **`memory migrate`**：手动迁移并说明做了什么——新建（`Created …`）、`Upgraded … from schema v3 to v4`、`up to date`。
  幂等，随时可跑；库不存在就新建。

旧程序能打开已迁移的新库（多出来的列它不读，写入时留空），所以几台机器、几个版本交替用同一个库不会出错。

### 表

- `also_supersedes`：一条记忆取代多条时，第一条记在 `memories.supersedes`，其余记在这里；`edit --supersedes` 事后建立的关系也记在这里（旧版程序仍读得了原来那一列，
  但看不到这张表，会把这些当作仍在用）。视图 `replacements` 把两处合成一份「谁取代了谁」，程序只从它查。
- `memories`：记忆本身；`supersedes` 指向它取代的那条（多条时的第一条），写入后不再改；`source` 是内容的来源 `user | inferred | external`，
  为 NULL 表示没说过。`memory add/edit --source` 写它，头部只对 `inferred` 标出来（推断的不是用户的话），其余不算异常；
  `--json` 有就带上。改写（`--supersedes`）不继承旧的 `source`：新正文有它自己的来源。
- `memory_events`：每条记忆怎么被用的——被搜到、用过、核对过、被反驳。使用次数和衰减只从 `used/verified` 算，
  `hit` 只表示曝光；180 天前的 `hit` 在写入时顺带清理，最近一次真实使用或核对会保留。
- `command_log`：命令日志，每次 `memory` 命令跑完留一行——`at`、`command`（search/add/edit/confirm/show/list/audit/archive/restore/delete）、
  `project`、`query`（只有 search 有，是查询词）、`ids`（命令给的或返回的记忆 id，JSON 数组，只有 id、没有正文）、`ok`（0 表示
  被拒、重复、用法错误或出错），以及 `agent`、`session_hash`、`workspace_root`、`matched`、`relevant`、`outcome`、
  `error_code`、`elapsed_ms` 等诊断字段。`left_ids` 是一次检索在超出 `--limit` 部分点名但没给正文的 id，用来分清之后的
  `show` 是不是从那份清单里来的。搜了没命中就是 `ids = '[]'` 且 `ok = 1` 的一行。日志只在 `dispatch` 里写一次，各命令不自己记；
  每个 store 操作把经手的 id 记到当前命令名下，所以不会漏。删掉的记忆 id 仍留在日志里（id 不复用）。参数打错、在打开库之前就
  被拒的命令不记；只读打开的库（沙箱）不写。日志不参与排序；原始查询 90 天后清空，整行 365 天后删除。
  查某条记忆被哪些命令碰过：`SELECT c.* FROM command_log c, json_each(c.ids) j WHERE j.value = 12`。
- `memories_fts`：全文索引，存分词后的结果。改了分词规则要升 `schemaVersion`，旧库下次能写入地打开时按新规则重建索引（只读打开时先用旧索引）。

## Hook

**会话开始**注入一段提示词（基础部分是 `hooks.Note`，什么值得记、什么不记都写在这里）；载荷里有绝对路径 `cwd` 时，
末尾另起一行说明本会话的工作目录，并让写入带 `--project <cwd>`（通用的结论改用 `--global`），没有 `cwd` 或不是绝对路径时不加。回顾提醒 Agent 判断
这一轮有没有值得记的、有没有靠记忆做了事要 `confirm` 的。回顾不重复判断标准，只指回开头那段；写之前先查同一件事是否
已有记忆，查到就取代或 `memory edit`，不要另开一条。查询词是原文里直接找得到的（类名、接口名、具体数值）就翻原文，
同一话题本次会话查过就不再查。

| | 什么时候回顾 | 回顾之后 |
|---|---|---|
| Claude Code | 用户发消息时提醒先回顾上一轮；本轮值得记的内容形成时写，最终回复前再检查遗漏 | 没有要记的就直接答复，不为此运行命令；成功时不提记忆操作，用户明确询问记忆状态或记忆库不可用时如实说明 |
| Codex | 用户发下一条消息时，提醒（`hooks.LastTurn`）随消息一起进上下文，Agent 先回顾上一轮再回应 | 记没记都一个字不提，直接回应用户；不多跑一轮 |
| Antigravity | 一轮结束时拦住 Agent 一次，给它提醒（`hooks.TurnEnd`） | 记没记都直接结束，不输出文字 |
| Pi | 每次运行开始前（`before_agent_start`），提醒随用户消息进上下文，与 Claude Code 同一段（`claudeTurn`） | 同 Claude Code |
| OpenCode | 用户发消息时（`prompt` 钩子）取回顾，本轮每次调模型（`context` 钩子）都放进系统提示，与 Claude Code 同一段（`claudeTurn`） | 同 Claude Code |

Claude Code 和 Codex 不在一轮结束时拦：被拦下的那一轮如果空着结束，Claude Code 会追加一句「请给出用户可见的回复」
再跑一轮（实测，程序里有这段原文）。Claude Code 通过每条消息里的提醒，尽量在本轮写入并在回复前检查；下一条消息的上一轮
回顾作为兜底。提醒靠 Agent 执行，不保证它一定记得检查；最后一轮没有下一条消息兜底。Codex 的上一轮回顾仍随下一条消息到来。

写入和确认是 Agent 自己的记账，不出现在回复里；只有答复依据了查到的记忆，才说明是哪条（`#id`）。

回顾在这些情况下不发：

- 启动 Agent 时设了 `MEMORY_REVIEW=off`。用 `claude -p` 跑脚本、CI 时设上：钩子收到的数据和环境变量分辨不出
  「脚本」和「有人在用的 SDK 应用」，只能由调用方说明；
- 计划模式，Agent 跑不了命令；
- Codex 子代理的任务（带 `agent_id`），那不是用户的消息；
- Antigravity：这次停止就是提醒引出的那一次（否则会无限循环）、不是正常结束（出错、用户取消、到了调用上限），
  或收到的数据读不懂（宁可漏一次，也不冒循环的险）。

Hook 不碰数据库、不留状态，任何情况都以 0 退出，不让 Agent 失败。

|  | Claude Code | Codex | Antigravity | Pi | OpenCode |
| --- | --- | --- | --- | --- | --- |
| 会话开始何时触发 | 启动、恢复、`/clear`、压缩后 | 同左，另有 fork | 只在新对话开始时一次 | 每次运行前都问一次（答案不变，提示词是系统提示的一节，不累积） | 每个会话第一次调模型时问一次，之后每次调模型都放进系统提示（只作用于那次请求，不写进历史） |
| 会话开始的输出 | `hookSpecificOutput.additionalContext` | 同左 | `{"injectSteps":[{"systemMessage":{"systemMessage":"…"}}]}` | 同 Claude Code，由扩展写进系统提示的 `<memory>` 节 | 同 Claude Code，由插件追加到系统提示 |
| 回顾挂在 | `UserPromptSubmit` | `UserPromptSubmit` | `Stop` | `UserPromptSubmit`（扩展在 `before_agent_start` 里调用） | `UserPromptSubmit`（插件在 `prompt` 钩子里调用，结果留给这一轮的每次 `context`） |
| 回顾的输出 | `hookSpecificOutput.additionalContext` | 同左 | `{"decision":"continue","reason":"…"}`；不提醒时 `{"decision":"stop"}` | 同 Claude Code，由扩展作为一条不显示的 `memory` 自定义消息加入会话 | 同 Claude Code，由插件追加到系统提示，不进会话历史 |
| 信任 | 不需要 | 新 Hook 要先在 `/hooks` 里信任 | 不需要 | 不需要（用户级扩展，不经项目信任） | 不需要（用户级插件） |

**Pi** 没有命令 Hook，只有 TypeScript 扩展。`memory install pi` 写的 `memory.ts` 是一层很薄的转接：每次运行前
用 `memory hook pi SessionStart|UserPromptSubmit` 问记忆该加什么（只传 `cwd`），把答案放进去；说不说、说什么
（包括 `memory hooks off`、`MEMORY_HOOKS`、`MEMORY_REVIEW`）仍由 Go 这边决定，扩展自己什么也不判断，命令跑不了或
没有输出就什么都不加，不会让 Pi 的一次运行失败。文件第一行有标记，不是它写的 `memory.ts`（用户自己的同名扩展）
安装和卸载都不会动，而是报错。只在 `before_agent_start` 由用户消息触发时加回顾；扩展自己发起的运行只带系统提示那一节。
Pi 本身没有计划模式，扩展也分辨不出别的扩展拉起的子代理，所以不做 Claude Code、Codex 那两种回避。

**OpenCode**（2.x，实测 2.4.6）同样没有命令 Hook，`memory install opencode` 写 `plugins/memory.ts`，结构和 Pi 的一样薄：
`prompt` 钩子在用户消息进入会话时用 `memory hook opencode UserPromptSubmit` 取回顾，`context` 钩子在每次调模型前把它和
`SessionStart` 的提示词追加进 `system`（按 `sessionID` 区分会话，提示词每个会话问一次，回顾每条用户消息问一次；一轮里工具
结果回来后的每次调模型都带着回顾，这样本轮最后写记忆时还看得到）。追加只作用于那次请求，不进历史，也不影响压缩和标题请求。
子代理会话是否经过 `prompt` 钩子（从而带回顾）没有实测。第一行标记、不动别人的 `memory.ts`（包括 Pi 的那份）与 Pi 相同。
OpenCode 1.x 的插件接口不同，本插件不支持；2.x 的文档（opencode.ai/docs/build/plugins/server）里 `ctx.session.hook`
是这两个钩子的出处。

格式核对自 Codex 0.170 程序内嵌的 Hook JSON Schema 和 Antigravity（`agy` 1.5.12）内嵌的 Hook 文档。


### 开关

hook 可以整体关掉，也可以只在某个目录下关掉；关的是提醒，不是记忆本身（`memory` 命令照常能用，skill 也还在）。
三种方式，先说话的生效：

1. **环境变量 `MEMORY_HOOKS=on|off`**：由启动 agent 的人设置。某个 App 自己拉起 agent 时给子进程设上，进程结束它就失效，
   不留残留，也不影响别处同时在跑的会话。
2. **规则文件 `$MEMORY_HOME/hooks.rules`**（默认 `~/.memory`），每行 `off /某目录` 或 `on /某目录`。规则对该目录**及其子目录**生效，
   不向上；多条同时命中取最具体的，所以能在关掉的目录里单独打开一个子目录。对 `/` 的规则就是全局。
3. 都没说就是开。

```sh
memory hooks off                 # 当前目录及以下关闭
memory hooks off ~/private       # 指定目录
memory hooks off --all           # 全局关闭
memory hooks on ~/private/open   # 在关闭的范围里单独打开
memory hooks status [DIR]        # 此处开还是关、为什么、有哪些规则
MEMORY_HOOKS=off claude -p "…"   # 只管这一次启动
```

关闭是全有或全无：会话开头不再注入提示，每轮也不再回顾（Antigravity 的 Stop 照旧答 `stop`，让它正常结束）。
规则文件读不出来就当没有规则，hook 保持开启；取不到目录的会话只听 `/` 的规则。目录以 agent 每个事件里报告的 `cwd` 为准，
会话中途换了目录就按新目录判断。更早的 `MEMORY_REVIEW=off` 保留，只关每轮回顾，不管会话开头那段。

## 开发

```sh
make build                      # 编到 bin/memory
make test                       # go vet + go test
make install                    # 从源码装：编到 ~/.local/bin/memory，给四家装好 skill 和 Hook（版本是 dev，之后会被最新发布版自动替换）
make dist VERSION=v0.3.0        # 交叉编译 dist/memory-<系统>-<架构> 和 SHA256SUMS，版本号编进程序
```

发布：`make dist VERSION=<新标签>`，再把 `dist/` 里的文件传到同名标签的 GitHub Release 并设为 Latest。
`install.sh` 装最新的那个；已装的机器在一天内自己升级上来。

