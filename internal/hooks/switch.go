package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The switch: whether the hooks speak at all. Three things decide it, the first
// that says anything winning:
//
//  1. MEMORY_HOOKS in the environment of whoever started the agent — on or off.
//     An app that drives the agent sets it for the processes it starts, and it
//     ends with them: nothing is left behind to be cleaned up or forgotten.
//  2. The rules in $MEMORY_HOME/hooks.rules, one per line: "off /some/dir" or
//     "on /some/dir". A rule holds for that directory and everything below it,
//     never for the directories above; the most specific rule that holds wins,
//     and of two for the same directory the later one. The rule for "/" is the
//     one for everywhere, which is how the hooks are switched off altogether.
//  3. Otherwise they are on.
//
// Off is all or nothing: no prompt at a session's start, no review of a turn.
// It switches the reminders off, not the memory: the commands still work, and
// an agent that is told to search will. The hook reads one small file and
// never opens the database; a file it cannot read is no rules, so the hooks
// stay on — memory is a help, and a broken switch must not get in the agent's
// way.

// RulesFile is the name of the rules, in the memory directory.
const RulesFile = "hooks.rules"

// Rule is one line of the rules: the hooks are on or off from Dir down.
type Rule struct {
	On  bool
	Dir string
}

func (r Rule) String() string {
	if r.On {
		return "on " + r.Dir
	}
	return "off " + r.Dir
}

// Home is the memory directory: $MEMORY_HOME, by default ~/.memory.
func Home(getenv func(string) string) (string, error) {
	if home := getenv("MEMORY_HOME"); home != "" {
		return home, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".memory"), nil
}

// RulesPath is where the rules are kept.
func RulesPath(getenv func(string) string) (string, error) {
	home, err := Home(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, RulesFile), nil
}

// ParseRules reads the rules. A blank line, a comment (#) and a line that is
// not "on|off <absolute directory>" are skipped: a typo in the file must not
// take the hooks down, and what is skipped has no say.
func ParseRules(text string) []Rule {
	var rules []Rule
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		word, dir, ok := strings.Cut(line, " ")
		dir = strings.TrimSpace(dir)
		if !ok || !filepath.IsAbs(dir) || (word != "on" && word != "off") {
			continue
		}
		rules = append(rules, Rule{On: word == "on", Dir: filepath.Clean(dir)})
	}
	return rules
}

// FormatRules is the rules as the file holds them.
func FormatRules(rules []Rule) string {
	var b strings.Builder
	for _, r := range rules {
		b.WriteString(r.String() + "\n")
	}
	return b.String()
}

// ReadRules is the rules at path; none if there is no file or it cannot be read.
func ReadRules(path string) []Rule {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return ParseRules(string(b))
}

// Decision is whether the hooks speak at cwd, and what decided it.
type Decision struct {
	Off bool
	// Source is "env" (MEMORY_HOOKS), "rule" or "default".
	Source string
	// Rule is the rule that decided, when Source is "rule".
	Rule Rule
}

// Decide is whether the hooks are off for an agent working in cwd. A cwd that
// is missing or not absolute is no directory at all: only the rule for "/",
// which holds everywhere, can speak for it.
func Decide(cwd string, getenv func(string) string) Decision {
	if on, set := envSwitch(getenv); set {
		return Decision{Off: !on, Source: "env"}
	}
	path, err := RulesPath(getenv)
	if err != nil {
		return Decision{Source: "default"}
	}
	return DecideFrom(ReadRules(path), cwd)
}

// DecideFrom is [Decide] for rules already read, and no environment.
func DecideFrom(rules []Rule, cwd string) Decision {
	best, bestLen := -1, -1
	for i, r := range rules {
		if n := holds(r.Dir, cwd); n >= bestLen && n >= 0 {
			best, bestLen = i, n
		}
	}
	if best < 0 {
		return Decision{Source: "default"}
	}
	return Decision{Off: !rules[best].On, Source: "rule", Rule: rules[best]}
}

// envSwitch is MEMORY_HOOKS: on (on, 1, true, yes) or off (off, 0, false, no);
// anything else, or nothing, says nothing.
func envSwitch(getenv func(string) string) (on, set bool) {
	switch strings.ToLower(strings.TrimSpace(getenv("MEMORY_HOOKS"))) {
	case "on", "1", "true", "yes":
		return true, true
	case "off", "0", "false", "no":
		return false, true
	}
	return false, false
}

// holds is how specific the rule for dir is for cwd — the length of the
// directory it names — or -1 if it does not hold there. It holds for dir and
// below, not above. A directory is compared as written and as the file system
// resolves it (a symbolic link, /tmp for /private/tmp), since an agent may
// report either.
func holds(dir, cwd string) int {
	cwdKnown := filepath.IsAbs(cwd)
	best := -1
	for _, d := range spellings(dir) {
		if d != "/" && !cwdKnown {
			continue
		}
		if !cwdKnown {
			best = max(best, len(d))
			continue
		}
		for _, c := range spellings(cwd) {
			if c == d || strings.HasPrefix(c, strings.TrimSuffix(d, "/")+"/") {
				best = max(best, len(d))
			}
		}
	}
	return best
}

// spellings is path cleaned, and as the file system resolves it when that is
// another spelling.
func spellings(path string) []string {
	clean := filepath.Clean(path)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		out = append(out, resolved)
	}
	return out
}

// With is rules after the hooks are switched on or off from dir down: the
// rule for dir, if there is one, is replaced. Off is always written, so that a
// later switch of a directory above does not change this one. On is written
// only where something above would still have it off; otherwise there is
// nothing to say, and the rule for dir just goes. The result is [Decision] for
// dir as it will be, which the command reports.
func With(rules []Rule, dir string, on bool) []Rule {
	dir = filepath.Clean(dir)
	var out []Rule
	for _, r := range rules {
		if r.Dir != dir {
			out = append(out, r)
		}
	}
	if !on || DecideFrom(out, dir).Off {
		out = append(out, Rule{On: on, Dir: dir})
	}
	return withoutIdleOns(out)
}

// withoutIdleOns drops the "on" rules that say nothing: the ones where the
// rules above would have it on anyway, which is what is left of an "on" made
// inside a directory that has since been switched on. Dropping one changes no
// decision, since it only ever repeats what is above it.
func withoutIdleOns(rules []Rule) []Rule {
	for {
		dropped := false
		for i, r := range rules {
			if !r.On {
				continue
			}
			rest := append(append([]Rule{}, rules[:i]...), rules[i+1:]...)
			if !DecideFrom(rest, r.Dir).Off {
				rules, dropped = rest, true
				break
			}
		}
		if !dropped {
			return rules
		}
	}
}

// WriteRules saves rules at path, making the directory if need be; none removes
// the file. Written to a file of its own and renamed over, so a hook reading it
// never sees half of it.
func WriteRules(path string, rules []Rule) error {
	if len(rules) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), RulesFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(FormatRules(rules)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Why is a sentence on what decided d, for the one asking why the hooks are on
// or off.
func (d Decision) Why(getenv func(string) string) string {
	switch d.Source {
	case "env":
		return fmt.Sprintf("MEMORY_HOOKS=%s in the environment", strings.TrimSpace(getenv("MEMORY_HOOKS")))
	case "rule":
		return fmt.Sprintf("the rule %q in %s", d.Rule.String(), RulesFile)
	}
	return "no rule holds here, so the default: on"
}
