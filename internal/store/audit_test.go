package store

import "testing"

func TestAuditCountsCrossProjectFirstAndExposedButUnused(t *testing.T) {
	s := open(t)
	setClock(s, 1_800_000_000)
	other, asked := "/work/other", "/work/asked"
	write(t, s, Draft{Content: "发版只走 release 分支", Kind: KindPractice, Project: &other})
	if _, err := s.Search("发版 release", &asked, 5); err != nil {
		t.Fatal(err)
	}
	if err := s.LogCommand(CommandRun{Command: "search", Project: &asked, Query: "发版 release", OK: true, Matched: 1, Relevant: 1}); err != nil {
		t.Fatal(err)
	}
	report, err := s.Audit(30, &asked)
	if err != nil {
		t.Fatal(err)
	}
	if report.Searches != 1 || report.SearchHits != 1 || report.FirstWithMemory != 1 || report.CrossProjectFirst != 1 {
		t.Fatalf("search summary: %+v", report)
	}
	if len(report.TopUnused) != 1 || report.TopUnused[0].Returns != 1 {
		t.Fatalf("top unused: %+v", report.TopUnused)
	}
}

func TestAuditSeparatesNoStrongFromNoMatch(t *testing.T) {
	s := open(t)
	setClock(s, 1_800_000_000)
	write(t, s, Draft{Content: "发布前做一次外部验证", Kind: KindPractice})
	found, err := s.Find("指标体系 外部验证 EFA CFA", nil, "", 5)
	if err != nil || len(found.Hits) != 0 || found.Matched == 0 {
		t.Fatalf("fixture: %d %d %v", len(found.Hits), found.Matched, err)
	}
	s.touched = nil
	if err := s.LogCommand(CommandRun{Command: "search", OK: true, Matched: found.Matched, Relevant: found.Relevant, Outcome: "no_strong_match"}); err != nil {
		t.Fatal(err)
	}
	report, err := s.Audit(30, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.EmptySearches != 1 || report.NoStrongSearches != 1 {
		t.Fatalf("empty/no-strong: %+v", report)
	}
}

func TestAuditIgnoresTemporaryProjectsUnlessAsked(t *testing.T) {
	s := open(t)
	setClock(s, 1_800_000_000)
	project := "/tmp/e2e"
	if err := s.LogCommand(CommandRun{Command: "search", Project: &project, Query: "test", OK: true, Outcome: "found"}); err != nil {
		t.Fatal(err)
	}
	report, err := s.Audit(30, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Searches != 0 {
		t.Fatalf("temporary project included: %+v", report.Commands)
	}
	report, err = s.Audit(30, &project)
	if err != nil {
		t.Fatal(err)
	}
	if report.Searches != 1 {
		t.Fatalf("explicit temporary project excluded: %+v", report.Commands)
	}
}

// A confirm that says a memory is wrong is no use of it, and one of a memory
// that was never returned is not feedback on what was.
func TestAuditCountsOnlyUsesOfReturnedMemories(t *testing.T) {
	s := open(t)
	setClock(s, 1_800_000_000)
	wrong := write(t, s, Draft{Content: "发版只走 release 分支", Kind: KindPractice})
	unseen := write(t, s, Draft{Content: "周报先给组长过目再发全组", Kind: KindPreference})
	s.touched = nil
	if _, err := s.Search("发版 release", nil, 5); err != nil {
		t.Fatal(err)
	}
	if err := s.LogCommand(CommandRun{Command: "search", Query: "发版 release", OK: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm([]int64{wrong.ID}, OutcomeContradicted, "改了"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm([]int64{unseen.ID}, OutcomeUsed, ""); err != nil {
		t.Fatal(err)
	}
	report, err := s.Audit(30, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.DistinctReturned != 1 || report.DistinctConfirmed != 0 {
		t.Fatalf("feedback: %+v", report)
	}
	if len(report.Standing) != 1 || report.Standing[0].ID != wrong.ID || report.Standing[0].Note != "改了" {
		t.Fatalf("standing: %+v", report.Standing)
	}
}
