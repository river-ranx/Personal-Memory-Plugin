package hooks

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRulesAreReadLineByLineAndTyposHaveNoSay(t *testing.T) {
	got := ParseRules(`# a comment
off /work/secret

on  /work/secret/public
off relative/dir
maybe /work/x
off
off /work/trailing/
`)
	want := []Rule{{false, "/work/secret"}, {true, "/work/secret/public"}, {false, "/work/trailing"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	if back := ParseRules(FormatRules(got)); !reflect.DeepEqual(back, got) {
		t.Fatalf("a round trip changed the rules: %v", back)
	}
}

func TestADirectoryRuleHoldsDownAndNeverUp(t *testing.T) {
	rules := []Rule{{false, "/work/secret"}}
	for cwd, off := range map[string]bool{
		"/work/secret":         true,
		"/work/secret/a/b":     true,
		"/work":                false, // above: not held
		"/work/secretive":      false, // a name that only starts the same
		"/other":               false,
		"":                     false, // no directory: no rule but "/" can speak
		"relative/path":        false,
		"/work/secret/../open": false, // not cleaned by the caller, a different path
	} {
		if got := DecideFrom(rules, cwd).Off; got != off {
			t.Errorf("cwd %q: off=%v, want %v", cwd, got, off)
		}
	}
}

func TestTheMostSpecificRuleWinsAndALaterOneBreaksATie(t *testing.T) {
	rules := []Rule{{false, "/work"}, {true, "/work/public"}, {false, "/work/public/private"}}
	for cwd, off := range map[string]bool{
		"/work/a":                true,
		"/work/public":           false,
		"/work/public/x":         false,
		"/work/public/private":   true,
		"/work/public/private/y": true,
	} {
		if got := DecideFrom(rules, cwd).Off; got != off {
			t.Errorf("cwd %q: off=%v, want %v", cwd, got, off)
		}
	}
	tie := []Rule{{false, "/work"}, {true, "/work"}}
	if DecideFrom(tie, "/work/x").Off {
		t.Error("of two rules for one directory the later should win")
	}
}

// The rule for "/" is the rule for everywhere, and the only one that can speak
// for a session that did not say where it is.
func TestTheRootRuleIsGlobal(t *testing.T) {
	rules := []Rule{{false, "/"}}
	for _, cwd := range []string{"/", "/any/where", "", "not-absolute"} {
		if d := DecideFrom(rules, cwd); !d.Off || d.Source != "rule" {
			t.Errorf("cwd %q: %+v", cwd, d)
		}
	}
	if !DecideFrom([]Rule{{false, "/"}, {true, "/work"}}, "/other").Off || DecideFrom([]Rule{{false, "/"}, {true, "/work"}}, "/work/x").Off {
		t.Error("a directory rule should still be able to open what everywhere is off")
	}
	if d := DecideFrom(nil, "/work"); d.Off || d.Source != "default" {
		t.Errorf("no rules: %+v", d)
	}
}

// An agent may report a directory as a link or as the path it resolves to.
func TestADirectoryMatchesAsALinkOrAsResolved(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symbolic links here")
	}
	// A working directory exists, which is what lets the file system resolve it.
	if err := os.Mkdir(filepath.Join(real, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(real)
	for _, rule := range []string{real, link, resolved} {
		for _, cwd := range []string{real, link, filepath.Join(link, "sub"), resolved} {
			if !DecideFrom([]Rule{{false, rule}}, cwd).Off {
				t.Errorf("rule %q should hold for %q", rule, cwd)
			}
		}
	}
}

func TestTheEnvironmentOutranksTheRules(t *testing.T) {
	home := t.TempDir()
	if err := WriteRules(filepath.Join(home, RulesFile), []Rule{{false, "/work"}}); err != nil {
		t.Fatal(err)
	}
	get := func(v string) func(string) string {
		return func(k string) string {
			switch k {
			case "MEMORY_HOME":
				return home
			case "MEMORY_HOOKS":
				return v
			}
			return ""
		}
	}
	for v, off := range map[string]bool{"": true, "garbage": true, "on": false, " ON ": false, "1": false, "yes": false, "off": true} {
		if got := Decide("/work/x", get(v)).Off; got != off {
			t.Errorf("MEMORY_HOOKS=%q in a directory whose rule is off: off=%v, want %v", v, got, off)
		}
	}
	for _, v := range []string{"off", "0", "false", "no"} {
		if d := Decide("/elsewhere", get(v)); !d.Off || d.Source != "env" {
			t.Errorf("MEMORY_HOOKS=%q: %+v", v, d)
		}
	}
	if d := Decide("/elsewhere", get("")); d.Off || d.Source != "default" {
		t.Errorf("nothing says: %+v", d)
	}
}

// A file that cannot be read, or is nonsense, leaves the hooks on.
func TestAnUnreadableFileLeavesTheHooksOn(t *testing.T) {
	home := t.TempDir()
	get := func(k string) string {
		if k == "MEMORY_HOME" {
			return home
		}
		return ""
	}
	path := filepath.Join(home, RulesFile)
	if Decide("/work", get).Off {
		t.Fatal("no file")
	}
	if err := os.WriteFile(path, []byte("\x00\x01 garbage\n???\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Decide("/work", get).Off {
		t.Fatal("a file of nonsense switched the hooks off")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil { // a directory where the file should be
		t.Fatal(err)
	}
	if Decide("/work", get).Off {
		t.Fatal("an unreadable file switched the hooks off")
	}
}

func TestWithKeepsTheRulesAsFewAsTheyCanBe(t *testing.T) {
	// Off is always written; one for the same directory is replaced.
	r := With(nil, "/work/a", false)
	if !reflect.DeepEqual(r, []Rule{{false, "/work/a"}}) {
		t.Fatalf("%v", r)
	}
	r = With(r, "/work/a", false)
	if len(r) != 1 {
		t.Fatalf("off twice: %v", r)
	}
	// On with nothing above that is off is no rule at all: the rule just goes.
	if r = With(r, "/work/a", true); len(r) != 0 {
		t.Fatalf("on again: %v", r)
	}
	// On under a directory that is off is a rule, which holds against it.
	r = With(With(nil, "/work", false), "/work/public", true)
	if !reflect.DeepEqual(r, []Rule{{false, "/work"}, {true, "/work/public"}}) {
		t.Fatalf("%v", r)
	}
	if DecideFrom(r, "/work/public/x").Off || !DecideFrom(r, "/work/x").Off {
		t.Fatalf("the rules do not do what was asked: %v", r)
	}
	// An on that is left with nothing above it to open goes with it.
	r = With(With(With(nil, "/", false), "/work/open", true), "/", true)
	if len(r) != 0 {
		t.Fatalf("an idle on was kept: %v", r)
	}
	// Switching everywhere on keeps what the directories say.
	r = With(With(With(nil, "/", false), "/work/secret", false), "/", true)
	if !reflect.DeepEqual(r, []Rule{{false, "/work/secret"}}) {
		t.Fatalf("%v", r)
	}
}

func TestRulesAreWrittenWholeAndAnEmptyListRemovesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", RulesFile)
	if err := WriteRules(path, []Rule{{false, "/work"}}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "off /work\n" {
		t.Fatalf("%q %v", b, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), RulesFile+".*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	if err := WriteRules(path, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the file stays: %v", err)
	}
	if err := WriteRules(path, nil); err != nil {
		t.Fatalf("removing what is not there is not an error: %v", err)
	}
}

// What the hook does when it is off, for every agent and every event: nothing
// is said, but Antigravity's Stop is answered, to let it stop. And with the
// switch on, as it was.
func TestAHookThatIsOffSaysNothing(t *testing.T) {
	home := t.TempDir()
	if err := WriteRules(filepath.Join(home, RulesFile), []Rule{{false, "/work/secret"}}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		env  map[string]string
		cwd  string
	}{
		{"the environment", map[string]string{"MEMORY_HOOKS": "off"}, "/work/open"},
		{"a rule", map[string]string{"MEMORY_HOME": home}, "/work/secret/deep"},
	}
	for _, c := range cases {
		payload := `{"cwd":"` + c.cwd + `","terminationReason":"NO_TOOL_CALL","executionNum":0}`
		for agent, events := range Events {
			for _, event := range events {
				out, errw := callWith(c.env, agent, event, payload)
				if event == "Stop" {
					if d, _ := decision(t, out); d != "stop" || errw != "" {
						t.Errorf("%s: %s %s: %q %q", c.name, agent, event, out, errw)
					}
					continue
				}
				if out != "" || errw != "" {
					t.Errorf("%s: %s %s said %q %q", c.name, agent, event, out, errw)
				}
			}
		}
	}
	// Outside the rule's directory, or with the environment saying on, as usual.
	for _, c := range []struct {
		env map[string]string
		cwd string
	}{
		{map[string]string{"MEMORY_HOME": home}, "/work/open"},
		{map[string]string{"MEMORY_HOME": home}, "/work"},
		{map[string]string{"MEMORY_HOME": home, "MEMORY_HOOKS": "on"}, "/work/secret"},
	} {
		out, _ := callWith(c.env, "claude", "SessionStart", `{"cwd":"`+c.cwd+`"}`)
		if !strings.Contains(sessionText(t, "claude", out), "[Memory]") {
			t.Errorf("%v at %s: the hook was silenced", c.env, c.cwd)
		}
	}
}

// A session that does not say where it is is still silenced by the rule for
// everywhere, and by no other.
func TestWithoutADirectoryOnlyTheRootRuleSpeaks(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, RulesFile)
	env := map[string]string{"MEMORY_HOME": home}
	if err := WriteRules(path, []Rule{{false, "/work"}}); err != nil {
		t.Fatal(err)
	}
	if out, _ := callWith(env, "codex", "UserPromptSubmit", `not json`); out == "" {
		t.Fatal("a directory rule silenced a session with no directory")
	}
	if err := WriteRules(path, []Rule{{false, "/"}}); err != nil {
		t.Fatal(err)
	}
	if out, _ := callWith(env, "codex", "UserPromptSubmit", `not json`); out != "" {
		t.Fatalf("the rule for everywhere did not hold: %q", out)
	}
}
