// Installed by `memory install pi`; changes here are overwritten by the next install.
//
// Pi has no command hooks, so this is the whole bridge: before each run it asks
// `memory hook pi …` what to add, and adds it. What to say, and whether to say
// anything (`memory hooks off`, MEMORY_HOOKS, MEMORY_REVIEW), is memory's to
// decide; this file decides nothing and never fails a run.
import { spawn } from "node:child_process";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

const MEMORY = "{{MEMORY_JS}}";

// hook is the additionalContext memory answers event with, or "" for no answer.
function hook(event: string, cwd: string): Promise<string> {
	return new Promise((resolve) => {
		let out = "";
		const done = () => {
			try {
				resolve(JSON.parse(out)?.hookSpecificOutput?.additionalContext ?? "");
			} catch {
				resolve("");
			}
		};
		try {
			const child = spawn(MEMORY, ["hook", "pi", event], { stdio: ["pipe", "pipe", "ignore"], timeout: 10_000 });
			child.stdout.on("data", (chunk) => (out += chunk));
			child.on("error", () => resolve(""));
			child.on("close", done);
			child.stdin.on("error", () => {});
			child.stdin.end(JSON.stringify({ cwd }));
		} catch {
			resolve("");
		}
	});
}

export default function (pi: ExtensionAPI) {
	pi.on("before_agent_start", async (event, ctx) => {
		const user = event.messageType === "user";
		const [note, review] = await Promise.all([
			hook("SessionStart", ctx.cwd),
			user ? hook("UserPromptSubmit", ctx.cwd) : Promise.resolve(""),
		]);
		// The prompt about the memory is a system-prompt section: it stays put across
		// turns and compaction. The review of a turn rides along with the message.
		if (note) event.systemPromptOptions.sections.memory = note;
		if (review) return { message: { customType: "memory", content: review, display: false } };
	});
}
