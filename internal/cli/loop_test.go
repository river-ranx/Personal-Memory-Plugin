package cli

import (
	"strings"
	"testing"
)

// A contradiction says what to do next, and what it found travels with the
// memory until the memory is verified or leaves the searches.
func TestAContradictionSaysWhatWasFoundAndHowToFinish(t *testing.T) {
	r := newRun(t)
	r.add("问卷回收的默认渠道是邮件，其余要单独申请", "--kind", "fact")
	code, out := r.memory("", "confirm", "1", "--outcome", "contradicted", "--note", "2026 年起改用短信，\n见新办法")
	for _, want := range []string{"Recorded.\n#1 is still returned by searches",
		"memory edit <its id> --supersedes 1\n", `memory add "<what is true>" --supersedes 1`, "memory archive 1\n"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("lacks %q: %d %q", want, code, out)
		}
	}
	for _, args := range [][]string{{"show", "1"}, {"search", "问卷回收"}, {"list"}} {
		if _, out := r.memory("", args...); !strings.Contains(out, "↳ reported wrong 20") || !strings.Contains(out, ": 2026 年起改用短信， 见新办法\n") {
			t.Fatalf("%v: %q", args, out)
		}
	}
	if _, out := r.memory("", "show", "1", "--json"); !strings.Contains(out, `"contradictedNote":"2026 年起改用短信`) {
		t.Fatalf("%q", out)
	}
	_, out = r.memory("", "audit")
	if !strings.Contains(out, "standing contradictions: 1,") || !strings.Contains(out, "↳ 2026 年起改用短信") {
		t.Fatalf("%q", out)
	}
	r.memory("", "confirm", "1", "--outcome", "verified")
	if _, out := r.memory("", "show", "1"); strings.Contains(out, "reported wrong") {
		t.Fatalf("a verified memory still carries the note: %q", out)
	}
	if _, out := r.memory("", "audit"); !strings.Contains(out, "standing contradictions: none") {
		t.Fatalf("%q", out)
	}
	// Nothing is left to finish for one already out of the searches.
	r.memory("", "archive", "1")
	r.backdate(2)
	if _, out := r.memory("", "confirm", "1", "--outcome", "contradicted"); out != "Recorded.\n" {
		t.Fatalf("%q", out)
	}
}

// What is true was stored on its own: edit links it to what it replaces.
func TestEditSupersedesLinksExistingMemories(t *testing.T) {
	r := newRun(t)
	r.add("平板界面照两栏版式做", "--kind", "decision", "--keywords", "ipad-v1")
	r.add("平板侧栏固定为三百像素宽", "--kind", "decision")
	r.add("平板界面改按单一空间版式做", "--kind", "decision")
	r.memory("", "confirm", "1", "--outcome", "contradicted", "--note", "见 #3")

	code, out := r.memory("", "edit", "3", "--supersedes", "1", "2")
	if code != 0 || !strings.HasPrefix(out, "Updated #3.\nIt replaces #1, #2; searches no longer return them.\nKept searchable from #1, #2: ipad-v1.\n") {
		t.Fatalf("%d %q", code, out)
	}
	if _, out := r.memory("", "search", "ipad-v1"); !strings.Contains(out, "#3 ") || strings.Contains(out, "#1 ") {
		t.Fatalf("the old keyword should find the new memory only: %q", out)
	}
	if _, out := r.memory("", "show", "2"); !strings.Contains(out, "superseded by #3") {
		t.Fatalf("%q", out)
	}
	if _, out := r.memory("", "audit"); !strings.Contains(out, "standing contradictions: none") {
		t.Fatalf("%q", out)
	}
	// Saying it again changes nothing.
	if code, out := r.memory("", "edit", "3", "--supersedes", "1"); code != 0 {
		t.Fatalf("%d %q", code, out)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"3", "--supersedes", "3"}, "cannot replace itself"},
		{[]string{"1", "--supersedes", "3"}, "was replaced by #3"},
		{[]string{"3", "--supersedes", "99"}, "no such memory"},
	} {
		if code, out := r.memory("", append([]string{"edit"}, c.args...)...); code != 1 || !strings.Contains(out, c.want) {
			t.Fatalf("%v: %d %q", c.args, code, out)
		}
	}
	// Deleting or archiving the newer one brings the old ones back.
	if _, out := r.memory("", "archive", "3"); strings.Count(out, "is current again") != 2 {
		t.Fatalf("%q", out)
	}
}

// A chain through an archived memory must not close into a ring, in which
// restoring it would hide every one of them.
func TestEditSupersedesRefusesARing(t *testing.T) {
	r := newRun(t)
	r.add("访谈提纲由组长定稿后发出", "--kind", "decision")
	r.add("问卷发放前先和中层打招呼", "--kind", "decision", "--supersedes", "1")
	r.add("图表一律用灰度配色打印", "--supersedes", "2")
	r.memory("", "archive", "2")
	code, out := r.memory("", "edit", "1", "--supersedes", "3")
	if code != 1 || !strings.Contains(out, "#3 already replaces #1") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestShowTakesSeveralIDs(t *testing.T) {
	r := newRun(t)
	r.add("访谈提纲由组长定稿后发出", "--kind", "decision")
	r.add("问卷发放前先和中层打招呼", "--kind", "decision")
	for _, args := range [][]string{{"1", "2"}, {"#1,#2"}, {"1", "2", "1"}} {
		code, out := r.memory("", append([]string{"show"}, args...)...)
		if code != 0 || strings.Count(out, "keywords: ") != 2 || !strings.Contains(out, "\n\n#2 ") {
			t.Fatalf("%v: %d %q", args, code, out)
		}
	}
	code, out := r.memory("", "show", "1", "99")
	if code != 0 || !strings.Contains(out, "#1 · ") || !strings.Contains(out, "No memory has these ids: #99.") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out := r.memory("", "show", "98", "99"); code != 1 || !strings.Contains(out, "no such memory: #98, #99") {
		t.Fatalf("%d %q", code, out)
	}
	if _, out := r.memory("", "show", "1", "2", "--json"); !strings.Contains(out, `"memories":[`) || !strings.Contains(out, `"missing":[]`) {
		t.Fatalf("%q", out)
	}
	if _, out := r.memory("", "show", "1", "--json"); !strings.Contains(out, `"memory":{`) {
		t.Fatalf("one id answers as it did: %q", out)
	}
}
