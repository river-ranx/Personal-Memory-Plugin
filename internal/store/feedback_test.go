package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

const day = 86400

// A contradiction is not forgotten with time: it stands until the memory is
// checked again, which may be the same day.
func TestAContradictionStandsUntilTheMemoryIsCheckedAgain(t *testing.T) {
	s := open(t)
	at := uint64(1_800_000_000)
	setClock(s, at)
	m := write(t, s, Draft{Content: "问卷回收的默认渠道是邮件，其余要单独申请", Kind: KindFact})
	confirm := func(outcome Outcome) Confirmation {
		t.Helper()
		done, err := s.Confirm([]int64{m.ID}, outcome, "")
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	standing := func() int {
		t.Helper()
		h, err := s.Entry(m.ID)
		if err != nil {
			t.Fatal(err)
		}
		return h.Contradicted
	}
	confirm(OutcomeVerified)
	confirm(OutcomeContradicted)
	setClock(s, at+200*day)
	if n := standing(); n != 1 {
		t.Fatalf("200 days later: %d", n)
	}
	// Checked, found wrong and checked again, all in one day: each answers the
	// one before, so none is a repeat.
	if done := confirm(OutcomeVerified); len(done.Repeated) != 0 || standing() != 0 {
		t.Fatalf("verified: %+v %d", done, standing())
	}
	if done := confirm(OutcomeContradicted); len(done.Repeated) != 0 || standing() != 1 {
		t.Fatalf("contradicted again: %+v %d", done, standing())
	}
	if done := confirm(OutcomeVerified); len(done.Repeated) != 0 || standing() != 0 {
		t.Fatalf("put right again: %+v %d", done, standing())
	}
	if done := confirm(OutcomeVerified); len(done.Repeated) != 1 {
		t.Fatalf("a plain repeat: %+v", done)
	}
	h, _ := s.Entry(m.ID)
	if h.LastVerified == nil || *h.LastVerified != at+200*day {
		t.Fatalf("last verified %v", h.LastVerified)
	}
}

func TestOneMemoryCanReplaceSeveral(t *testing.T) {
	s := open(t)
	a := write(t, s, Draft{Content: "访谈提纲由课题组长定稿后再发出", Kind: KindDecision, Keywords: []string{"interview"}})
	b := write(t, s, Draft{Content: "问卷发放前要先和中层打招呼", Kind: KindDecision, Keywords: []string{"survey"}})
	c := write(t, s, Draft{Content: "图表一律用灰度配色，打印出来也能分清", Kind: KindDecision})
	next := write(t, s, Draft{Content: "调研流程整体改按学院的新模板执行", Supersedes: []int64{a.ID, b.ID, c.ID, a.ID}})

	if next.Kind != KindDecision || !slices.Contains(next.Keywords, "interview") || !slices.Contains(next.Keywords, "survey") {
		t.Fatalf("inherited %s %v", next.Kind, next.Keywords)
	}
	replaces, err := s.Replaces(next.ID)
	if err != nil || !slices.Equal(replaces, []int64{a.ID, b.ID, c.ID}) {
		t.Fatalf("replaces %v %v", replaces, err)
	}
	for _, old := range []int64{a.ID, b.ID, c.ID} {
		h, err := s.Entry(old)
		if err != nil || h.SupersededBy == nil || *h.SupersededBy != next.ID {
			t.Fatalf("%d: %+v %v", old, h.SupersededBy, err)
		}
	}
	hits, err := s.Search("定稿 打招呼 灰度", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if h.ID != next.ID {
			t.Fatalf("a replaced one is returned: %v", ids(hits))
		}
	}
	// One already replaced is refused, and nothing is written.
	before := countRows(t, s, "SELECT COUNT(*) FROM memories")
	other := write(t, s, Draft{Content: "参考文献按著者出版年排列"})
	if _, err := s.Write(Draft{Content: "又一次合并改写", Supersedes: []int64{other.ID, b.ID}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("%v", err)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM memories"); n != before+1 {
		t.Fatalf("%d rows", n)
	}

	// Archived or deleted, the newer one gives all of them back.
	if err := s.SetArchived(next.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, old := range []int64{a.ID, b.ID, c.ID} {
		if cur, _ := s.IsCurrent(old); !cur {
			t.Fatalf("%d is not current again", old)
		}
	}
	if err := s.Delete(next.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM also_supersedes"); n != 0 {
		t.Fatalf("%d links left behind", n)
	}
}

// Past the limit only a match worth opening is counted and named; what is
// returned does not depend on that.
func TestPastTheLimitOnlyStrongMatchesAreCounted(t *testing.T) {
	s := open(t)
	// Enough of a corpus for bm25 to tell words apart.
	for i := range 40 {
		write(t, s, Draft{Content: fmt.Sprintf("alpha%d beta%d gamma%d delta%d epsilon%d", i, i, i, i, i)})
	}
	strong := []string{"签名证书过期会让公证流水线失败", "公证流水线依赖签名证书和专用密码"}
	for _, c := range strong {
		write(t, s, Draft{Content: c})
	}
	// Each shares one word of the query, in a long text about something else.
	for i := range 3 {
		write(t, s, Draft{Content: fmt.Sprintf("kappa%d lambda%d mu%d nu%d xi%d omicron%d rho%d sigma%d tau%d upsilon%d phi%d chi%d 顺带提到流水线", i, i, i, i, i, i, i, i, i, i, i, i)})
	}
	const query = "签名证书 公证流水线"
	find := func(limit int) Found {
		t.Helper()
		found, err := s.Find(query, nil, "", limit)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	// Within the limit the weaker ones are returned as before.
	if found := find(10); len(found.Hits) != 5 || found.Relevant != 5 {
		t.Fatalf("limit 10: %v, relevant %d", ids(found.Hits), found.Relevant)
	}
	if found := find(2); len(found.Hits) != 2 || found.Relevant != 2 || len(found.Left) != 0 {
		t.Fatalf("limit 2: %v, relevant %d, left %v", ids(found.Hits), found.Relevant, ids(found.Left))
	}
	if found := find(1); len(found.Hits) != 1 || found.Relevant != 2 || len(found.Left) != 1 {
		t.Fatalf("limit 1: %v, relevant %d, left %v", ids(found.Hits), found.Relevant, ids(found.Left))
	}
}

// A database from before one memory could replace several gets the table, the
// view and the log's column when it is opened.
func TestAVersion6DatabaseIsUpgraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a := write(t, s, Draft{Content: "访谈稿外包给供应商转录", Kind: KindDecision})
	b := write(t, s, Draft{Content: "访谈稿统一由课题组自己转录，不再外包", Supersedes: []int64{a.ID}})
	for _, stmt := range []string{
		`DROP VIEW replacements`, `DROP TABLE also_supersedes`,
		`ALTER TABLE command_log DROP COLUMN left_ids`, `PRAGMA user_version = 6`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Replaces(b.ID); err != nil || !slices.Equal(got, []int64{a.ID}) {
		t.Fatalf("%v %v", got, err)
	}
	if err := s.LogCommand(CommandRun{Command: "search", OK: true, Left: []int64{a.ID, b.ID}}); err != nil {
		t.Fatal(err)
	}
	var left string
	if err := s.db.QueryRow(`SELECT left_ids FROM command_log ORDER BY id DESC LIMIT 1`).Scan(&left); err != nil || left != fmt.Sprintf("[%d,%d]", a.ID, b.ID) {
		t.Fatalf("%q %v", left, err)
	}
}
