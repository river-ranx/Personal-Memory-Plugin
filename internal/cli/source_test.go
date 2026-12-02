package cli

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"memory/internal/store"
	"memory/internal/update"
)

// A memory can say where it came from. An inference is marked in the header,
// since a later session should not take it for what the person said; the
// person's own word and an outside source are not unusual, and the header says
// nothing of them. JSON always carries the source, and leaves it out only where
// it was never said.
func TestTheSourceShowsOnlyWhereItIsAnInference(t *testing.T) {
	r := newRun(t)
	r.add("周报先给组长过目再发全组", "--kind", "preference", "--source", "user")
	r.add("回归大概率是缓存没清，还没验证", "--kind", "fact", "--source", "INFERRED")
	r.add("接口文档写明限流是每分钟六十次", "--kind", "fact", "--source", "external")
	r.add("提交信息用中文，前缀照 git log 的写法", "--kind", "rule")

	header := func(id string) string {
		_, out := r.memory("", "show", id)
		return strings.SplitN(out, "\n", 2)[0]
	}
	if h := header("2"); !strings.Contains(h, " · inferred") {
		t.Fatalf("an inference is not marked: %q", h)
	}
	for _, id := range []string{"1", "3", "4"} {
		if h := header(id); strings.Contains(h, "inferred") || strings.Contains(h, "user") || strings.Contains(h, "external") {
			t.Fatalf("#%s: the header names a source that is not unusual: %q", id, h)
		}
	}

	want := map[int64]string{1: "user", 2: "inferred", 3: "external", 4: ""}
	_, out := r.memory("", "list", "--json")
	var got struct {
		Memories []struct {
			ID     int64
			Source *string
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Memories) != 4 {
		t.Fatalf("%q %v", out, err)
	}
	for _, m := range got.Memories {
		switch w := want[m.ID]; {
		case w == "" && m.Source != nil:
			t.Fatalf("#%d: a source that was never said is shown as %q", m.ID, *m.Source)
		case w != "" && (m.Source == nil || *m.Source != w):
			t.Fatalf("#%d: source %v, want %q", m.ID, m.Source, w)
		}
	}
}

// A mistyped source is a misuse answered with the three there are: stored as it
// was typed, it would be a source no one can tell apart from none. Editing the
// source alone is an edit, and corrects it in place.
func TestTheSourceIsCheckedAndCanBeCorrected(t *testing.T) {
	r := newRun(t)
	code, out := r.memory("", "add", "回归大概率是缓存没清，还没验证", "--kind", "fact", "--source", "guess")
	if code != 1 || !strings.Contains(out, "--source must be one of user, inferred, external") || !strings.Contains(out, "usage: memory add") {
		t.Fatalf("an unknown source: %d %q", code, out)
	}
	if code, out := r.memory("", "search", "缓存没清"); code != 0 || !strings.Contains(out, "No memories match") {
		t.Fatalf("a refused add stored something: %d %q", code, out)
	}
	r.add("回归大概率是缓存没清，还没验证", "--source", "inferred")
	if code, out := r.memory("", "edit", "1", "--source", "bad"); code != 1 || !strings.Contains(out, "--source must be one of") {
		t.Fatalf("edit with an unknown source: %d %q", code, out)
	}
	if code, out := r.memory("", "edit", "1", "--source", "user"); code != 0 || !strings.Contains(out, "Updated #1.") || strings.Contains(out, "inferred") {
		t.Fatalf("edit of the source alone: %d %q", code, out)
	}
	if code, out := r.memory("", "edit", "1"); code != 1 || !strings.Contains(out, "--source") {
		t.Fatalf("edit with nothing to change should name --source: %d %q", code, out)
	}
	// A rewrite does not inherit it.
	r.add("回归确认是缓存没清，清掉后恢复", "--supersedes", "1")
	_, out = r.memory("", "show", "2", "--json")
	if strings.Contains(out, `"source"`) {
		t.Fatalf("a rewrite inherited the source: %s", out)
	}
}

// oldDatabase turns the database of the run into what version 3 left: no source
// column, and the version number it was at.
func (r run) oldDatabase() {
	r.t.Helper()
	db, err := sql.Open("sqlite", r.home+"/memory.db")
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{`ALTER TABLE memories DROP COLUMN source`, `PRAGMA user_version = 3`} {
		if _, err := db.Exec(stmt); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r run) schemaVersion() int {
	r.t.Helper()
	db, err := sql.Open("sqlite", r.home+"/memory.db")
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("PRAGMA user_version").Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// The first command after an upgrade finds the old database and upgrades it,
// whichever command it is — even one that only reads — and answers as usual.
func TestTheFirstCommandUpgradesAnOldDatabase(t *testing.T) {
	for _, args := range [][]string{{"search", "release"}, {"list"}, {"show", "1"}, {"add", "回归确认是缓存没清，清掉后恢复", "--kind", "fact"}} {
		r := newRun(t)
		r.add("发版只走 release 分支，因为 main 不触发签名流水线", "--kind", "rule")
		r.oldDatabase()
		if r.schemaVersion() != 3 {
			t.Fatal("the fixture is not an old database")
		}
		code, out := r.memory("", args...)
		if code != 0 || strings.Contains(out, "unavailable") || strings.Contains(out, "no such column") {
			t.Fatalf("%v on an old database: %d %q", args, code, out)
		}
		if n := r.schemaVersion(); n != store.SchemaVersion() {
			t.Fatalf("%v: the database is at version %d after the first command", args, n)
		}
		if _, out := r.memory("", "show", "1"); !strings.Contains(out, "发版只走 release 分支") {
			t.Fatalf("%v: the old memory was lost: %q", args, out)
		}
	}
}

// memory migrate says what it did, and does nothing the second time.
func TestMigrateSaysWhatItDid(t *testing.T) {
	r := newRun(t)
	version := store.SchemaVersion()
	code, out := r.memory("", "migrate")
	if want := regexp.MustCompile(`^Created the memory database at .+memory\.db \(schema v` + itoa(version) + `\)\.\n$`); code != 0 || !want.MatchString(out) {
		t.Fatalf("a new database: %d %q", code, out)
	}
	if code, out := r.memory("", "migrate"); code != 0 || out != "The memory database is up to date (schema v"+itoa(version)+").\n" {
		t.Fatalf("a current database: %d %q", code, out)
	}
	r.add("发版只走 release 分支，因为 main 不触发签名流水线", "--kind", "rule")
	r.oldDatabase()
	if code, out := r.memory("", "migrate"); code != 0 || out != "Upgraded the memory database from schema v3 to v"+itoa(version)+".\n" {
		t.Fatalf("an old database: %d %q", code, out)
	}
	if code, out := r.memory("", "migrate", "now"); code != 1 || !strings.Contains(out, "usage: memory migrate") {
		t.Fatalf("migrate with an argument: %d %q", code, out)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// memory update upgrades the database even when it has no release to install:
// here the releases cannot be reached (a server that is gone), and the database
// is still left at the schema this build reads. The tests never reach GitHub.
func TestUpdateUpgradesTheDatabaseEvenWithoutANewRelease(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	old := update.Releases
	update.Releases = gone.URL + "/releases"
	t.Cleanup(func() { update.Releases = old })

	r := newRun(t)
	r.add("发版只走 release 分支，因为 main 不触发签名流水线", "--kind", "rule")
	r.oldDatabase()
	code, out := r.memory("", "update")
	if code != 1 || !strings.Contains(out, "Upgraded the memory database from schema v3") {
		t.Fatalf("update with no release to reach: %d %q", code, out)
	}
	if n := r.schemaVersion(); n != store.SchemaVersion() {
		t.Fatalf("the database is at version %d", n)
	}
}
