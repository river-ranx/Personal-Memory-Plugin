package hooks

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// callWith runs one hook with env as its environment and returns what it
// printed and what it reported.
func callWith(env map[string]string, agent, event, payload string) (out, errw string) {
	var o, e bytes.Buffer
	Run(agent, event, strings.NewReader(payload), &o, &e, func(k string) string {
		// A test never reads the rules of whoever runs it.
		if k == "MEMORY_HOME" && env[k] == "" {
			return "/nonexistent/memory-home-for-tests"
		}
		return env[k]
	})
	return strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
}

func call(agent, event, payload string) (out, errw string) {
	return callWith(nil, agent, event, payload)
}

// added is the additionalContext of a Claude Code / Codex answer to event.
func added(t *testing.T, event, out string) string {
	t.Helper()
	var a struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatalf("not JSON: %q", out)
	}
	if a.HookSpecificOutput.HookEventName != event {
		t.Fatalf("answers %s as %q", event, a.HookSpecificOutput.HookEventName)
	}
	return a.HookSpecificOutput.AdditionalContext
}

// decision is an Antigravity Stop answer: its decision and its reason.
func decision(t *testing.T, out string) (string, string) {
	t.Helper()
	var a struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatalf("not JSON: %q", out)
	}
	return a.Decision, a.Reason
}

// sessionText is what a session start injects, in the agent's shape. For
// Antigravity the message is an object, not a plain string:
// {"injectSteps":[{"systemMessage":{"systemMessage":"…"}}]}.
func sessionText(t *testing.T, agent, out string) string {
	t.Helper()
	if agent != "antigravity" {
		return added(t, "SessionStart", out)
	}
	var got struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.InjectSteps) != 1 {
		t.Fatalf("antigravity: %q", out)
	}
	return got.InjectSteps[0].SystemMessage.SystemMessage
}

// A session starting is answered with the prompt and, when the payload names
// an absolute working directory, its line, in each agent's shape.
func TestASessionStartsWithThePrompt(t *testing.T) {
	const cwd = "/work/x"
	want := Note + "\n" + workingDirectoryLine(cwd)
	for _, agent := range Agents {
		out, errw := call(agent, "SessionStart", `{"session_id":"s1","cwd":"/work/x","source":"startup"}`)
		if errw != "" || sessionText(t, agent, out) != want {
			t.Fatalf("%s: %q %q", agent, out, errw)
		}
	}
}

// A session that names its working directory gets one line after the prompt,
// with the path in the write: a shell that has cd'd elsewhere must not decide
// where the memory belongs.
func TestASessionNamesItsWorkingDirectory(t *testing.T) {
	const cwd = "/work/x"
	line := "本会话的工作目录是 /work/x；写记忆时加 --project /work/x，不要依赖 shell 当前目录（cd 到别处后会记错归属）；在哪个目录下都成立的（机器、账号、工具的通用结论）改用 --global，不加 --project。"
	if got := workingDirectoryLine(cwd); got != line {
		t.Fatalf("line: %q", got)
	}
	for _, agent := range Agents {
		out, errw := call(agent, "SessionStart", `{"cwd":"/work/x"}`)
		if errw != "" || sessionText(t, agent, out) != Note+"\n"+line {
			t.Fatalf("%s: %q %q", agent, out, errw)
		}
	}
	for _, not := range []string{"项目", "代码", "git", "部署", "测试", "环境"} {
		if strings.Contains(line, not) {
			t.Fatalf("the line speaks of %q: %q", not, line)
		}
	}
}

// A session start without an absolute working directory is answered with the
// prompt alone, whatever else the payload holds or whether it can be read.
func TestASessionStartWithoutAnAbsoluteWorkingDirectoryIsThePrompt(t *testing.T) {
	for _, agent := range Agents {
		for _, payload := range []string{"", "not json", `{"prompt":"记住这个"}`, `{"session_id":`, `{"cwd":""}`, `{"cwd":"work/x"}`, `{"cwd":"./work/x"}`, `{"cwd":"../x"}`} {
			out, errw := call(agent, "SessionStart", payload)
			if errw != "" || sessionText(t, agent, out) != Note {
				t.Fatalf("%s payload %q: %q %q", agent, payload, out, errw)
			}
		}
	}
}

// The prompt leaves the judgment to the agent: it says when to look, what is
// worth writing, what is not; it does not say a message called for either.
func TestThePromptLeavesTheJudgmentToTheAgent(t *testing.T) {
	for _, want := range []string{"memory search", "memory add", "由你判断", "用户明确要你记住的，一定记", "流水账", "没说学到了什么", "只记教训", "memory skill", "memory --help",
		"也不查记忆，直接去看", "通用知识问答、简单计算也不查", "直接下指令的活（改界面、照设计稿修改、修问题）也要查", "不查的只有", "服从用户当下的话", "有依据才写", "没验证的猜测不记", "--source user", "--source inferred", "拿不准按 inferred", "别把推断写成用户的话", "一次性的选择别写成长期偏好", "排查出根因、试出可行做法的，当轮就写，别等下一轮回顾"} {
		if !strings.Contains(Note, want) {
			t.Fatalf("the prompt lacks %q:\n%s", want, Note)
		}
	}
	for _, not := range []string{"刚说了", "just stated", "pending"} {
		if strings.Contains(Note, not) {
			t.Fatalf("the prompt claims something about a message (%q)", not)
		}
	}
	for _, want := range []string{"线索，不是事实", "以后者为准", "核实"} {
		if !strings.Contains(Note, want) {
			t.Fatalf("the prompt does not tell the agent to weigh what it finds: lacks %q", want)
		}
	}
	// The prompt shows a write with both flags and says how to fill them: what
	// the prompt does not show, agents leave out.
	for _, want := range []string{write, kinds, keywords, fix, example} {
		if !strings.Contains(Note, want) {
			t.Fatalf("the prompt does not say how to fill a write's flags: lacks %q", want)
		}
	}
	// Once a session, so it may take the room to set the write out on lines of
	// its own, with an example, and the two ways to fix one, and to say what a
	// memory looks like (one thing, two sentences) and what is not worth one;
	// it may not grow past that. The limit is 1280 rather than 1010 because the
	// prompt also says what is not worth a search (a file, an outside source, a
	// tool's state right now) and to write what a diagnosis found in the turn
	// it was found: the last turn of a session has no turn after it to be
	// looked back over from; and holds writes to what is evidenced (no guess as
	// a fact, no one-off choice as a habit) and to say where a memory came from
	// (--source), which an agent writes only if the prompt shows it; and that a
	// directly instructed task (a UI change, a fix from a design) is no exemption
	// from the search, which only a plain lookup in the source is.
	if n := len([]rune(Note)); n > 1280 {
		t.Fatalf("the prompt is %d characters: it goes in front of every session", n)
	}
}

// Claude Code and Codex look back over a turn when the person's next message
// comes: the review rides along as context and holds nothing up, so a turn
// with nothing to record costs no reply of its own. What the person typed is
// not read: every message gets the same review.
func TestTheNextMessageBringsTheReviewOfTheLastTurn(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		for _, payload := range []string{
			`{"session_id":"s","cwd":"/work/x","permission_mode":"default","prompt":"记住：发版只走 release 分支"}`,
			`{"prompt":"今天天气怎么样"}`,
			"not json",
		} {
			out, errw := call(agent, "UserPromptSubmit", payload)
			want := LastTurn
			if agent == "claude" {
				want = claudeTurn
			}
			if errw != "" || added(t, "UserPromptSubmit", out) != want {
				t.Fatalf("%s %s: %q %q", agent, payload, out, errw)
			}
		}
	}
}

// The extensions of Pi and OpenCode ask at each message, sending nothing but
// the cwd. They get the same current-turn reminder Claude Code does: the review
// rides along with the message there too.
func TestPiAndOpencodeGetTheCurrentTurnReminderWithTheirCwd(t *testing.T) {
	for _, agent := range []string{"pi", "opencode"} {
		out, errw := call(agent, "UserPromptSubmit", `{"cwd":"/work/x"}`)
		if errw != "" || added(t, "UserPromptSubmit", out) != claudeTurn {
			t.Fatalf("%s: %q %q", agent, out, errw)
		}
		// Switched off for the directory (memory hooks off), neither moment speaks.
		env := map[string]string{"MEMORY_HOOKS": "off"}
		for _, event := range []string{"SessionStart", "UserPromptSubmit"} {
			if out, errw := callWith(env, agent, event, `{"cwd":"/work/x"}`); out != "" || errw != "" {
				t.Fatalf("%s %s while off: %q %q", agent, event, out, errw)
			}
		}
	}
}

// Claude receives the same reminder even on the first message: the previous
// turn is skipped there, but the current turn must still be checked before it
// answers, including when this will be the last turn in the session.
func TestClaudeReviewsTheCurrentTurnBeforeAnswering(t *testing.T) {
	for _, payload := range []string{
		`{"session_id":"new","prompt":"记住：月报先给组长核对"}`,
		`{"session_id":"continuing","prompt":"问题的根因是什么"}`,
		"not json",
	} {
		out, errw := call("claude", "UserPromptSubmit", payload)
		if errw != "" {
			t.Fatalf("payload %q: %s", payload, errw)
		}
		reminder := added(t, "UserPromptSubmit", out)
		for _, want := range []string{"先回顾上一轮", "会话刚开始就跳过", "本轮有值得记的内容", "形成时", "当轮查重并写", "最终回复前", "本轮已处理过的不用重复", "没有要记的，不为此运行命令", "悄悄做", "用户明确询问记忆状态就如实答复", "记忆库不可用要明确说明没有存入长期记忆", "不得声称已记下", "不要说“已记下”"} {
			if !strings.Contains(reminder, want) {
				t.Fatalf("payload %q: reminder lacks %q:\n%s", payload, want, reminder)
			}
		}
	}
}

// No review where it does not belong: plan mode, where the agent may not run
// commands; or a Codex subagent's task, which is no person's message.
func TestNoReviewWhereItDoesNotBelong(t *testing.T) {
	for _, c := range []struct{ agent, payload string }{
		{"claude", `{"permission_mode":"plan","prompt":"x"}`},
		{"codex", `{"permission_mode":"plan","prompt":"x"}`},
		{"codex", `{"agent_id":"a1","agent_type":"explorer","prompt":"look at the logs"}`},
	} {
		if out, errw := call(c.agent, "UserPromptSubmit", c.payload); out != "" || errw != "" {
			t.Fatalf("%s %s: %q %q", c.agent, c.payload, out, errw)
		}
	}
}

// Antigravity looks back when a turn ends: it is kept from stopping once; every
// stop after that one goes through, or it would never stop. The payloads are
// what Antigravity CLI sent (2026-11-25): continuationActive is false at every
// stop, so it is executionNum that says which stop this is.
func TestAnAntigravityTurnEndsWithTheReminderOnce(t *testing.T) {
	out, _ := call("antigravity", "Stop", `{"conversationId":"g","terminationReason":"NO_TOOL_CALL","continuationActive":false,"executionNum":0}`)
	if d, r := decision(t, out); d != "continue" || r != TurnEnd {
		t.Fatalf("%q", out)
	}
	for _, payload := range []string{
		// the stops the reminder brought about: continuationActive stays false
		`{"terminationReason":"NO_TOOL_CALL","continuationActive":false,"executionNum":1}`,
		`{"terminationReason":"NO_TOOL_CALL","continuationActive":false,"executionNum":2}`,
		`{"terminationReason":"NO_TOOL_CALL","executionNum":8}`,
		`{"terminationReason":"NO_TOOL_CALL","continuationActive":false}`, // does not say which stop: a loop is worse
		`{"terminationReason":"ERROR","executionNum":0}`,
		`{"terminationReason":"USER_CANCELED","executionNum":0}`,
		`{"terminationReason":"MAX_INVOCATIONS","executionNum":0}`,
		`{"terminationReason":"MAX_FORCED_INVOCATIONS","executionNum":0}`,
		`{`, // unreadable: a loop is worse than a missed reminder
	} {
		if d, _ := decision(t, first(call("antigravity", "Stop", payload))); d != "stop" {
			t.Fatalf("%s: not let stop", payload)
		}
	}
}

func first(out, _ string) string { return out }

// Whoever starts the agent can switch the review off — a script running
// `claude -p` looks no different from a person — and nothing else with it.
func TestTheReviewCanBeSwitchedOff(t *testing.T) {
	for _, off := range []string{"off", "OFF", "0", "false", " no "} {
		env := map[string]string{"MEMORY_REVIEW": off}
		if out, _ := callWith(env, "claude", "UserPromptSubmit", `{"prompt":"x"}`); out != "" {
			t.Fatalf("MEMORY_REVIEW=%q: %q", off, out)
		}
		out, _ := callWith(env, "antigravity", "Stop", `{"terminationReason":"NO_TOOL_CALL","executionNum":0}`)
		if d, _ := decision(t, out); d != "stop" {
			t.Fatalf("antigravity, MEMORY_REVIEW=%q: not let stop", off)
		}
		if out, _ := callWith(env, "codex", "SessionStart", "{}"); added(t, "SessionStart", out) != Note {
			t.Fatal("switching the review off took the session's prompt with it")
		}
	}
	for _, on := range []string{"", "on", "1"} {
		if out, _ := callWith(map[string]string{"MEMORY_REVIEW": on}, "codex", "UserPromptSubmit", "{}"); out == "" {
			t.Fatalf("MEMORY_REVIEW=%q: no review", on)
		}
	}
}

// The hook decides nothing about what the person typed: every moment but the
// ones an agent's review is tied to — a tool call, a compaction, another
// agent's moment — and any agent it does not know is not answered, only
// reported to the agent's error log.
func TestNothingElseIsAnswered(t *testing.T) {
	for agent, events := range map[string][]string{
		"claude":      {"Stop", "PostToolUse", "PreCompact", "Nope"},
		"codex":       {"Stop", "PostToolUse", "Nope"},
		"antigravity": {"UserPromptSubmit", "PreInvocation", "PostToolUse", "Nope"},
		"pi":          {"Stop", "before_agent_start", "PostToolUse", "Nope"},
		"opencode":    {"Stop", "chat.message", "PostToolUse", "Nope"},
	} {
		for _, event := range events {
			out, errw := call(agent, event, `{"prompt":"记住：发版只走 release 分支","lastUserInput":"记住：用 pnpm"}`)
			if out != "" || !strings.Contains(errw, "not an event memory answers") {
				t.Fatalf("%s %s: %q %q", agent, event, out, errw)
			}
		}
	}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop"} {
		if out, errw := call("vim", event, "{}"); out != "" || !strings.Contains(errw, "not an event memory answers") {
			t.Fatalf("an unknown agent's %s: %q %q", event, out, errw)
		}
	}
}

// The reviews ask the two questions, name the command for each, and spell
// out the way through when there is nothing to do: say nothing of it. They
// are short, since one comes with every turn.
func TestTheReviewsAskAndLetGo(t *testing.T) {
	for name, text := range map[string]string{"LastTurn": LastTurn, "ClaudeTurn": claudeTurn, "TurnEnd": TurnEnd} {
		for _, want := range []string{write, "memory confirm", "--outcome verified", "--supersedes", "contradicted",
			"用户要你记住的，一定记", "就不记", "没纠正、没拍板", "不要为此再去查", "不是用户",
			"写前先 `memory search`", "查重，不是第二问的确认", "不要新开一条", "排查出根因、试出可行做法不算顺利，要记",
			"用到且没发现问题就", "只是用过不算核实", "memory archive <id>", "--source <来源>"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s lacks %q:\n%s", name, want, text)
			}
		}
		// A review comes with every turn, so it stays one sentence per question;
		// 780 (LastTurn), 940 (Claude's additional current-turn reminder), or
		// 750 (TurnEnd) characters is that with the four ways a
		// memory can be wrong (archiving one that is simply over among them), the turns that need no write (and that a diagnosis
		// or a way that worked out is not one), and the search before a write
		// that keeps one topic from piling up, and the line that using a memory is
		// not checking it.
		limits := map[string]int{"LastTurn": 780, "ClaudeTurn": 940, "TurnEnd": 750}
		if n := len([]rune(text)); n > limits[name] {
			t.Fatalf("%s is %d characters: it comes with every turn", name, n)
		}
	}
	if !strings.Contains(LastTurn, "上一轮") || !strings.Contains(LastTurn, "悄悄做，回复里一个字也别提，直接回应用户这条消息") || !strings.Contains(LastTurn, "会话刚开始就跳过") {
		t.Fatalf("LastTurn does not say to answer the message and keep quiet about an empty review:\n%s", LastTurn)
	}
	// Only the review that comes with the person's message can send a new task
	// to a search: at a turn's end (TurnEnd) the next task has not come yet.
	if !strings.Contains(LastTurn, "若开启新任务或换了话题，回应前先照开头 [Memory] 的「查」查一次") || strings.Contains(TurnEnd, "回应前先") {
		t.Fatalf("only LastTurn sends a new task to a search:\n%s\n%s", LastTurn, TurnEnd)
	}
	if !strings.Contains(TurnEnd, "这一轮") || !strings.Contains(TurnEnd, "悄悄做，做完（或两件都没有）就直接结束，不要输出任何文字") {
		t.Fatalf("TurnEnd does not say to stop quietly:\n%s", TurnEnd)
	}
}

// Memory is not only for code: the agent may be doing research, writing,
// analysis or management. What is worth keeping is said once, in the session's
// prompt; the reviews point back to it instead of repeating it. And none of
// them speaks the words of one trade.
func TestThePromptsAreForAnyKindOfWork(t *testing.T) {
	if !strings.Contains(Note, worth) || !strings.Contains(Note, notWorth) || !strings.HasPrefix(Note, "[Memory]") {
		t.Fatal("the session's prompt does not say what is worth keeping")
	}
	for name, prompt := range map[string]string{"Note": Note, "LastTurn": LastTurn, "ClaudeTurn": claudeTurn, "TurnEnd": TurnEnd} {
		if name != "Note" && (strings.Contains(prompt, worth) || !strings.Contains(prompt, "开头 [Memory] 说的标准") || !strings.Contains(prompt, "记学到了什么，不记发生了什么")) {
			t.Fatalf("%s does not point back to the session's prompt, in short", name)
		}
		for _, trade := range []string{"git", "代码", "部署", "合并", "测试", "环境", "踩坑", "项目"} {
			if strings.Contains(prompt, trade) {
				t.Fatalf("%s speaks of %q, which belongs to one trade:\n%s", name, trade, prompt)
			}
		}
	}
}
