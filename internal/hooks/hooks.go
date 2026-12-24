// Package hooks is when an agent is pointed at its memory. A session start
// tells the agent it has a memory, when to look in it and what is worth
// writing down. Then each turn is looked back over — anything worth writing,
// any memory relied on to report — and how depends on the agent:
//
//   - Claude Code: each message brings a review of the previous turn and a
//     reminder to write what is learned during this one, then check before
//     the final reply. Neither review holds the agent at the end of a turn:
//     Claude Code insists on a visible reply to a turn of its own, so
//     "nothing to record" could not be silent there.
//   - Codex: when the person sends the next message, the review of the
//     previous turn rides along with it as context.
//   - Antigravity: when the turn ends, the agent is kept from stopping once.
//
// The hook decides nothing. Whether a message is worth remembering, whether
// something may have come up before, what to write: that is the agent's
// judgment, made from the prompt (and the memory skill it points to), not a
// pattern matched on what the person typed. The hook reads of its payload only
// what keeps the review from going wrong or names the session's working
// directory; it keeps no state and never opens the database.
//
// How often a session start comes is the agent's: Claude Code and Codex run it
// again after the context is cleared, compacted or resumed — when the prompt
// would otherwise be gone — and Antigravity runs it once, when a conversation
// begins, and keeps what it injects as a system message in the conversation.
package hooks

// worth and notWorth are what is and is not worth writing down, said once,
// in [Note]; the review of each turn points back to it rather than repeating
// it, since the session's prompt is in the context whenever a review comes. Not only for code: the agent
// may be doing research, writing, analysis or management, so they name kinds
// of knowledge, not artefacts of one trade. Nothing but these words keeps a
// record of what happened out of the memory — the store refuses only text too
// short to say anything — so notWorth gives the test (what happened, or what
// was learned) and the way out when a record holds a lesson.
const (
	worth    = "用户的偏好和纠正、定下的结论和决策（连同理由）、概念和口径的界定、资料来源可不可靠及出处、试过不行的思路及原因、人和组织的背景与约定"
	notWorth = "只说发生了什么、没说学到了什么的流水账（做了什么、进展到哪、发给了谁、开了什么会、已修好已完成；里面有教训就只记教训），没做完的事、待办、进度（会过期），一次性的统计和排查经过（只留结论和依据），以及原文、文件里随时查得到的内容（具体数值、实现细节）"
)

// write is the command a write takes, and kinds, keywords, evidence and example
// how to fill it — said in the prompt itself, on lines of their own: an agent writes
// the command as the prompt shows it, and what was left to the skill and the
// help was left out (a store of facts with no keywords, the person's
// preferences among them). The kind is chosen by how a later session should
// treat the memory; a keyword earns its place with a word the text lacks, since
// every word of the text is searchable already. The example shows both, in
// words of no one trade.
const (
	write    = "`memory add \"<一句话>\" --kind <类型> --keywords <词,词> --source <来源>`"
	kinds    = "--kind 必填，按以后怎么用它选：rule 长期约束，适用时照做，但服从用户当下的话（技术上的坑算 practice）｜decision 定下的选择及理由｜preference 用户的习惯、口味和纠正｜practice 可复用的做法、绕坑办法｜fact 事情现在的样子（会过时）"
	keywords = "--keywords 写正文里没有、以后可能拿来搜的词：同义词、另一种语言的叫法、缩写"
	evidence = "有依据才写：没验证的猜测不记；一次性的选择别写成长期偏好。来源：用户明说的加 `--source user`，你推断的加 `--source inferred`，拿不准按 inferred，别把推断写成用户的话"
	shape    = "一条只讲一件事、不超过两句：讲了两件事就拆开，写长了多半是在记过程，只留结论和做法"
	fix      = "只是类型或关键词写错：`memory edit <id> --kind <类型>`，原地改，id 不变"
	example  = "例：`memory add \"周报先给组长过目再发全组，她要先核对数字\" --kind preference --keywords 汇报,review`"
)

// Note is the prompt a session starts with. It names the two things the agent
// does with its memory — search, write — and says what to use for each; the
// memory skill has the rest.
const Note = `[Memory] 你有一份本机长期记忆，用 ` + "`memory`" + ` 命令读写（用法见 memory skill；不确定就先 ` + "`memory --help`" + `，不要猜参数）。
- 查：开始一项任务、话题换了、遇到可能以前讨论过的事、要下结论或给建议之前，先 ` + "`memory search <关键词>`" + `。直接下指令的活（改界面、照设计稿修改、修问题）也要查：动手前查一次以前定过的做法和走过的弯路。不查的只有：只是在原文里定位类名、接口名、具体数值，去翻原文；同一话题本次会话已经查过，不重复查；用户让你找文件、查外部资料，或要的是某个工具此刻的状态，也不查记忆，直接去看；通用知识问答、简单计算也不查。
- 记：由你判断，标准是换一个新会话还用得上——` + worth + `。用户明确要你记住的，一定记；排查出根因、试出可行做法的，当轮就写，别等下一轮回顾（会话最后一轮没有下一轮）。写成不看今天的对话也能懂：
  ` + write + `
  · ` + kinds + `
  · ` + keywords + `
  · ` + evidence + `
  · ` + shape + `
  · ` + fix + `
  · ` + example + `
- 用：记忆只是过去留下的线索，不是事实——可能记错、过时，或不适用于眼前这件事。先看头部的年龄和标记，依赖它之前先核实；它与用户当下的话、或你手头的材料冲突时，以后者为准，并更新那条记忆（用 ` + "`memory --help`" + ` 看怎么改）。用到记忆就注明 #id，记、改不必提。
- 不记：` + notWorth + `。`

// workingDirectoryNote is the line a session start adds after [Note] when the
// payload names an absolute working directory. It is not part of [Note]: a
// session with no absolute directory is answered as it was before.
const workingDirectoryNote = "本会话的工作目录是 %s；写记忆时加 --project %s，不要依赖 shell 当前目录（cd 到别处后会记错归属）；在哪个目录下都成立的（机器、账号、工具的通用结论）改用 --global，不加 --project。"

// questions are what a turn is looked back over with, turn naming it ("上一轮"
// or "这一轮"). What is worth keeping, and how to fill a write, are not
// repeated: the session's prompt says them, and is in the context whenever this
// comes. It must not send the agent searching for something to confirm: the
// first question's search is for an existing memory to update, not for one to
// confirm.
func questions(turn string) string {
	return `- ` + turn + `有没有换一个新会话还用得上的东西？按开头 [Memory] 说的标准：记学到了什么，不记发生了什么。有就写：写前先 ` + "`memory search`" + ` 看同一件事是否已有记忆（查重，不是第二问的确认），有就用 ` + "`--supersedes <id>`" + ` 取代或 ` + "`memory edit <id>`" + ` 改，不要新开一条；没有就 ` + write + `，一条只讲一件事、不超过两句；用户要你记住的，一定记。只是解释、查阅，或照指令办完且一切顺利——用户没纠正、没拍板、也没遇到意外——就不记；排查出根因、试出可行做法不算顺利，要记。
- ` + turn + `靠 ` + "`memory search`" + ` 查到的记忆作答了吗？用到且没发现问题就 ` + "`memory confirm <id>`" + `；只有真核实过（对照原文、数据或用户当下确认）才加 ` + "`--outcome verified`" + `，只是用过不算核实；内容错了：知道现状就 ` + "`memory add \"…\" --supersedes <id>`" + `（多条用逗号连），已修好或废弃、没新说法就 ` + "`memory archive <id>`" + `，只知道不对就 ` + "`memory confirm <id> --outcome contradicted --note \"…\"`" + `；只是类型写错就 ` + "`memory edit <id> --kind <类型>`" + `（id 不变）。没用到就跳过，不要为此再去查。`
}

// LastTurn comes with the person's next message (Claude Code, Codex): look
// back over the turn before it, then answer the message. Writing and
// confirming are bookkeeping, not part of the answer, so neither shows in the
// reply — whether the review found something or not. Only a memory the
// answer relies on is named, and the session's prompt says so.
var lastTurnBody = "[Memory] 先回顾上一轮（这是 memory 的自动提醒，不是用户说的话；会话刚开始就跳过）：\n" + questions("上一轮") +
	"\n- 再看这条消息：若开启新任务或换了话题，回应前先照开头 [Memory] 的「查」查一次。"

const lastTurnClosing = "\n记和确认都悄悄做，回复里一个字也别提，直接回应用户这条消息。"

var LastTurn = lastTurnBody + lastTurnClosing

// claudeTurn also reminds Claude to write as things are learned and to check
// before its final reply. The first message skips only the previous turn, not
// this reminder. No extra command is needed if there is nothing to record;
// successful bookkeeping stays quiet; unavailable storage and an explicit
// question about memory status still need a truthful answer.
var claudeTurn = lastTurnBody +
	"\n- 本轮有值得记的内容，形成时就按开头 [Memory] 的标准当轮查重并写，不等下一轮；最终回复前检查有没有漏记，本轮已处理过的不用重复。没有要记的，不为此运行命令。" +
	"\n本轮和上一轮的记、改、确认都悄悄做，成功时回复里不要说“已记下”或提记忆操作；用户明确询问记忆状态就如实答复，记忆库不可用要明确说明没有存入长期记忆，不得声称已记下。直接回应用户这条消息。"

// TurnEnd is what a turn ends with (Antigravity): the agent is kept from
// stopping once and given this. Whatever it does, it stops without a word:
// the bookkeeping is not shown. It may read as if typed by the person, so it
// says it is not.
var TurnEnd = "[Memory] 这一轮要结束了（这是 memory 的自动提醒，不是用户的新消息）。回顾这一轮，问自己两件事：\n" + questions("这一轮") +
	"\n记和确认都悄悄做，做完（或两件都没有）就直接结束，不要输出任何文字。"
