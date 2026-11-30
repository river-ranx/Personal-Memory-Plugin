package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"memory/internal/hooks"
)

// switchHooks is `memory hooks on|off|status [DIR | --all]`: whether the hooks
// speak, for a directory and below or for everywhere. It is for a person; what
// the rules mean is in the hooks package (switch.go).
func switchHooks(args []string, env Env) error {
	const usage = "usage: memory hooks on|off [DIR | --all]   or   memory hooks status [DIR]"
	if len(args) == 0 || !(args[0] == "on" || args[0] == "off" || args[0] == "status") {
		return errors.New(usage)
	}
	action := args[0]
	all, dirs := false, []string{}
	for _, a := range args[1:] {
		switch {
		case a == "--all" && action != "status":
			all = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("%s does not take %s\n%s", action, a, usage)
		default:
			dirs = append(dirs, a)
		}
	}
	if len(dirs) > 1 || (all && len(dirs) > 0) {
		return errors.New(usage)
	}
	dir := "/"
	if !all {
		given := env.Cwd
		if len(dirs) == 1 {
			given = dirs[0]
			if !filepath.IsAbs(given) {
				given = filepath.Join(env.Cwd, given)
			}
		}
		if !filepath.IsAbs(given) {
			return fmt.Errorf("cannot tell which directory is meant: give one, or --all\n%s", usage)
		}
		dir = filepath.Clean(given)
	}
	path, err := hooks.RulesPath(env.Getenv)
	if err != nil {
		return err
	}
	if action == "status" {
		return hooksStatus(dir, path, env)
	}

	on := action == "on"
	rules := hooks.With(hooks.ReadRules(path), dir, on)
	if err := hooks.WriteRules(path, rules); err != nil {
		return fmt.Errorf("could not save the hooks' rules in %s: %w", path, err)
	}
	where := dir + " and everything below it"
	if all {
		where = "everywhere"
	}
	state := map[bool]string{true: "on", false: "off"}[on]
	fmt.Fprintf(env.Stdout, "Hooks are %s for %s.\n", state, where)
	if d := hooks.DecideFrom(rules, dir); d.Off == on {
		// Only a rule from further up can say otherwise, and With never leaves one
		// that does; this is the guard against a change there.
		fmt.Fprintf(env.Stdout, "But %s decides here.\n", d.Why(env.Getenv))
	}
	if v := strings.TrimSpace(env.Getenv("MEMORY_HOOKS")); v != "" {
		fmt.Fprintf(env.Stdout, "Note: MEMORY_HOOKS=%s in this environment outranks the rules, for whatever is started from it.\n", v)
	}
	return nil
}

// hooksStatus says whether the hooks speak at dir, why, and what the rules are:
// a rule forgotten is how a memory goes quiet for no reason anyone remembers.
func hooksStatus(dir, path string, env Env) error {
	d := hooks.Decide(dir, env.Getenv)
	state := map[bool]string{true: "off", false: "on"}[d.Off]
	fmt.Fprintf(env.Stdout, "Hooks are %s at %s: %s.\n", state, dir, d.Why(env.Getenv))
	rules := hooks.ReadRules(path)
	if len(rules) == 0 {
		fmt.Fprintf(env.Stdout, "Rules: none (%s).\n", path)
	} else {
		changed := ""
		if info, err := os.Stat(path); err == nil {
			changed = ", changed " + ago(uint64(max(info.ModTime().Unix(), 0)), time.Now())
		}
		fmt.Fprintf(env.Stdout, "Rules in %s%s:\n", path, changed)
		for _, r := range rules {
			fmt.Fprintf(env.Stdout, "  %s\n", r)
		}
	}
	if v := strings.TrimSpace(env.Getenv("MEMORY_REVIEW")); v != "" {
		fmt.Fprintf(env.Stdout, "MEMORY_REVIEW=%s in this environment: it switches off the review of each turn, and nothing else.\n", v)
	}
	return nil
}
