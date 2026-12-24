package cli

import (
	"strings"
	"testing"
)

// One rewrite can replace several memories, however the ids are written.
func TestAddSupersedesSeveral(t *testing.T) {
	for _, args := range [][]string{
		{"--supersedes", "1,2,3"},
		{"--supersedes", "#1，#2，#3"},
		{"--supersedes", "1", "2", "3"},
		{"--supersedes", "1", "--supersedes", "2,3"},
	} {
		r := newRun(t)
		r.add("访谈提纲由课题组长定稿后再发出", "--kind", "decision")
		r.add("问卷发放前要先和中层打招呼", "--kind", "decision")
		r.add("图表一律用灰度配色，打印出来也能分清", "--kind", "decision")
		code, out := r.memory("", append([]string{"add", "调研流程整体改按学院的新模板执行", "--source", "user"}, args...)...)
		if code != 0 || out != "Stored #4.\nIt replaces #1, #2, #3; searches no longer return them.\n" {
			t.Fatalf("%v: %d %q", args, code, out)
		}
		if _, out := r.memory("", "show", "2"); !strings.Contains(out, "superseded by #4") {
			t.Fatalf("%v: %q", args, out)
		}
		if _, out := r.memory("", "archive", "4"); strings.Count(out, "is current again") != 3 {
			t.Fatalf("%v: %q", args, out)
		}
	}
	// With the text after the flag, the commas say the list goes on.
	r := newRun(t)
	r.add("访谈提纲由组长定稿后发出", "--kind", "decision")
	r.add("问卷发放前先和中层打招呼", "--kind", "decision")
	code, out := r.memory("", "add", "--supersedes", "1,", "2", "调研流程整体改用新模板", "--source", "user")
	if code != 0 || !strings.Contains(out, "It replaces #1, #2;") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestAWriteWithoutASourceIsToldSo(t *testing.T) {
	r := newRun(t)
	_, out := r.memory("", "add", "发版只走 release 分支", "--kind", "rule")
	if !strings.HasPrefix(out, "Stored #1.\n") || !strings.Contains(out, "memory edit 1 --source") {
		t.Fatalf("%q", out)
	}
	_, out = r.memory("", "add", "周报先给组长过目再发全组", "--kind", "preference", "--json")
	if !strings.Contains(out, `"code":"noSource"`) {
		t.Fatalf("%q", out)
	}
	_, out = r.memory("", "add", "访谈稿由课题组自己转录", "--kind", "decision", "--source", "user")
	if out != "Stored #3.\n" {
		t.Fatalf("%q", out)
	}
}

// The header says when a memory was last checked, until it is found wrong; a
// contradiction shows however long ago it was, and an edit does not hide it.
func TestTheHeaderSaysCheckedOrContradicted(t *testing.T) {
	r := newRun(t)
	r.add("问卷回收的默认渠道是邮件，其余要单独申请", "--kind", "fact")
	r.memory("", "confirm", "1", "--outcome", "verified")
	if _, out := r.memory("", "show", "1"); !strings.Contains(out, " · checked 20") {
		t.Fatalf("%q", out)
	}
	r.memory("", "confirm", "1", "--outcome", "contradicted")
	r.age(200 * 86400)
	if _, out := r.memory("", "show", "1"); !strings.Contains(out, "contradicted 1x") || strings.Contains(out, "checked 20") || !strings.Contains(out, "contradicted since last verified: 1") {
		t.Fatalf("%q", out)
	}
	_, out := r.memory("", "edit", "1", "--content", "问卷回收的默认渠道是短信，其余要单独申请")
	if !strings.Contains(out, "contradicted 1x") || !strings.Contains(out, "memory confirm 1 --outcome verified") {
		t.Fatalf("%q", out)
	}
	r.memory("", "confirm", "1", "--outcome", "verified")
	if _, out := r.memory("", "show", "1"); strings.Contains(out, "contradicted 1x") || !strings.Contains(out, " · checked 20") {
		t.Fatalf("%q", out)
	}
}
