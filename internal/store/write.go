package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Event kinds: what memory_events records, which is how each memory was
// used. Counts, the last use and decay are all read from these, never kept
// beside them.
const (
	HistoryHit          = "hit"      // returned to an agent's search
	HistoryVerified     = "verified" // an agent checked it against the source
	HistoryUsed         = "used"     // an agent relied on it and saw no conflict
	HistoryContradicted = "contradicted"
)

// liveKinds keep a memory from fading: only a report that it was relied on or
// verified counts. Being returned to a search is exposure, not use; otherwise a
// broad match could keep itself near the top forever.
var liveKinds = []string{HistoryUsed, HistoryVerified}

// useKinds count as a use, which raises a memory's rank: only what an agent
// reports with confirm. Being returned to a search is not a use, or a memory
// that matches often would rank itself up for matching.
var useKinds = []string{HistoryUsed, HistoryVerified}

// Three verifications since the last contradiction (or ever, if none), on
// three different days however far apart, promote an observed memory; a
// single contradiction demotes a verified one at once.
const promoteVerifiedN = 3

// Write stores d. Every write passes the gate ([screen]) and, unless it
// supersedes a memory, the duplicate check — both inside [insert], so no
// path skips them. A draft too short to say anything is an [ErrRefused], a
// repeat a *[Duplicate]; either way nothing is stored.
func (s *Store) Write(d Draft) (Record, error) {
	s.touch(d.Supersedes...)
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		var err error
		id, err = insert(tx, d, s.now())
		return err
	})
	if err != nil {
		s.touchRepeated(err)
		return Record{}, err
	}
	s.touch(id)
	return load(s.db, id)
}

// touchRepeated notes the memories a refused draft repeats, which the answer
// names: they are what the command returned.
func (s *Store) touchRepeated(err error) {
	var duplicate *Duplicate
	if errors.As(err, &duplicate) {
		for _, r := range duplicate.Existing {
			s.touch(r.ID)
		}
	}
}

// insert is [Store.Write] inside a transaction the caller owns.
func insert(tx *sql.Tx, d Draft, now uint64) (int64, error) {
	var olds []Record
	d.Supersedes = uniqueIDs(d.Supersedes)
	for _, oldID := range d.Supersedes {
		old, err := load(tx, oldID)
		if err != nil {
			return 0, err
		}
		if old.State != StateActive {
			return 0, invalid("%s is archived: restore it first, or write a new memory without --supersedes", FormatID(old.ID))
		}
		if old.SupersededBy != nil {
			return 0, invalid("%s was replaced by %s: supersede %s instead", FormatID(old.ID), FormatID(*old.SupersededBy), FormatID(*old.SupersededBy))
		}
		olds = append(olds, old)
	}
	// An agent rewording a memory says the new text; what it was, and the
	// words it was found by, carry over.
	if len(olds) > 0 {
		d = d.inherit(olds)
	}
	d, err := d.normalize()
	if err != nil {
		return 0, err
	}
	// Superseding says the text has changed. The same text is a wish to change
	// something else about the memory — its kind, keywords or project — which an
	// edit does in place; a second row of the same words only leaves the old one
	// behind in the table, for whatever reads it directly.
	for _, old := range olds {
		if d.Content == old.Content {
			return 0, invalid("the text is the same as %s's: superseding is for text that has changed. To change its kind, keywords or project use `memory edit %d` (--kind, --keywords, --set-project, --global)",
				FormatID(old.ID), old.ID)
		}
	}
	if err := screen(d); err != nil {
		return 0, err
	}
	if len(olds) == 0 {
		existing, err := duplicates(tx, d)
		if err != nil {
			return 0, err
		}
		if len(existing) > 0 {
			return 0, &Duplicate{Existing: existing}
		}
	}
	var first *int64
	if len(olds) > 0 {
		first = &olds[0].ID
	}
	res, err := tx.Exec(`INSERT INTO memories
                 (content, kind, keywords, confidence, project, supersedes, state, created_at, source)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'active', ?7, ?8)`,
		d.Content, d.Kind, strings.Join(d.Keywords, " "),
		ConfidenceObserved, d.Project, intArg(first), clampI64(now), nullIfEmpty(d.Source),
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for i := 1; i < len(olds); i++ {
		if _, err := tx.Exec("INSERT INTO also_supersedes (memory_id, old_id) VALUES (?1, ?2)", id, olds[i].ID); err != nil {
			return 0, err
		}
	}
	return id, index(tx, id, d.Keywords, d.Content)
}

// uniqueIDs is ids once each, in the order first given.
func uniqueIDs(ids []int64) []int64 {
	var out []int64
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// SetArchived archives or restores a memory. Archived, it is never retrieved.
func (s *Store) SetArchived(id int64, archived bool) error {
	s.touch(id)
	state := StateActive
	if archived {
		state = StateArchived
	}
	res, err := s.db.Exec("UPDATE memories SET state = ?2 WHERE id = ?1", id, state)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, FormatID(id))
	}
	return nil
}

// Replaces is the memories id was written to replace; none for most.
func (s *Store) Replaces(id int64) ([]int64, error) {
	rows, err := s.db.Query("SELECT old_id FROM replacements WHERE new_id = ?1 ORDER BY old_id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var old int64
		if err := rows.Scan(&old); err != nil {
			return nil, err
		}
		out = append(out, old)
	}
	return out, rows.Err()
}

// IsCurrent is whether memory id is one a search returns: active, and not
// replaced by a memory in use. A memory that does not exist is not.
func (s *Store) IsCurrent(id int64) (bool, error) {
	r, err := load(s.db, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil && r.State == StateActive && r.SupersededBy == nil, err
}

// Delete removes a memory, its index entry and its history: a deleted
// memory leaves nothing behind.
func (s *Store) Delete(id int64) error {
	s.touch(id)
	return s.inTx(func(tx *sql.Tx) error {
		if _, err := load(tx, id); err != nil {
			return err
		}
		if err := unindex(tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM memory_events WHERE memory_id = ?1", id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM also_supersedes WHERE memory_id = ?1 OR old_id = ?1", id); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM memories WHERE id = ?1", id)
		return err
	})
}

// Edit is what [Store.Update] changes about a memory. A field left out keeps
// what the memory has: Content nil, Kind empty, Keywords and AddKeywords nil.
// Keywords that are not nil replace the list, so an empty one clears it;
// AddKeywords are put after the ones it has, a word it already has once only,
// and what does not fit the limit is left out (see [CleanKeywords]). Giving
// both is for the caller to refuse: Keywords would win.
type Edit struct {
	Content *string
	Kind    string
	Source  string
	// Global drops the memory's project: it then applies wherever the work is
	// done. Left false, the project stays as it is.
	Global bool
	// Project moves the memory to this project (already normalized); nil keeps
	// the one it has. Not for use with Global, which drops it: the caller refuses
	// both, and Global would win.
	Project     *string
	Keywords    []string
	AddKeywords []string
	// Supersedes are memories already written that this one is now to replace:
	// what is true was stored on its own, and the old one was left standing.
	// Their keywords join this one's, as in a rewrite; see [linkable].
	Supersedes []int64
}

// Update corrects a memory in place: same id, same history, same age. It is
// for a memory written wrong — another kind, a missing keyword, a typo — not
// for what has changed since, which is a new memory superseding this one (the
// old one stays as it was, and the new one is dated today).
//
// Only new text passes the gate and the duplicate check: a memory that is
// short or repeats another does not stop its kind being put right. An
// archived memory stays archived, and a replaced one stays replaced.
func (s *Store) Update(id int64, e Edit) (Record, error) {
	s.touch(id)
	s.touch(e.Supersedes...)
	err := s.inTx(func(tx *sql.Tx) error {
		old, err := load(tx, id)
		if err != nil {
			return err
		}
		olds, err := linkable(tx, old, e.Supersedes)
		if err != nil {
			return err
		}
		d := Draft{Content: old.Content, Kind: old.Kind, Keywords: old.Keywords, Project: old.Project, Source: old.Source}
		if e.Content != nil {
			d.Content = *e.Content
		}
		if e.Kind != "" {
			d.Kind = e.Kind
		}
		if e.Source != "" {
			d.Source = e.Source
		}
		if e.Project != nil {
			d.Project = e.Project
		}
		d.Global = e.Global
		if e.Keywords != nil {
			d.Keywords = e.Keywords
		} else if len(e.AddKeywords) > 0 {
			d.Keywords = append(slices.Clone(old.Keywords), e.AddKeywords...)
		}
		for _, replaced := range olds {
			d.Keywords = mergeKeywords(d.Keywords, replaced.Keywords)
		}
		d, err = d.normalize()
		if err != nil {
			return err
		}
		if d.Content != old.Content {
			if err := screen(d); err != nil {
				return err
			}
			existing, err := duplicates(tx, d)
			if err != nil {
				return err
			}
			same := existing[:0]
			for _, r := range existing {
				// One it is about to replace may well say the same.
				if r.ID != id && !slices.Contains(e.Supersedes, r.ID) {
					same = append(same, r)
				}
			}
			if len(same) > 0 {
				return &Duplicate{Existing: same}
			}
		}
		_, err = tx.Exec(`UPDATE memories SET content = ?2, kind = ?3, keywords = ?4, source = ?5, project = ?6 WHERE id = ?1`,
			id, d.Content, d.Kind, strings.Join(d.Keywords, " "), nullIfEmpty(d.Source), d.Project)
		if err != nil {
			return err
		}
		for _, replaced := range olds {
			if _, err := tx.Exec("INSERT OR IGNORE INTO also_supersedes (memory_id, old_id) VALUES (?1, ?2)", id, replaced.ID); err != nil {
				return err
			}
		}
		if err := unindex(tx, id); err != nil {
			return err
		}
		return index(tx, id, d.Keywords, d.Content)
	})
	if err != nil {
		s.touchRepeated(err)
		return Record{}, err
	}
	return load(s.db, id)
}

// linkable are the memories among ids that next is to replace and does not
// yet. Both sides must be in use, or the link would say nothing; and none may
// already stand above next in a chain of replacements, however far up and
// whether or not the memories between are in use now, or restoring one would
// leave a ring in which every memory is replaced and none is returned.
func linkable(tx *sql.Tx, next Record, ids []int64) ([]Record, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if next.State != StateActive {
		return nil, invalid("%s is archived: restore it first", FormatID(next.ID))
	}
	if next.SupersededBy != nil {
		return nil, invalid("%s was replaced by %s: --supersedes from that one instead", FormatID(next.ID), FormatID(*next.SupersededBy))
	}
	var out []Record
	for _, id := range uniqueIDs(ids) {
		if id == next.ID {
			return nil, invalid("%s cannot replace itself", FormatID(id))
		}
		old, err := load(tx, id)
		if err != nil {
			return nil, err
		}
		if old.State != StateActive {
			return nil, invalid("%s is archived, so searches do not return it already", FormatID(id))
		}
		if old.SupersededBy != nil {
			if *old.SupersededBy == next.ID {
				continue
			}
			return nil, invalid("%s was already replaced by %s", FormatID(id), FormatID(*old.SupersededBy))
		}
		var ring bool
		if err := tx.QueryRow(`WITH RECURSIVE under(id) AS (
		                           SELECT old_id FROM replacements WHERE new_id = ?1
		                            UNION
		                           SELECT r.old_id FROM replacements r JOIN under u ON r.new_id = u.id)
		                       SELECT EXISTS (SELECT 1 FROM under WHERE id = ?2)`, id, next.ID).Scan(&ring); err != nil {
			return nil, err
		}
		if ring {
			return nil, invalid("%s already replaces %s: two memories cannot replace each other", FormatID(id), FormatID(next.ID))
		}
		out = append(out, old)
	}
	return out, nil
}

// Outcome is what an agent found when it relied on or checked a memory.
type Outcome string

const (
	OutcomeVerified     Outcome = HistoryVerified
	OutcomeUsed         Outcome = HistoryUsed
	OutcomeContradicted Outcome = HistoryContradicted
)

// Confirmation is what a [Store.Confirm] did with the ids it was given.
type Confirmation struct {
	// Missing are ids no memory has.
	Missing []int64
	// Repeated are memories already reported the same way today: counted once.
	Repeated []int64
}

// Confirm records outcome for each id and adjusts confidence: a
// contradiction stands until a later verification and demotes a verified memory
// at once; three verifications — on
// three different days — since the last contradiction promote an observed one.
// A memory is reported once a day per outcome (see [reportInterval]); a repeat
// is noted in the result, not counted.
func (s *Store) Confirm(ids []int64, outcome Outcome, note string) (Confirmation, error) {
	return s.ConfirmIn(nil, ids, outcome, note)
}

// ConfirmIn is [Store.Confirm] from a project: the working directory the report
// comes from, which ranking uses to tell a use here from a use somewhere else.
func (s *Store) ConfirmIn(project *string, ids []int64, outcome Outcome, note string) (Confirmation, error) {
	var done Confirmation
	switch outcome {
	case OutcomeVerified, OutcomeUsed, OutcomeContradicted:
	default:
		return done, invalid("outcome must be verified, used or contradicted")
	}
	s.touch(ids...)
	now := s.now()
	err := s.inTx(func(tx *sql.Tx) error {
		for _, id := range ids {
			current, err := load(tx, id)
			if err != nil {
				done.Missing = append(done.Missing, id)
				continue
			}
			again, err := reported(tx, id, string(outcome), now)
			if err != nil {
				return err
			}
			if again {
				done.Repeated = append(done.Repeated, id)
				continue
			}
			if err := event(tx, id, string(outcome), now, note, project); err != nil {
				return err
			}
			confidence := current.Confidence
			switch outcome {
			case OutcomeContradicted:
				if confidence == ConfidenceVerified {
					confidence = ConfidenceObserved
				}
			case OutcomeVerified:
				// Every verification since the last contradiction, however long
				// ago; one a day at most, so this many are this many days.
				var since int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM memory_events
				                        WHERE memory_id = ?1 AND kind = ?2
				                          AND at > COALESCE((SELECT MAX(at) FROM memory_events
				                                              WHERE memory_id = ?1 AND kind = ?3), -1)`,
					id, HistoryVerified, HistoryContradicted).Scan(&since); err != nil {
					return err
				}
				if confidence == ConfidenceObserved && since >= promoteVerifiedN {
					confidence = ConfidenceVerified
				}
			}
			if confidence != current.Confidence {
				if _, err := tx.Exec("UPDATE memories SET confidence = ?2 WHERE id = ?1", id, confidence); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return done, err
}

// reportInterval is how often one thing is noted about a memory: once a day at
// most, for each kind of event that counts toward its standing — a return from
// a search, a use, a verification. A search is a read and should not write a
// row per result every time; and a memory must not rank itself ever higher, or
// be made verified, by being asked about or confirmed over and over in one
// sitting: the counts weigh days of use, not calls.
const reportInterval = 86400

// opposite is the report that answers another: a verification takes a
// contradiction back, and a contradiction a verification.
var opposite = map[string]string{HistoryVerified: HistoryContradicted, HistoryContradicted: HistoryVerified}

// reported is whether memory id already has an event of kind in the last day
// that still stands: one since answered by its opposite does not, or a memory
// put right the day it was contradicted could not be cleared until the next.
func reported(tx *sql.Tx, id int64, kind string, now uint64) (bool, error) {
	var recent int
	err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM memory_events
                                        WHERE memory_id = ?1 AND kind = ?2 AND at > ?3
                                          AND id > COALESCE((SELECT MAX(id) FROM memory_events
                                                              WHERE memory_id = ?1 AND kind = ?4), 0))`,
		id, kind, int64(now)-reportInterval, opposite[kind]).Scan(&recent)
	return recent == 1, err
}

// recordHits notes that ids were returned to a search, which is what keeps
// them from decaying.
func (s *Store) recordHits(ids []int64, now uint64, project *string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.inTx(func(tx *sql.Tx) error {
		for _, id := range ids {
			again, err := reported(tx, id, HistoryHit, now)
			if err != nil {
				return err
			}
			if !again {
				if err := event(tx, id, HistoryHit, now, "", project); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// index adds a memory's tokens to the full-text index.
func index(tx *sql.Tx, id int64, keywords []string, content string) error {
	_, err := tx.Exec("INSERT INTO memories_fts (memory_id, keywords, body) VALUES (?1, ?2, ?3)",
		id, indexText(strings.Join(keywords, " ")), indexText(content))
	return err
}

func unindex(tx *sql.Tx, id int64) error {
	_, err := tx.Exec("DELETE FROM memories_fts WHERE memory_id = ?1", id)
	return err
}

// event notes what happened to a memory and, where the caller knows it, the
// project it was reported from.
func event(tx *sql.Tx, id int64, kind string, now uint64, note string, project *string) error {
	_, err := tx.Exec(`INSERT INTO memory_events (memory_id, at, kind, note, project) VALUES (?1, ?2, ?3, ?4, ?5)`,
		id, clampI64(now), kind, nullIfEmpty(note), eventProject(project))
	return err
}

// eventProject is the spelling an event stores: normalized, or NULL for none.
func eventProject(project *string) any {
	if project == nil || NormalizeProject(*project) == "" {
		return nil
	}
	return NormalizeProject(*project)
}
