package store

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func TestLiteralIdentifierRanksTheExactMemoryFirst(t *testing.T) {
	s := open(t)
	near := write(t, s, Draft{Content: "AI_API_KEY 只从环境变量读取", Kind: KindFact,
		Keywords: []string{"AI_API_KEY", "environment"}})
	exact := write(t, s, Draft{Content: "GATE_API_KEY 放在 ~/.zshrc 里", Kind: KindFact,
		Keywords: []string{"GATE_API_KEY", "environment"}})

	hits, err := s.Search("GATE_API_KEY", nil, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0].ID != exact.ID {
		t.Fatalf("literal match first: %v, want #%d before #%d", ids(hits), exact.ID, near.ID)
	}
	if !slices.ContainsFunc(hits, func(h Hit) bool { return h.ID == near.ID }) {
		t.Log("the nearby API key memory need not be returned once the exact memory is found")
	}
}

func TestLongQueryNeedsTwoConcepts(t *testing.T) {
	s := open(t)
	stray := write(t, s, Draft{Content: "发布前做一次外部验证", Kind: KindPractice})
	answer := write(t, s, Draft{Content: "指标体系 外部验证 EFA CFA 的结果分别放在哪里", Kind: KindFact})

	found, err := s.Find("指标体系 外部验证 EFA CFA", nil, "", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Hits) != 1 || found.Hits[0].ID != answer.ID {
		t.Fatalf("long query returned %v, want only #%d, not #%d", ids(found.Hits), answer.ID, stray.ID)
	}
	if found.Relevant != 1 {
		t.Fatalf("relevant = %d, want one strong result", found.Relevant)
	}
}

func TestSameProjectRanksBeforeAPopularOtherProject(t *testing.T) {
	s := open(t)
	other, asked := "/work/other", "/work/asked"
	popular := write(t, s, Draft{Content: "memory 插件发版只走 release 分支", Kind: KindPractice, Project: &other})
	confirmDays(t, s, popular.ID, &other)
	setClock(s, 1_800_000_000)
	local := write(t, s, Draft{Content: "本项目发版先打 zip 再上传 release", Kind: KindPractice, Project: &asked})

	hits, err := s.Search("发版 release", &asked, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) < 2 || hits[0].ID != local.ID || hits[1].ID != popular.ID {
		t.Fatalf("project tier: %v, want local #%d before popular other #%d", ids(hits), local.ID, popular.ID)
	}
}

func TestSupersedeKeepsAnExactIdentifierKeyword(t *testing.T) {
	s := open(t)
	old := write(t, s, Draft{Content: "gate provider 读 GATE_API_KEY", Kind: KindFact,
		Keywords: []string{"GATE_API_KEY", "provider"}})
	fresh := write(t, s, Draft{Content: "gate provider 改用 bearer token", Keywords: []string{"provider", "token"},
		Supersedes: []int64{old.ID}})
	if !slices.Contains(fresh.Keywords, "GATE_API_KEY") {
		t.Fatalf("identifier keyword was lost: %v", fresh.Keywords)
	}
	hits, err := s.Search("GATE_API_KEY", nil, 5)
	if err != nil || len(hits) == 0 || hits[0].ID != fresh.ID {
		t.Fatalf("fresh memory by old literal: %v %v", ids(hits), err)
	}
}

func BenchmarkSearchCorpus1000(b *testing.B) {
	benchmarkSearchCorpus(b, 1000)
}

func BenchmarkSearchCorpus10000(b *testing.B) {
	benchmarkSearchCorpus(b, 10000)
}

func benchmarkSearchCorpus(b *testing.B, count int) {
	s, err := Open(filepath.Join(b.TempDir(), "memory.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	project := "/work/benchmark"
	for i := range count {
		content := fmt.Sprintf("id%da id%db id%dc id%dd id%de id%df id%dg id%dh deployment release", i, i+1, i+2, i+3, i+4, i+5, i+6, i+7)
		if _, err := s.Write(Draft{Content: content, Kind: KindPractice, Project: &project, Keywords: []string{fmt.Sprintf("item-%d", i)}}); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for range b.N {
		if _, err := s.Search("deployment release %d", &project, 5); err != nil {
			b.Fatal(err)
		}
	}
}
