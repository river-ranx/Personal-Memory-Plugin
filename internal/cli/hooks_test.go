package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rules is what the rules file holds, "" if there is none.
func (r run) rules() string {
	b, _ := os.ReadFile(filepath.Join(r.home, "hooks.rules"))
	return string(b)
}

// sessionStart is what a Claude Code session start in dir is answered with.
func (r run) sessionStart(dir string) string {
	r.t.Helper()
	code, out := r.memory(`{"cwd":"`+dir+`"}`, "hook", "claude", "SessionStart")
	if code != 0 {
		r.t.Fatalf("hook: %d %q", code, out)
	}
	return strings.TrimSpace(out)
}

func TestHooksOffHereHoldsHereAndBelowAndOnUndoesIt(t *testing.T) {
	r := newRun(t)
	sub := filepath.Join(r.cwd, "deep", "er")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if r.sessionStart(r.cwd) == "" {
		t.Fatal("the hooks should start on")
	}
	code, out := r.memory("", "hooks", "off")
	if code != 0 || !strings.Contains(out, "Hooks are off for "+r.cwd) {
		t.Fatalf("off: %d %q", code, out)
	}
	if got := r.rules(); got != "off "+r.cwd+"\n" {
		t.Fatalf("rules: %q", got)
	}
	if r.sessionStart(r.cwd) != "" || r.sessionStart(sub) != "" {
		t.Fatal("the hooks spoke where they were off")
	}
	if r.sessionStart(filepath.Dir(r.cwd)) == "" {
		t.Fatal("the hooks went quiet in a directory above")
	}
	// Twice is the same; and the memory itself still works.
	if code, _ := r.memory("", "hooks", "off"); code != 0 || strings.Count(r.rules(), "\n") != 1 {
		t.Fatalf("off twice: %q", r.rules())
	}
	r.add("发版只走 release 分支，因为 main 不触发签名流水线")
	if _, out := r.memory("", "search", "release"); !strings.Contains(out, "release 分支") {
		t.Fatalf("search in a directory whose hooks are off: %q", out)
	}
	code, out = r.memory("", "hooks", "on")
	if code != 0 || !strings.Contains(out, "Hooks are on for "+r.cwd) {
		t.Fatalf("on: %d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(r.home, "hooks.rules")); !os.IsNotExist(err) {
		t.Fatalf("no rule is left to keep: %q", r.rules())
	}
	if r.sessionStart(sub) == "" {
		t.Fatal("the hooks stayed off")
	}
}

func TestHooksOffAllAndAnOnInsideIt(t *testing.T) {
	r := newRun(t)
	open := filepath.Join(r.cwd, "open")
	if err := os.MkdirAll(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if code, out := r.memory("", "hooks", "off", "--all"); code != 0 || !strings.Contains(out, "Hooks are off for everywhere") {
		t.Fatalf("%d %q", code, out)
	}
	if r.sessionStart(r.cwd) != "" || r.sessionStart("/anywhere/else") != "" {
		t.Fatal("off everywhere should hold everywhere")
	}
	// A relative directory is taken from where the command runs.
	if code, out := r.memory("", "hooks", "on", "open"); code != 0 || !strings.Contains(out, open) {
		t.Fatalf("%d %q", code, out)
	}
	if r.sessionStart(open) == "" || r.sessionStart(r.cwd) != "" {
		t.Fatal("an on inside an off everywhere should hold for its directory only")
	}
	if want := "off /\non " + open + "\n"; r.rules() != want {
		t.Fatalf("rules: %q, want %q", r.rules(), want)
	}
	if code, _ := r.memory("", "hooks", "on", "--all"); code != 0 || r.rules() != "" {
		t.Fatalf("on everywhere left %q", r.rules())
	}
}

func TestHooksStatusSaysWhatDecidesAndListsTheRules(t *testing.T) {
	r := newRun(t)
	if _, out := r.memory("", "hooks", "status"); !strings.Contains(out, "Hooks are on at "+r.cwd) || !strings.Contains(out, "Rules: none") {
		t.Fatalf("%q", out)
	}
	r.memory("", "hooks", "off")
	sub := filepath.Join(r.cwd, "x")
	_, out := r.memory("", "hooks", "status", sub)
	for _, want := range []string{"Hooks are off at " + sub, `the rule "off ` + r.cwd + `"`, "off " + r.cwd, "changed today"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q: %q", want, out)
		}
	}
}

// MEMORY_HOOKS outranks the rules, and status and off both say so.
func TestTheEnvironmentIsSaidToOutrankTheRules(t *testing.T) {
	r := newRun(t)
	env := func(v string) (int, string) {
		var out, errw bytes.Buffer
		code := Main([]string{"hooks", "off"}, Env{
			Getenv: func(k string) string {
				switch k {
				case "MEMORY_HOME":
					return r.home
				case "MEMORY_HOOKS":
					return v
				}
				return ""
			},
			Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errw, Cwd: r.cwd,
		})
		return code, out.String() + errw.String()
	}
	if code, out := env("on"); code != 0 || !strings.Contains(out, "MEMORY_HOOKS=on in this environment outranks the rules") {
		t.Fatalf("%d %q", code, out)
	}
	var out, errw bytes.Buffer
	Main([]string{"hooks", "status"}, Env{
		Getenv: func(k string) string {
			if k == "MEMORY_HOME" {
				return r.home
			}
			if k == "MEMORY_HOOKS" {
				return "on"
			}
			return ""
		},
		Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errw, Cwd: r.cwd,
	})
	if !strings.Contains(out.String(), "Hooks are on at") || !strings.Contains(out.String(), "MEMORY_HOOKS=on in the environment") {
		t.Fatalf("%q", out.String())
	}
}

func TestHooksIsUsedCorrectly(t *testing.T) {
	r := newRun(t)
	for _, args := range [][]string{
		{"hooks"}, {"hooks", "maybe"}, {"hooks", "off", "--all", "/x"}, {"hooks", "off", "/a", "/b"},
		{"hooks", "off", "--nope"}, {"hooks", "status", "--all"},
	} {
		code, out := r.memory("", args...)
		if code == 0 || !strings.Contains(out, "usage: memory hooks") {
			t.Errorf("%v: %d %q", args, code, out)
		}
	}
	if r.rules() != "" {
		t.Fatalf("a misuse wrote %q", r.rules())
	}
	for _, args := range [][]string{{"hooks", "--help"}, {"help", "hooks"}} {
		if code, out := r.memory("", args...); code != 0 || !strings.Contains(out, "MEMORY_HOOKS") || !strings.Contains(out, "--all") {
			t.Errorf("%v: %d %q", args, code, out)
		}
	}
	if _, out := r.memory("", "--help"); !strings.Contains(out, "hooks") {
		t.Errorf("the overview does not name hooks: %q", out)
	}
}
