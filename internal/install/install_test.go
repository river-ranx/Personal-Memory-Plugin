package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"memory"
)

func TestNestedHooksKeepOthersAndReplaceOnlyOurs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	// memory's entry from a binary at another path is replaced; the person's
	// own hooks stay.
	// An install replaces every entry of memory's, whatever its event — here a
	// Stop entry memory no longer hooks for Claude Code.
	other := `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"},{"type":"command","command":"'/old/memory' hook claude Stop"}]}],
	  "SessionStart":[{"hooks":[{"type":"command","command":"'/old/memory' hook claude SessionStart"}]}]}}`
	if err := os.WriteFile(path, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 { // installing twice changes nothing more
		if err := setNestedHooks(path, "claude", "/new/memory"); err != nil {
			t.Fatal(err)
		}
	}
	root := read(t, path)
	if root["model"] != "opus" {
		t.Fatal("an unrelated setting was lost")
	}
	hooks := root["hooks"].(map[string]any)
	// memory's two events, and the person's own Stop hook, untouched.
	if len(hooks) != 3 || hooks["SessionStart"] == nil || hooks["UserPromptSubmit"] == nil || hooks["Stop"] == nil {
		t.Fatalf("events %v", keys(hooks))
	}
	if stop := dump(hooks["Stop"]); len(hooks["Stop"].([]any)) != 1 || !strings.Contains(stop, "say done") || strings.Contains(stop, "memory") {
		t.Fatalf("Stop: %s", stop)
	}
	if prompt := dump(hooks["UserPromptSubmit"]); strings.Count(prompt, "'/new/memory' hook claude UserPromptSubmit") != 1 {
		t.Fatalf("UserPromptSubmit: %s", prompt)
	}
	start := dump(hooks["SessionStart"])
	if strings.Contains(start, "/old/") || strings.Count(start, "/new/memory") != 1 {
		t.Fatalf("SessionStart: %s", start)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if b, _ := os.ReadFile(path + ".memory-backup"); string(b) != other {
		t.Fatal("no backup of the original")
	}

	if err := setNestedHooks(path, "claude", ""); err != nil {
		t.Fatal(err)
	}
	root = read(t, path)
	hooks = root["hooks"].(map[string]any)
	if len(hooks) != 1 || len(hooks["Stop"].([]any)) != 1 {
		t.Fatalf("after uninstall: %s", dump(hooks))
	}
}

func TestAntigravityHookIsOneNamedEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	os.WriteFile(path, []byte(`{"lint":{"Stop":[{"command":"./lint.sh"}]}}`), 0o644)
	if err := setNamedHook(path, "/bin/memory"); err != nil {
		t.Fatal(err)
	}
	root := read(t, path)
	entry := dump(root[SkillName])
	for _, want := range []string{`"SessionStart"`, `'/bin/memory' hook antigravity SessionStart`, `"Stop"`, `'/bin/memory' hook antigravity Stop`} {
		if !strings.Contains(entry, want) {
			t.Fatalf("lacks %s: %s", want, entry)
		}
	}
	for _, gone := range []string{`"PreInvocation"`, `"PostToolUse"`} {
		if strings.Contains(entry, gone) {
			t.Fatalf("still hooks %s: %s", gone, entry)
		}
	}
	if err := setNamedHook(path, ""); err != nil {
		t.Fatal(err)
	}
	if root = read(t, path); len(root) != 1 || root["lint"] == nil {
		t.Fatalf("after uninstall: %s", dump(root))
	}
}

// Pi and OpenCode have no hooks: memory is one extension file, which runs the
// binary by its path — written as a JavaScript string — and is removed again. A
// memory.ts of the person's own is never touched, nor is the other agent's.
func TestExtensionIsOneFileOfOurs(t *testing.T) {
	for agent, src := range map[string]string{"pi": memory.PiExtension, "opencode": memory.OpencodeExtension} {
		path := filepath.Join(t.TempDir(), "memory.ts")
		for range 2 { // installing twice changes nothing more
			if err := setExtension(path, agent, src, `/a b/it's "q"\memory`); err != nil {
				t.Fatal(err)
			}
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		got := string(b)
		if !strings.HasPrefix(got, extensionMarker(agent)) || strings.Contains(got, "{{") {
			t.Fatalf("%s: not a finished extension of ours:\n%s", agent, got)
		}
		if want := `const MEMORY = "/a b/it's \"q\"\\memory";`; !strings.Contains(got, want) {
			t.Fatalf("%s: path not set as a JavaScript string, want %s:\n%s", agent, want, got)
		}
		if !strings.Contains(got, `"hook", "`+agent+`"`) {
			t.Fatalf("%s: the extension does not ask `memory hook %s`", agent, agent)
		}
		if err := setExtension(path, agent, src, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s: still there after uninstall: %v", agent, err)
		}
		if err := setExtension(path, agent, src, ""); err != nil { // nothing to remove is fine
			t.Fatal(err)
		}

		own := "// my own memory.ts\n"
		os.WriteFile(path, []byte(own), 0o644)
		for _, bin := range []string{"/bin/memory", ""} {
			if err := setExtension(path, agent, src, bin); err == nil || !strings.Contains(err.Error(), "not memory's extension") {
				t.Fatalf("%s, bin %q: %v", agent, bin, err)
			}
		}
		if b, _ := os.ReadFile(path); string(b) != own {
			t.Fatalf("%s: a file that is not ours was changed", agent)
		}
		// The other agent's extension is a file of someone else's too.
		other := "pi"
		if agent == "pi" {
			other = "opencode"
		}
		os.WriteFile(path, []byte(extensionMarker(other)+"\n"), 0o644)
		if err := setExtension(path, agent, src, "/bin/memory"); err == nil {
			t.Fatalf("%s overwrote %s's extension", agent, other)
		}
	}
}

// Pi's skill and extension live under its agent directory, which
// PI_CODING_AGENT_DIR moves; uninstall takes both out. (Install itself refuses
// a test binary's path, so the files are put there by hand.)
func TestPiLivesUnderItsAgentDir(t *testing.T) {
	dir := t.TempDir()
	env := func(k string) string {
		if k == "PI_CODING_AGENT_DIR" {
			return dir
		}
		return ""
	}
	tg, err := targetOf("pi", env)
	if err != nil || tg.skills != filepath.Join(dir, "skills") || tg.hooks != filepath.Join(dir, "extensions", "memory.ts") {
		t.Fatalf("%+v %v", tg, err)
	}
	if err := tg.setHooks("/bin/memory"); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(tg.skills, SkillName), 0o755)
	os.WriteFile(filepath.Join(tg.skills, SkillName, "SKILL.md"), []byte("x"), 0o644)
	if got := Installed(env); !slices.Contains(got, "pi") {
		t.Fatalf("Installed: %v", got)
	}
	if _, err := Uninstall("pi", env); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"skills/memory", "extensions/memory.ts"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Fatalf("%s still there: %v", f, err)
		}
	}
}

// OpenCode's skill and plugin live under its config directory, which
// OPENCODE_CONFIG_DIR moves, else XDG_CONFIG_HOME/opencode, else ~/.config/opencode.
func TestOpencodeLivesUnderItsConfigDir(t *testing.T) {
	dir := t.TempDir()
	envOf := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }

	env := envOf(map[string]string{"OPENCODE_CONFIG_DIR": dir, "XDG_CONFIG_HOME": "/elsewhere"})
	tg, err := targetOf("opencode", env)
	if err != nil || tg.skills != filepath.Join(dir, "skills") || tg.hooks != filepath.Join(dir, "plugins", "memory.ts") {
		t.Fatalf("%+v %v", tg, err)
	}
	if tg, _ := targetOf("opencode", envOf(map[string]string{"XDG_CONFIG_HOME": dir})); tg.hooks != filepath.Join(dir, "opencode", "plugins", "memory.ts") {
		t.Fatalf("XDG_CONFIG_HOME: %+v", tg)
	}
	home, _ := os.UserHomeDir()
	if tg, _ := targetOf("opencode", envOf(nil)); tg.hooks != filepath.Join(home, ".config", "opencode", "plugins", "memory.ts") {
		t.Fatalf("default: %+v", tg)
	}

	tg, _ = targetOf("opencode", env)
	if err := tg.setHooks("/bin/memory"); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(tg.skills, SkillName), 0o755)
	os.WriteFile(filepath.Join(tg.skills, SkillName, "SKILL.md"), []byte("x"), 0o644)
	if got := Installed(env); !slices.Contains(got, "opencode") {
		t.Fatalf("Installed: %v", got)
	}
	if _, err := Uninstall("opencode", env); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"skills/memory", "plugins/memory.ts"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Fatalf("%s still there: %v", f, err)
		}
	}
}

func TestAPathWithAQuoteIsQuoted(t *testing.T) {
	if got := command("/a b/it's/memory", "codex", "Stop"); got != `'/a b/it'\''s/memory' hook codex Stop` {
		t.Fatal(got)
	}
	if !ours.MatchString(command("/x/memory", "codex", "Stop") + " ") {
		t.Fatal("our own command is not recognised")
	}
}

// A hook written as `Memory` runs the same binary as `memory` on macOS: an
// install must take it for its own, or it stays beside the new one and the
// prompt comes twice.
func TestAHookWrittenInAnotherCaseIsOursToo(t *testing.T) {
	for _, c := range []string{"'/u/.local/bin/Memory' hook claude SessionStart", "'/u/.local/bin/memory' hook codex UserPromptSubmit"} {
		if !ours.MatchString(c + " ") {
			t.Fatalf("not recognised as ours: %s", c)
		}
	}
	if ours.MatchString("'/u/.local/bin/other' hook claude SessionStart ") {
		t.Fatal("another tool's hook taken for ours")
	}
}

func read(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	root := map[string]any{}
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatal(err)
	}
	return root
}

func dump(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
