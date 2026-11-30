package store

import (
	"database/sql"
	"fmt"
)

// addSource upgrades a database from before memories said where they came
// from: the column is added, empty (NULL, "never said") for every memory
// already there, since nothing says who they came from and a guess written in
// would be a record of something no one stated. Nothing else changes, and no
// memory is rewritten. Looked at first outside a transaction, as
// [dropTitles] does: Begin takes the write lock, and a database that has the
// column has nothing to upgrade, nor does a new one, whose [schema] has it.
func addSource(db *sql.DB) error {
	has, err := hasColumn(db, "source")
	if err != nil || has {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Two processes may open an old database at once; the second finds the
	// column the first added.
	if has, err = hasColumn(tx, "source"); err != nil || has {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE memories ADD COLUMN source TEXT`); err != nil {
		return err
	}
	return tx.Commit()
}

func hasColumn(q queryer, name string) (bool, error) { return hasColumnIn(q, "memories", name) }

func hasColumnIn(q queryer, table, name string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?1) WHERE name = ?2`, table, name).Scan(&n)
	return n > 0, err
}

// addEventProject upgrades a database from before an event said where it was
// reported from: the column is added, empty (NULL, "not said") for every event
// already there. Ranking reads an event with no project as one from anywhere,
// so a memory keeps the standing its past uses gave it. Looked at first outside
// a transaction, as [addSource] does.
func addEventProject(db *sql.DB) error {
	has, err := hasColumnIn(db, "memory_events", "project")
	if err != nil || has {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if has, err = hasColumnIn(tx, "memory_events", "project"); err != nil || has {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE memory_events ADD COLUMN project TEXT`); err != nil {
		return err
	}
	return tx.Commit()
}

// Migration is what [Migrate] did to a database: the schema version it was
// at and the one it is at now. From is 0 for a database that did not exist.
type Migration struct{ From, To int }

// Changed is whether the database was created or upgraded.
func (m Migration) Changed() bool { return m.From != m.To }

// Migrate brings the database at path to the schema this build reads and
// writes, creating it if it is not there. Every command that can write does the
// same when it opens the database, so the first command after an upgrade is
// enough; Migrate is for doing it on purpose, as `memory update` does with the
// binary it has just put in place, and for saying what happened.
func Migrate(path string) (Migration, error) {
	db, err := connect(path)
	if err != nil {
		return Migration{}, err
	}
	defer db.Close()
	var m Migration
	if err := db.QueryRow("PRAGMA user_version").Scan(&m.From); err != nil {
		return m, &UnavailableError{Path: path, Step: "read the memory database's version", Err: err}
	}
	if err := prepare(db); err != nil {
		return m, &UnavailableError{Path: path, Step: "upgrade the memory database", Err: err}
	}
	if err := db.QueryRow("PRAGMA user_version").Scan(&m.To); err != nil {
		return m, fmt.Errorf("read the memory database's version: %w", err)
	}
	return m, nil
}

// SchemaVersion is the schema version this build reads and writes, which
// `memory migrate` and its tests report.
func SchemaVersion() int { return schemaVersion }
