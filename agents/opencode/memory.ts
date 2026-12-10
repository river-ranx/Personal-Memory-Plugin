// Installed by `memory install opencode`; changes here are overwritten by the next install.
//
// OpenCode has no command hooks, so this is the whole bridge: it asks
// `memory hook opencode …` what to add, and adds it. What to say, and whether to
// say anything (`memory hooks off`, MEMORY_HOOKS, MEMORY_REVIEW), is memory's to
// decide; this file decides nothing and never fails a run.
import { spawn } from "node:child_process";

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
			const child = spawn(MEMORY, ["hook", "opencode", event], { stdio: ["pipe", "pipe", "ignore"], timeout: 10_000 });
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

export default {
	id: "memory",
	async setup(ctx: any) {
		const cwd: string = ctx.location.directory;
		// Per session: the prompt about the memory, asked once, and the review of the
		// turn, asked at each message of the person's and kept for the model calls
		// the turn makes (tool results come back to the model as calls of their own).
		const notes = new Map<string, Promise<string>>();
		const reviews = new Map<string, string>();

		await ctx.session.hook("prompt", async (event: any) => {
			reviews.set(event.sessionID, await hook("UserPromptSubmit", cwd));
		});
		await ctx.session.hook("context", async (event: any) => {
			if (!notes.has(event.sessionID)) notes.set(event.sessionID, hook("SessionStart", cwd));
			const note = await notes.get(event.sessionID);
			for (const text of [note, reviews.get(event.sessionID)]) {
				if (text) event.system.push({ type: "text", text });
			}
		});
	},
};
