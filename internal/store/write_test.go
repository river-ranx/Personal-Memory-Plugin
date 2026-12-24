package store

import (
	"errors"
	"strings"
	"testing"
)

// A rewording says the new text and nothing else; what the memory was and the
// words it was found by carry over. A rule that came back as a fact, with no
// keywords, would be found by nothing it used to be found by.
func TestSupersedingKeepsWhatTheNewTextDoesNotSay(t *testing.T) {
	s := open(t)
	old := write(t, s, Draft{Content: "发版只走 release 分支，因为 main 不触发签名流水线", Kind: KindRule,
		Keywords: []string{"发版", "release", "notarize"}})
	fresh := write(t, s, Draft{Content: "发版只走 release 分支，main 已经配置了签名流水线", Supersedes: []int64{old.ID}})
	if fresh.Kind != KindRule || strings.Join(fresh.Keywords, ",") != "发版,release,notarize" {
		t.Fatalf("stored %+v", fresh)
	}
	if hits, _ := s.Search("notarize", nil, 5); len(hits) != 1 || hits[0].ID != fresh.ID {
		t.Fatalf("found by the old keyword: %v", ids(hits))
	}

	// New words are kept first, and existing handles remain searchable unless
	// the new text itself still contains them.
	third := write(t, s, Draft{Content: "发版改走 main 分支，签名由 CI 自动完成", Kind: KindDecision,
		Keywords: []string{"main"}, Supersedes: []int64{fresh.ID}})
	if third.Kind != KindDecision || strings.Join(third.Keywords, ",") != "main,发版,release,notarize" {
		t.Fatalf("stored %+v", third)
	}
	// Blank keywords say nothing either.
	fourth := write(t, s, Draft{Content: "发版改走 main 分支，签名由 CI 自动完成并通知", Keywords: []string{" ", ""}, Supersedes: []int64{third.ID}})
	if strings.Join(fourth.Keywords, ",") != "main,发版,release,notarize" || fourth.Kind != KindDecision {
		t.Fatalf("stored %+v", fourth)
	}
}

// What is replaced follows from the memory that replaced it: while that one is
// in use the old one is out of the way, and when it is deleted or archived the
// old one is current again — never lost to a pointer at nothing.
func TestWhatIsReplacedFollowsTheOneThatReplacedIt(t *testing.T) {
	s := open(t)
	old := write(t, s, Draft{Content: "迁移前先备份再执行，备份放在 backup 桶", Kind: KindRule})
	fresh := write(t, s, Draft{Content: "迁移前先备份再执行，备份放在 backup 桶并保留七天", Supersedes: []int64{old.ID}})
	only := func(want int64, when string) {
		t.Helper()
		hits, err := s.Search("迁移 备份", nil, 5)
		if err != nil || len(hits) != 1 || hits[0].ID != want {
			t.Fatalf("%s: %v (want #%d) %v", when, ids(hits), want, err)
		}
	}
	only(fresh.ID, "replaced")
	if got, _ := s.Entry(old.ID); got.SupersededBy == nil || *got.SupersededBy != fresh.ID {
		t.Fatalf("the replaced one says so: %+v", got.Record)
	}

	if err := s.SetArchived(fresh.ID, true); err != nil {
		t.Fatal(err)
	}
	only(old.ID, "the newer one archived")
	if got, _ := s.Entry(old.ID); got.SupersededBy != nil {
		t.Fatal("the old one still says it is replaced by an archived memory")
	}
	if err := s.SetArchived(fresh.ID, false); err != nil {
		t.Fatal(err)
	}
	only(fresh.ID, "the newer one restored")

	if err := s.Delete(fresh.ID); err != nil {
		t.Fatal(err)
	}
	only(old.ID, "the newer one deleted")
	got, err := s.Entry(old.ID)
	if err != nil || got.SupersededBy != nil {
		t.Fatalf("after the delete: %+v %v", got.Record, err)
	}
	// It is current, so it can be replaced again, and is not a repeat's blocker.
	again := write(t, s, Draft{Content: "迁移前先备份再执行，备份放在 backup 桶并保留三十天", Supersedes: []int64{old.ID}})
	only(again.ID, "replaced again")
}

// Reporting a memory is counted once a day for each outcome: a memory cannot
// rank itself up, or be made verified, by being confirmed over and over in one
// sitting.
func TestAMemoryIsReportedOncePerDayPerOutcome(t *testing.T) {
	s := open(t)
	r := write(t, s, Draft{Content: "staging 的数据库账号只读，写入要走变更工单", Kind: KindRule})
	var repeated int
	for range 20 {
		done, err := s.Confirm([]int64{r.ID}, OutcomeUsed, "")
		if err != nil {
			t.Fatal(err)
		}
		repeated += len(done.Repeated)
	}
	if repeated != 19 {
		t.Fatalf("%d repeats of 20", repeated)
	}
	for range 3 {
		if _, err := s.Confirm([]int64{r.ID}, OutcomeVerified, ""); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.Entry(r.ID)
	if got.Uses != 2 || got.Verified != 1 || got.Confidence != ConfidenceObserved {
		t.Fatalf("uses %d, verified %d, %s: a day's confirmations count once each", got.Uses, got.Verified, got.Confidence)
	}
	// The same id twice in one call is a repeat too; an unknown one is missing.
	done, _ := s.Confirm([]int64{r.ID, r.ID, 999}, OutcomeContradicted, "改了")
	if len(done.Repeated) != 1 || len(done.Missing) != 1 || done.Missing[0] != 999 {
		t.Fatalf("%+v", done)
	}
	// The next day counts again.
	setClock(s, 1_800_000_000+86400+1)
	if done, _ := s.Confirm([]int64{r.ID}, OutcomeUsed, ""); len(done.Repeated) != 0 {
		t.Fatalf("a new day: %+v", done)
	}
}

// A kind is understood however it is capitalised; keywords are a few words,
// once each.
func TestKindAndKeywordsAreTidied(t *testing.T) {
	s := open(t)
	r := write(t, s, Draft{Content: "提交信息用中文，前缀照 git log 的写法", Kind: " Rule "})
	if r.Kind != KindRule {
		t.Fatalf("stored kind %q", r.Kind)
	}
	var words []string
	for i := range 25 {
		words = append(words, "word"+strings.Repeat("x", i%3)+string(rune('a'+i)))
	}
	r = write(t, s, Draft{Content: "staging 的数据库只读，写入要走变更工单", Keywords: append(words, "WORDA", "worda")})
	if len(r.Keywords) != KeywordLimit {
		t.Fatalf("%d keywords", len(r.Keywords))
	}
	if got := cleanKeywords([]string{"CI", "ci", "Ci cd", "cd"}); strings.Join(got, ",") != "CI,cd" {
		t.Fatalf("keywords %q", got)
	}
}

// An update corrects a memory where it stands: the same id, the same history,
// the same age, the same project — a rewrite from another directory would
// otherwise move it there — and the index follows the new words.
func TestUpdateCorrectsAMemoryInPlace(t *testing.T) {
	s := open(t)
	other := "/work/other"
	r := write(t, s, Draft{Content: "城镇化率用常住口径，因为户籍口径不可比", Kind: KindFact, Keywords: []string{"urbanization"}, Project: &other})
	if _, err := s.Confirm([]int64{r.ID}, OutcomeUsed, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Entry(r.ID)

	kind := KindDecision
	m, err := s.Update(r.ID, Edit{Kind: kind, Keywords: []string{"统计口径"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != r.ID || m.Kind != KindDecision || m.CreatedAt != r.CreatedAt {
		t.Fatalf("edit changed more than the kind: %+v", m)
	}
	if m.Project == nil || *m.Project != other {
		t.Fatalf("the project became %v", m.Project)
	}
	if strings.Join(m.Keywords, ",") != "统计口径" {
		t.Fatalf("keywords %q", m.Keywords)
	}
	after, _ := s.Entry(r.ID)
	if after.Uses != got.Uses {
		t.Fatalf("the history was lost: %d uses became %d", got.Uses, after.Uses)
	}
	// The new keyword finds it; the old one no longer does.
	if hits, _ := s.Search("统计口径", nil, 5); len(hits) != 1 || hits[0].ID != r.ID {
		t.Fatalf("new keyword: %d hits", len(hits))
	}
	if hits, _ := s.Search("urbanization", nil, 5); len(hits) != 0 {
		t.Fatalf("old keyword still returns it: %d hits", len(hits))
	}
}

// A short memory can have its kind put right; only new text is held to the
// rules a new memory meets.
func TestUpdateHoldsOnlyNewTextToTheGate(t *testing.T) {
	s := open(t)
	r := write(t, s, Draft{Content: "提交信息用中文", Kind: KindFact})
	if _, err := s.Update(r.ID, Edit{Kind: KindRule}); err != nil {
		t.Fatalf("a short memory's kind: %v", err)
	}
	short := "好"
	if _, err := s.Update(r.ID, Edit{Content: &short}); !errors.Is(err, ErrRefused) {
		t.Fatalf("new text too short: %v", err)
	}
	bad := "unknown"
	if _, err := s.Update(r.ID, Edit{Kind: bad}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown kind: %v", err)
	}
	if _, err := s.Update(999, Edit{Kind: KindRule}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an id nobody has: %v", err)
	}
	// The text of one memory is not a repeat of itself.
	if _, err := s.Update(r.ID, Edit{Content: ptr("提交信息用中文")}); err != nil {
		t.Fatalf("rewriting the same text: %v", err)
	}
}

func ptr(s string) *string { return &s }

// A global memory has no project, even when it replaces one that had a project
// (which a rewrite otherwise keeps), and an edit can drop a project too.
func TestAGlobalMemoryHasNoProject(t *testing.T) {
	s := open(t)
	home := "/work/stats"
	old := write(t, s, Draft{Content: "本机 git 凭证走 gh，默认账号没有推送权限", Kind: KindPractice, Project: &home})

	kept := write(t, s, Draft{Content: "本机 git 凭证走 gh，默认账号对组织仓库没有推送权限，先切账号", Supersedes: []int64{old.ID}})
	if kept.Project == nil || *kept.Project != home {
		t.Fatalf("a rewrite should keep the project: %v", kept.Project)
	}
	global := write(t, s, Draft{Content: "本机 git 凭证走 gh，默认账号对组织仓库没有推送权限，要先 gh auth switch", Supersedes: []int64{kept.ID}, Global: true})
	if global.Project != nil {
		t.Fatalf("--global kept a project: %v", *global.Project)
	}
	fresh := write(t, s, Draft{Content: "终端里 rm -f 会被沙箱拒绝，改用别的办法", Kind: KindPractice, Project: &home, Global: true})
	if fresh.Project != nil {
		t.Fatalf("Global with a project still stored it: %v", *fresh.Project)
	}

	scoped := write(t, s, Draft{Content: "发版只走 release 分支，因为 main 不触发签名流水线", Kind: KindRule, Project: &home})
	edited, err := s.Update(scoped.ID, Edit{Global: true})
	if err != nil || edited.Project != nil {
		t.Fatalf("edit --global: %v %v", edited.Project, err)
	}
	if again, err := s.Update(edited.ID, Edit{Kind: KindDecision}); err != nil || again.Project != nil {
		t.Fatalf("a later edit brought the project back: %v %v", again.Project, err)
	}
}

// Editing something else leaves the project as it was.
func TestAnEditWithoutGlobalKeepsTheProject(t *testing.T) {
	s := open(t)
	home := "/work/stats"
	r := write(t, s, Draft{Content: "发版只走 release 分支，因为 main 不触发签名流水线", Kind: KindRule, Project: &home})
	edited, err := s.Update(r.ID, Edit{Kind: KindDecision})
	if err != nil || edited.Project == nil || *edited.Project != home {
		t.Fatalf("%v %v", edited.Project, err)
	}
}

// A project-filtered list keeps the global memories: they apply there too.
func TestAListOfAProjectKeepsTheGlobalMemories(t *testing.T) {
	s := open(t)
	alpha, beta := "/work/alpha", "/work/beta"
	write(t, s, Draft{Content: "报销需附发票原件", Kind: KindRule, Project: &alpha})
	write(t, s, Draft{Content: "报销需附行程截图", Kind: KindRule, Project: &beta})
	write(t, s, Draft{Content: "报销一律走 OA 系统提交", Kind: KindRule, Global: true})
	hits, err := s.List(ListQuery{Project: beta})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hits {
		got = append(got, h.Content)
	}
	if len(got) != 2 || strings.Contains(strings.Join(got, "|"), "发票原件") {
		t.Fatalf("%q", got)
	}
}
