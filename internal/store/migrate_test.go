package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// oldDatabase is a database as version 3 left it: no source column, and the
// version number it was at. It holds a memory that replaced another, and a use.
func oldDatabase(t *testing.T) (path string, first, second Record) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "memory.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	first = write(t, s, Draft{Content: "发版只走 release 分支", Kind: KindRule, Keywords: []string{"上线"}})
	second = write(t, s, Draft{Content: "发版只走 release 分支，因为 main 不触发签名流水线", Supersedes: []int64{first.ID}})
	if _, err := s.Confirm([]int64{second.ID}, OutcomeUsed, ""); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`ALTER TABLE memories DROP COLUMN source`, `PRAGMA user_version = 3`} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	return path, first, second
}

// The first command that can write, after the program is upgraded, upgrades the
// database: the column is added, every memory stays as it was — id, text,
// kind, keywords, what replaced what, how it was used — and says nothing about
// where it came from. A second open changes nothing.
func TestAVersion3DatabaseIsUpgradedOnTheFirstOpen(t *testing.T) {
	path, first, second := oldDatabase(t)

	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if n := countRows(t, s, "PRAGMA user_version"); n != schemaVersion {
			t.Fatalf("user_version %d", n)
		}
		if n := countRows(t, s, "SELECT COUNT(*) FROM pragma_table_info('memories') WHERE name = 'source'"); n != 1 {
			t.Fatalf("%d source columns", n)
		}
		old, err := s.Entry(first.ID)
		if err != nil || old.Content != first.Content || old.Kind != KindRule || old.Source != "" || old.SupersededBy == nil || *old.SupersededBy != second.ID {
			t.Fatalf("the replaced memory: %+v %v", old, err)
		}
		cur, err := s.Entry(second.ID)
		if err != nil || cur.Content != second.Content || cur.Source != "" || cur.Kind != KindRule {
			t.Fatalf("the current memory: %+v %v", cur, err)
		}
		hits, err := s.Search("签名流水线", nil, 5)
		if err != nil || len(hits) != 1 || hits[0].ID != second.ID || hits[0].Uses != 1 {
			t.Fatalf("search after the upgrade: %v %v", ids(hits), err)
		}
		fresh, err := s.Write(Draft{Content: "回复先说结论再说理由", Kind: KindPreference, Source: SourceUser})
		if err != nil || fresh.Source != SourceUser {
			t.Fatalf("write after the upgrade: %+v %v", fresh, err)
		}
		if err := s.Delete(fresh.ID); err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
}

// An upgrade that stops halfway is not recorded as done: the column is added in
// a transaction of its own, and what is already there is not added again.
func TestAddingTheSourceColumnTwiceIsNotAnError(t *testing.T) {
	path, _, _ := oldDatabase(t)
	db, err := connect(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for range 2 {
		if err := addSource(db); err != nil {
			t.Fatal(err)
		}
	}
	if has, err := hasColumn(db, "source"); err != nil || !has {
		t.Fatalf("%v %v", has, err)
	}
}

// Migrate says what it did: a new database is created, an old one upgraded, a
// current one left alone — and then is no longer changed.
func TestMigrateSaysWhatItDid(t *testing.T) {
	fresh := filepath.Join(t.TempDir(), "sub", "memory.db")
	if m, err := Migrate(fresh); err != nil || m != (Migration{From: 0, To: schemaVersion}) || !m.Changed() {
		t.Fatalf("a new database: %+v %v", m, err)
	}
	if m, err := Migrate(fresh); err != nil || m != (Migration{From: schemaVersion, To: schemaVersion}) || m.Changed() {
		t.Fatalf("a current database: %+v %v", m, err)
	}
	old, _, _ := oldDatabase(t)
	if m, err := Migrate(old); err != nil || m != (Migration{From: 3, To: schemaVersion}) || !m.Changed() {
		t.Fatalf("an old database: %+v %v", m, err)
	}
	if m, err := Migrate(old); err != nil || m.Changed() {
		t.Fatalf("an old database, again: %+v %v", m, err)
	}
}

// Where an old database cannot be written, it cannot be upgraded either, and is
// not read as if it had the column: the answer is "unavailable", with why, not a
// SQL error about a missing column or an empty result.
func TestAnOldDatabaseThatCannotBeWrittenIsUnavailable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	path, _, _ := oldDatabase(t)
	dir := filepath.Dir(path)
	for _, side := range []string{"-wal", "-shm"} {
		os.Remove(path + side)
	}
	os.Chmod(path, 0o444)
	os.Chmod(dir, 0o555)
	t.Cleanup(func() { os.Chmod(dir, 0o755) })

	_, err := OpenForRead(path)
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) || !strings.Contains(err.Error(), "not \"no memories\"") {
		t.Fatalf("an old database that cannot be upgraded must be unavailable: %v", err)
	}
}

// A database from before events said where they came from is upgraded on the
// first open: the column is added, empty, every event stays, and a second open
// changes nothing. An event with no project ranks as one from anywhere.
func TestAVersion4DatabaseGetsTheEventProject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r := write(t, s, Draft{Content: "发版只走 release 分支，因为 main 不触发签名流水线", Kind: KindRule})
	if _, err := s.Confirm([]int64{r.ID}, OutcomeUsed, ""); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{`ALTER TABLE memory_events DROP COLUMN project`, `PRAGMA user_version = 4`} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if n := countRows(t, s, "PRAGMA user_version"); n != schemaVersion {
			t.Fatalf("user_version %d", n)
		}
		if n := countRows(t, s, "SELECT COUNT(*) FROM pragma_table_info('memory_events') WHERE name = 'project'"); n != 1 {
			t.Fatalf("%d project columns", n)
		}
		if n := countRows(t, s, "SELECT COUNT(*) FROM memory_events WHERE kind = 'used' AND project IS NULL"); n != 1 {
			t.Fatalf("%d old events kept, with no project", n)
		}
		asked := "/work/anywhere"
		if hits, err := s.Search("签名流水线", &asked, 5); err != nil || len(hits) != 1 || hits[0].Uses != 1 {
			t.Fatalf("%v %+v", err, hits)
		}
		s.Close()
	}
}

func TestVersion5CommandLogGetsDiagnosticColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE command_log (id INTEGER PRIMARY KEY, at INTEGER NOT NULL, command TEXT NOT NULL,
		 project TEXT, query TEXT, ids TEXT NOT NULL DEFAULT '[]', ok INTEGER NOT NULL)`,
		`INSERT INTO command_log (at, command, project, query, ids, ok) VALUES (1, 'search', '/work', 'old', '[]', 1)`,
		`PRAGMA user_version = 5`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('command_log') WHERE name IN ('agent','matched','relevant','outcome')`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("diagnostic columns: %d, %v", n, err)
	}
	var agent, outcome string
	if err := s.db.QueryRow(`SELECT agent, outcome FROM command_log WHERE command='search'`).Scan(&agent, &outcome); err != nil {
		t.Fatal(err)
	}
	if agent != "" || outcome != "" {
		t.Fatalf("old row guessed diagnostics: agent=%q outcome=%q", agent, outcome)
	}
}

func TestVersion5RepairsDroppedIdentifierKeywords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := write(t, s, Draft{Content: "gate provider 读 GATE_API_KEY", Kind: KindFact,
		Keywords: []string{"GATE_API_KEY", "provider"}})
	fresh := write(t, s, Draft{Content: "gate provider 改用 bearer token", Keywords: []string{"provider", "token"},
		Supersedes: []int64{old.ID}})
	if _, err := s.db.Exec(`UPDATE memories SET keywords = 'provider token' WHERE id = ?1`, fresh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := load(s.db, fresh.ID)
	if err != nil || !slices.Contains(got.Keywords, "GATE_API_KEY") {
		t.Fatalf("repaired keywords %v, %v", got.Keywords, err)
	}
	hits, err := s.Search("GATE_API_KEY", nil, 5)
	if err != nil || len(hits) == 0 || hits[0].ID != fresh.ID {
		t.Fatalf("search after repair: %v %v", ids(hits), err)
	}
}
