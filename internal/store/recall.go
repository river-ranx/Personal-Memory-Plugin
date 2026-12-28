package store

import (
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// candidateLimit is how many full-text matches are scored; the best few of
// them are returned.
const candidateLimit = 30

// MaxCandidates is the most results a search can call relevant: past it the
// count is a floor.
const MaxCandidates = candidateLimit

// MaxSearchLimit bounds one search.
const MaxSearchLimit = 20

// weakMatch is how little of the best match's strength a candidate may have
// and still be returned. A query is cut into words (two-character windows
// for Chinese), and any one word matches: a memory sharing only 怎么 with a
// question about 部署 is not an answer, and would take one of the few places
// an agent reads. The best match always stays.
//
// bm25 only tells a telling word from a common one with a corpus behind it:
// in a handful of memories a word found in half of them already scores next
// to nothing, though the memory is exactly what was asked for (a query about
// two topics would lose the one that is not the stronger). So the cut applies
// from weakMatchCorpus memories up, and below that every match is returned —
// there are few, and the search returns at most a few anyway.
const (
	weakMatch       = 0.1
	weakMatchCorpus = 30
)

// beyondMatch is how much of the best match's strength a candidate past the
// limit needs to be counted as relevant and named. It is stricter than
// [weakMatch], which decides what is returned: with that one alone three
// searches in four ended in a note of a dozen or more left out. Set by
// replaying a month of logged searches: raising [weakMatch] instead lost
// results that were then used, while this leaves what is returned as it was.
// Past it the list is still read — agents opened memories from it — so it is
// not set higher.
const beyondMatch = 0.4

// bm25 weights per column of memories_fts: memory_id, keywords, body. A
// keyword was given as a way to find the memory, so it says more about what
// the memory is than a word of the text in passing.
const bm25Rank = "bm25(0.0, 2.0, 1.0)"

// Hit is a memory and how it stands: its score when it was retrieved, how
// much of its standing it keeps after going unused, and its counts.
type Hit struct {
	Record
	Score float64
	Decay float64
	Counts
	tier int
	// strength is its match as a part of the best one's: 1 for the best and
	// for an exact identifier.
	strength float64
}

// Counts are a memory's events over the stats window, the contradictions that
// still stand, when it was last relied on and checked, and when it was last
// returned.
type Counts struct {
	// Uses are the agents' reports that it was used or verified; a return
	// from a search is not one.
	Uses, Verified int
	// Contradicted is every contradiction since the last verification, over
	// the whole history, not the window: it stands until the memory is checked
	// again or replaced.
	Contradicted int
	// Note is what the latest of those standing contradictions that said
	// anything found, and NotedAt when; empty and nil if none did.
	Note    string
	NotedAt *uint64
	// LastVerified is the last time it was checked against its source, Unix
	// seconds; nil if never.
	LastVerified *uint64
	// LastUsed is the last time it was used or verified, Unix seconds; nil if
	// never. Decay runs from it. A search hit is kept separately in
	// LastReturned and does not keep a memory alive.
	LastUsed *uint64
	// LastReturned is the last search that returned this memory, Unix seconds;
	// nil if never.
	LastReturned *uint64
}

// Search is the active memories that strongly match query, best first, at most
// limit; each one returned is noted as a hit for exposure, not for ranking.
// A memory a newer one replaced (while that one is in use) is not returned,
// and in a store of any size
// neither is one that matches only on a stray word of the query (see
// [weakMatch]).
// project only reorders: a memory from another project still shows, ranked
// after this project and global memories, because filtering would hide exactly
// the lesson that generalises.
func (s *Store) Search(query string, project *string, limit int) ([]Hit, error) {
	found, err := s.Find(query, project, "", limit)
	return found.Hits, err
}

// SearchKind is [Store.Search] with memories of one kind only, when kind is
// named: the answer to "what rules do I have about this?".
func (s *Store) SearchKind(query string, project *string, kind string, limit int) ([]Hit, error) {
	found, err := s.Find(query, project, kind, limit)
	return found.Hits, err
}

// Found is a search's answer: the memories returned, how many the query
// matched in all, and how many of those are worth reading.
//
// Matched counts every memory that shares any one word with the query, so a
// word found in half the store makes it huge; it is a fact about the query, not
// a number of results that were left out. Relevant is the ones returned and
// those past the limit that match well enough to be worth opening (see
// [beyondMatch]), capped at [candidateLimit]: it is the number a caller that
// shows fewer says, since a limit that silently drops results looks like a
// memory that is not there, and a count that is mostly noise teaches an agent to
// ignore the note.
//
// Left is the first few of those past the limit, best first, so a
// caller can name them (id and a line of text) and the agent can open one with
// `show` instead of guessing a narrower query.
type Found struct {
	Hits     []Hit
	Left     []Hit
	Matched  int
	Relevant int
}

// maxLeft is how many of the memories a limit cut a search names.
const maxLeft = 5

// Find is [Store.Search] with the count of everything the query matched,
// before the limit.
func (s *Store) Find(query string, project *string, kind string, limit int) (Found, error) {
	now := s.now()
	hits, left, matched, relevant, err := s.recall(query, project, kind, min(max(limit, 1), MaxSearchLimit), now)
	if err != nil || len(hits) == 0 {
		return Found{Hits: hits, Matched: matched, Relevant: relevant}, err
	}
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	s.touch(ids...)
	// Noting what was returned is exposure bookkeeping; it does not keep the
	// memory from fading. When it cannot be written — a read-only store, a
	// writer holding the lock past the busy timeout — the search has still found
	// its memories, and answers with them: failing here would hand an agent an
	// error in place of what it asked for, and it would read that as there being
	// nothing.
	if s.readOnly == nil {
		_ = s.recordHits(ids, now, project)
	}
	return Found{Hits: hits, Left: left, Matched: matched, Relevant: relevant}, nil
}

func (s *Store) recall(query string, project *string, kind string, limit int, now uint64) (hits, left []Hit, matched, relevant int, err error) {
	terms := searchTerms(query)
	if len(terms) == 0 || limit <= 0 {
		return []Hit{}, nil, 0, 0, nil
	}
	concepts := queryConcepts(query)
	// The best matches are picked inside FTS5 first — its `rank` column with
	// the weights set lets it keep only the top ones while it scans — and
	// joined to their rows after. Archived and superseded rows are dropped
	// after the cut, so the cut takes twice what is scored.
	rows, err := s.db.Query(`SELECT `+recordColumns+`, best.score
               FROM (SELECT memory_id, rank AS score FROM memories_fts
                      WHERE memories_fts MATCH ?1 AND rank MATCH ?2
                      ORDER BY rank LIMIT ?3) AS best
               JOIN memories m ON m.id = best.memory_id
              WHERE m.state = 'active' AND NOT `+replaced+` AND (?5 = '' OR m.kind = ?5)
              ORDER BY best.score
              LIMIT ?4`, matchQuery(terms), bm25Rank, 2*candidateLimit, candidateLimit, kind)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	type candidate struct {
		Record
		bm25    float64
		hasBM25 bool
		exact   bool
	}
	byID := make(map[int64]*candidate)
	for rows.Next() {
		var score float64
		r, err := scanRecord(rows, &score)
		if err != nil {
			rows.Close()
			return nil, nil, 0, 0, err
		}
		byID[r.ID] = &candidate{Record: r, bm25: score, hasBM25: true}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, 0, 0, err
	}
	// How many the query matched in all, before the limit — asked after the
	// rows are closed, since the store has one connection.
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM memories_fts
                              JOIN memories m ON m.id = memories_fts.memory_id
                             WHERE memories_fts MATCH ?1 AND m.state = 'active'
                               AND NOT `+replaced+` AND (?2 = '' OR m.kind = ?2)`,
		matchQuery(terms), kind).Scan(&matched); err != nil {
		return nil, nil, 0, 0, err
	}
	// A literal identifier keeps a pass of its own: splitting GATE_API_KEY
	// into gate, api and key loses the thing the person asked for. This pass
	// is deliberately narrow; ordinary words still go through FTS and its
	// Chinese windows.
	exactMatches := 0
	if literal := literalSearchTerm(query); literal != "" {
		exactRows, err := s.db.Query(`SELECT `+recordColumns+`
                       FROM memories m
                      WHERE m.state = 'active' AND NOT `+replaced+`
                        AND (?2 = '' OR m.kind = ?2)
                        AND (instr(lower(m.content), lower(?1)) > 0
                             OR instr(lower(m.keywords), lower(?1)) > 0)
                      ORDER BY m.created_at DESC, m.id DESC
                      LIMIT ?3`, literal, kind, MaxSearchLimit)
		if err != nil {
			return nil, nil, 0, 0, err
		}
		for exactRows.Next() {
			r, err := scanRecord(exactRows)
			if err != nil {
				exactRows.Close()
				return nil, nil, 0, 0, err
			}
			exactMatches++
			if c, ok := byID[r.ID]; ok {
				c.exact = true
			} else {
				byID[r.ID] = &candidate{Record: r, exact: true}
			}
		}
		exactRows.Close()
		if err := exactRows.Err(); err != nil {
			return nil, nil, 0, 0, err
		}
	}
	matched = max(matched, exactMatches)
	candidates := make([]*candidate, 0, len(byID))
	for _, c := range byID {
		candidates = append(candidates, c)
	}
	best := 0.0
	hasBest := false
	for _, c := range candidates {
		if c.hasBM25 {
			best = min(best, c.bm25)
			hasBest = true
		}
	}
	if !hasBest {
		best = 0
	}
	var corpus int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM memories m WHERE m.state = 'active' AND NOT " + replaced).Scan(&corpus); err != nil {
		return nil, nil, 0, 0, err
	}
	// A long query is made of concepts, not just terms: four or more concepts
	// need at least two of them present. A short two-topic query may still be
	// answered by either topic, as the help promises.
	minConcepts := 1
	if len(concepts) >= 4 {
		minConcepts = 2
	}
	kept := candidates[:0]
	for _, c := range candidates {
		if c.exact {
			kept = append(kept, c)
			continue
		}
		if corpus >= weakMatchCorpus && c.hasBM25 && c.bm25 > best*weakMatch {
			continue
		}
		if len(concepts) > 0 {
			set := indexWordSet(c.Content + " " + strings.Join(c.Keywords, " "))
			matchedConcepts := 0
			for _, concept := range concepts {
				if conceptMatches(concept, set) {
					matchedConcepts++
				}
			}
			if matchedConcepts < minConcepts {
				continue
			}
		}
		kept = append(kept, c)
	}
	candidates = kept
	relevant = len(candidates)
	if relevant > MaxCandidates {
		relevant = MaxCandidates
	}
	ids := make([]int64, len(candidates))
	for i, c := range candidates {
		ids[i] = c.ID
	}
	allCounts, err := countsOf(s.db, ids, now)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	owners := make(map[int64]*string, len(candidates))
	for _, c := range candidates {
		owners[c.ID] = c.Project
	}
	allAway, err := awayOf(s.db, ids, now, project, owners)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	hits = make([]Hit, 0, len(candidates))
	for _, c := range candidates {
		counts := allCounts[c.ID]
		days := daysUnused(c.Record, counts, now)
		relevance := 0.0
		if c.exact {
			relevance = 1
		} else if c.hasBM25 {
			relevance = Relevance(c.bm25, best)
		}
		relation := relateProjects(c.Project, project)
		tier := 1
		if c.exact {
			tier = 0
		} else if relation == ProjectOther {
			tier = 2
		}
		score := Score(Signals{
			Relevance:    relevance,
			Project:      relation,
			Uses:         counts.Uses,
			Verified:     counts.Verified,
			Contradicted: counts.Contradicted,
			DaysSinceUse: days,
			UsesAway:     allAway[c.ID].Uses,
			VerifiedAway: allAway[c.ID].Verified,
		})
		// In a store too small for bm25 to tell words apart every match is
		// as good as the best, as for [weakMatch].
		strength := 1.0
		if corpus >= weakMatchCorpus && !c.exact && c.hasBM25 && best < 0 {
			strength = c.bm25 / best
		}
		hits = append(hits, Hit{Record: c.Record, Score: score, Decay: Decay(days), Counts: counts, tier: tier, strength: strength})
	}
	slices.SortStableFunc(hits, func(a, b Hit) int {
		if a.tier != b.tier {
			return a.tier - b.tier
		}
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return int(int64(b.CreatedAt) - int64(a.CreatedAt))
	})
	if len(hits) > limit {
		var beyond []Hit
		for _, h := range hits[limit:] {
			if h.strength >= beyondMatch {
				beyond = append(beyond, h)
			}
		}
		hits = hits[:limit]
		left = beyond[:min(len(beyond), maxLeft)]
		relevant = min(limit+len(beyond), MaxCandidates)
	}
	return hits, left, matched, relevant, nil
}

// Entry is one memory with its counts and decay.
func (s *Store) Entry(id int64) (Hit, error) {
	s.touch(id)
	r, err := load(s.db, id)
	if err != nil {
		return Hit{}, err
	}
	hits, err := withCounts(s.db, []Record{r}, s.now())
	if err != nil {
		return Hit{}, err
	}
	return hits[0], nil
}

// MaxListLimit bounds one list.
const MaxListLimit = 200

// ListQuery is what a list asks for; empty fields are any.
type ListQuery struct {
	Archived bool
	// All lists the memories a newer one replaced too, marked as such; by
	// default a list shows what is current, as a search does.
	All     bool
	Kind    string
	Project string
	Limit   int
}

// List is the memories q asks for, newest first, each with its counts and
// decay. A list is for a person looking through the store, so it records no
// hits.
func (s *Store) List(q ListQuery) ([]Hit, error) {
	limit := q.Limit
	if limit <= 0 || limit > MaxListLimit {
		limit = MaxListLimit
	}
	state := StateActive
	if q.Archived {
		state = StateArchived
	}
	rows, err := s.db.Query(`SELECT `+recordColumns+` FROM memories m
                              WHERE m.state = ?1 AND (?2 = '' OR m.kind = ?2)
                                AND (?3 OR NOT `+replaced+`)
                              ORDER BY m.created_at DESC, m.id DESC`, state, q.Kind, q.All)
	if err != nil {
		return nil, err
	}
	var records []Record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		// Projects are compared as paths, which SQL cannot do. A global memory
		// (no project) applies in every project, so it is never filtered out.
		if q.Project != "" && r.Project != nil && !SameProject(*r.Project, q.Project) {
			continue
		}
		records = append(records, r)
		if len(records) == limit {
			break
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, r := range records {
		s.touch(r.ID)
	}
	return withCounts(s.db, records, s.now())
}

func withCounts(q queryer, records []Record, now uint64) ([]Hit, error) {
	ids := make([]int64, len(records))
	for i, r := range records {
		ids[i] = r.ID
	}
	all, err := countsOf(q, ids, now)
	if err != nil {
		return nil, err
	}
	hits := make([]Hit, len(records))
	for i, r := range records {
		counts := all[r.ID]
		hits[i] = Hit{Record: r, Decay: Decay(daysUnused(r, counts, now)), Counts: counts}
	}
	return hits, nil
}

// countsOf is each memory's event counts over the stats window, the last time
// it was used or verified, and the last time it was returned, in one query; a
// memory with no events is absent (zero Counts).
func countsOf(q queryer, ids []int64, now uint64) (map[int64]Counts, error) {
	out := make(map[int64]Counts, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	window := int64(now) - statsWindowDays*86400
	args := []any{window, HistoryVerified, HistoryContradicted, HistoryHit}
	// standing is a contradiction no verification has answered since; in order
	// of report, since both may fall in one second.
	const standing = `e.kind = ?3 AND e.id > COALESCE((SELECT MAX(v.id) FROM memory_events v
	                   WHERE v.memory_id = e.memory_id AND v.kind = ?2), 0)`
	// marks adds values to the arguments and returns their placeholders.
	marks := func(n int, value func(int) any) string {
		out := make([]string, n)
		for i := range out {
			args = append(args, value(i))
			out[i] = "?" + strconv.Itoa(len(args))
		}
		return strings.Join(out, ", ")
	}
	isUse := "kind IN (" + marks(len(useKinds), func(i int) any { return useKinds[i] }) + ")"
	isLive := "kind IN (" + marks(len(liveKinds), func(i int) any { return liveKinds[i] }) + ")"
	inIDs := marks(len(ids), func(i int) any { return ids[i] })
	rows, err := q.Query(`SELECT memory_id,
              COALESCE(SUM(CASE WHEN at >= ?1 AND `+isUse+` THEN 1 ELSE 0 END), 0),
              COALESCE(SUM(CASE WHEN at >= ?1 AND kind = ?2 THEN 1 ELSE 0 END), 0),
              COALESCE(SUM(CASE WHEN `+standing+` THEN 1 ELSE 0 END), 0),
              MAX(CASE WHEN kind = ?2 THEN at END),
              MAX(CASE WHEN `+isLive+` THEN at END),
              MAX(CASE WHEN kind = ?4 THEN at END)
            FROM memory_events e WHERE memory_id IN (`+inIDs+`)
            GROUP BY memory_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, uses, verified, contradicted int
			lastVerified, lastUsed           sql.NullInt64
			lastReturned                     sql.NullInt64
		)
		if err := rows.Scan(&id, &uses, &verified, &contradicted, &lastVerified, &lastUsed, &lastReturned); err != nil {
			return nil, err
		}
		out[int64(id)] = Counts{
			Uses: uses, Verified: verified, Contradicted: contradicted, LastVerified: optionalU64(lastVerified),
			LastUsed: optionalU64(lastUsed), LastReturned: optionalU64(lastReturned),
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The store has one connection: the rows go before the notes are asked for.
	rows.Close()
	return out, addNotes(q, out)
}

// addNotes reads, for each memory in counts with a standing contradiction, what
// was found: the mark alone says a memory is wrong, not what is right. Few
// memories have one, so each is asked for on its own.
func addNotes(q queryer, counts map[int64]Counts) error {
	for id, c := range counts {
		if c.Contradicted == 0 {
			continue
		}
		var (
			note string
			at   int64
		)
		err := q.QueryRow(`SELECT note, at FROM memory_events
		                    WHERE memory_id = ?1 AND kind = ?2 AND note IS NOT NULL
		                      AND id > COALESCE((SELECT MAX(id) FROM memory_events
		                                          WHERE memory_id = ?1 AND kind = ?3), 0)
		                    ORDER BY id DESC LIMIT 1`, id, HistoryContradicted, HistoryVerified).Scan(&note, &at)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		when := nonNegative(at)
		c.Note, c.NotedAt = note, &when
		counts[id] = c
	}
	return nil
}

// away is how many of a memory's uses and verifications in the stats window
// were reported from another project than the one asking.
type away struct{ Uses, Verified int }

// awayOf reads, for each of ids, the uses and verifications reported from a
// project other than asked. A report with no project counts as one from here
// (every report before the column existed is that), and a global memory — one
// with no project of its own — has no "away": it holds wherever it is used.
// Projects are compared as paths, which SQL cannot do, so the reports come
// back grouped by project and are compared here.
func awayOf(q queryer, ids []int64, now uint64, asked *string, owners map[int64]*string) (map[int64]away, error) {
	out := make(map[int64]away)
	if len(ids) == 0 || asked == nil || NormalizeProject(*asked) == "" {
		return out, nil
	}
	args := []any{int64(now) - statsWindowDays*86400, HistoryUsed, HistoryVerified}
	marks := make([]string, len(ids))
	for i, id := range ids {
		args = append(args, id)
		marks[i] = "?" + strconv.Itoa(len(args))
	}
	rows, err := q.Query(`SELECT memory_id, project, kind, COUNT(*) FROM memory_events
                           WHERE at >= ?1 AND kind IN (?2, ?3) AND project IS NOT NULL
                             AND memory_id IN (`+strings.Join(marks, ", ")+`)
                           GROUP BY memory_id, project, kind`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id      int64
			project string
			kind    string
			n       int
		)
		if err := rows.Scan(&id, &project, &kind, &n); err != nil {
			return nil, err
		}
		if owners[id] == nil || SameProject(project, *asked) {
			continue
		}
		a := out[id]
		// A verification is a use as well (see [useKinds]).
		a.Uses += n
		if kind == HistoryVerified {
			a.Verified += n
		}
		out[id] = a
	}
	return out, rows.Err()
}

// daysUnused is how long a memory has gone without a use: since its last
// use, or since it was written when it never was.
func daysUnused(r Record, counts Counts, now uint64) float64 {
	since := r.CreatedAt
	if counts.LastUsed != nil {
		since = max(since, *counts.LastUsed)
	}
	if now <= since {
		return 0
	}
	return float64(now-since) / 86400
}

// eventRetentionDays is how long a return from a search is kept; a memory's
// latest use is kept regardless, since decay runs from it.
const eventRetentionDays = 180

// Command log query text is more sensitive than its counters, so it expires
// sooner. The row itself stays long enough to see usage trends; after a year it
// is no longer useful for a local memory.
const (
	commandQueryRetentionDays = 90
	commandLogRetentionDays   = 365
)

// Prune drops returns from a search older than eventRetentionDays, but never a
// memory's latest use. Cheap; a write runs it, which is rare, and nothing has
// to ask for it.
func (s *Store) Prune() error {
	now := int64(s.now())
	cut := now - eventRetentionDays*86400
	queryCut := now - commandQueryRetentionDays*86400
	logCut := now - commandLogRetentionDays*86400
	return s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM memory_events
                            WHERE at < ?1 AND kind = ?2
                              AND id NOT IN (SELECT id FROM (
                                  SELECT id, ROW_NUMBER() OVER (PARTITION BY memory_id ORDER BY at DESC) AS n
                                    FROM memory_events WHERE kind IN (?3, ?4)) WHERE n = 1)`,
			cut, HistoryHit, liveKinds[0], liveKinds[1]); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE command_log SET query = NULL WHERE at < ?1 AND query IS NOT NULL`, queryCut); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM command_log WHERE at < ?1`, logCut)
		return err
	})
}
