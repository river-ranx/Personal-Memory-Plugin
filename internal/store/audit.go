package store

import (
	"encoding/json"
	"sort"
	"strings"
)

// AuditReport is a read-only summary of what the command log says about recall
// quality. It deliberately contains counters and ids, not the full log.
type AuditReport struct {
	Since, Until      uint64
	Commands          map[string]int
	Outcomes          map[string]int
	Searches          int
	EmptySearches     int
	NoStrongSearches  int
	SearchHits        int
	Matched           int
	Relevant          int
	FirstWithMemory   int
	CrossProjectFirst int
	DistinctReturned  int
	DistinctConfirmed int
	TopUnused         []AuditMemory
	// Standing are the memories searches still return although found wrong and
	// not verified or replaced since, whenever that was.
	Standing []AuditMemory
}

// AuditMemory is a memory a report names: a frequently returned one not
// reported as used or verified during the audit window, with how often it was
// returned, or one with a standing contradiction, with what was found.
type AuditMemory struct {
	ID      int64
	Returns int
	Kind    string
	Content string
	Project *string
	Note    string
}

// Audit summarizes command_log and memory_events over the last days. It is
// intentionally read-only and uses the same project relation as search.
func (s *Store) Audit(days int, project *string) (AuditReport, error) {
	if days <= 0 {
		days = 30
	}
	if days > 3650 {
		days = 3650
	}
	until := s.now()
	since := int64(until) - int64(days*86400)
	report := AuditReport{
		Since: uint64(max(since, 0)), Until: until,
		Commands: map[string]int{}, Outcomes: map[string]int{},
	}

	rows, err := s.db.Query(`SELECT COALESCE(project,''), command, ids, ok, COALESCE(outcome,''), matched, relevant
                              FROM command_log WHERE at >= ?1 ORDER BY id`, since)
	if err != nil {
		return report, err
	}
	type logRow struct {
		project, command, outcome string
		ids                       string
		ok, matched, relevant     int
	}
	var logs []logRow
	for rows.Next() {
		var r logRow
		if err := rows.Scan(&r.project, &r.command, &r.ids, &r.ok, &r.outcome, &r.matched, &r.relevant); err != nil {
			rows.Close()
			return report, err
		}
		logs = append(logs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return report, err
	}

	owners := map[int64]*string{}
	kinds := map[int64]string{}
	contents := map[int64]string{}
	memRows, err := s.db.Query(`SELECT id, COALESCE(project, ''), kind, content FROM memories`)
	if err != nil {
		return report, err
	}
	for memRows.Next() {
		var id int64
		var owner, kind, content string
		if err := memRows.Scan(&id, &owner, &kind, &content); err != nil {
			memRows.Close()
			return report, err
		}
		if owner != "" {
			o := owner
			owners[id] = &o
		}
		kinds[id], contents[id] = kind, content
	}
	memRows.Close()
	if err := memRows.Err(); err != nil {
		return report, err
	}

	returned := map[int64]int{}
	for _, r := range logs {
		if project == nil && isTemporaryProject(r.project) {
			continue
		}
		if project != nil && r.project != "" && !SameProject(r.project, *project) {
			continue
		}
		report.Commands[r.command]++
		outcome := r.outcome
		if outcome == "" {
			if r.ok == 1 {
				outcome = "ok"
			} else {
				outcome = "failed"
			}
		}
		report.Outcomes[outcome]++
		var ids []int64
		if r.ids != "" {
			if err := json.Unmarshal([]byte(r.ids), &ids); err != nil {
				return report, err
			}
		}
		if r.command == "search" {
			report.Searches++
			report.Matched += r.matched
			report.Relevant += r.relevant
			if len(ids) == 0 {
				report.EmptySearches++
				if r.matched > 0 {
					report.NoStrongSearches++
				}
				continue
			}
			report.SearchHits++
			for _, id := range ids {
				returned[id]++
			}
			report.FirstWithMemory++
			if owner := owners[ids[0]]; owner != nil && r.project != "" && !SameProject(*owner, r.project) {
				report.CrossProjectFirst++
			}
		}
	}
	report.DistinctReturned = len(returned)

	uses := map[int64]int{}
	eventRows, err := s.db.Query(`SELECT memory_id, COUNT(*) FROM memory_events
                                  WHERE at >= ?1 AND kind IN (?2, ?3)
                                  GROUP BY memory_id`, since, HistoryUsed, HistoryVerified)
	if err != nil {
		return report, err
	}
	for eventRows.Next() {
		var id int64
		var n int
		if err := eventRows.Scan(&id, &n); err != nil {
			eventRows.Close()
			return report, err
		}
		uses[id] += n
	}
	eventRows.Close()
	if err := eventRows.Err(); err != nil {
		return report, err
	}
	for id, n := range returned {
		// Reported as used or verified, not merely confirmed: a confirm that
		// says a memory is wrong is no use of it.
		if uses[id] > 0 {
			report.DistinctConfirmed++
			continue
		}
		if contents[id] == "" {
			continue
		}
		report.TopUnused = append(report.TopUnused, AuditMemory{
			ID: id, Returns: n, Kind: kinds[id], Content: contents[id], Project: owners[id],
		})
	}
	sort.Slice(report.TopUnused, func(i, j int) bool {
		if report.TopUnused[i].Returns != report.TopUnused[j].Returns {
			return report.TopUnused[i].Returns > report.TopUnused[j].Returns
		}
		return report.TopUnused[i].ID < report.TopUnused[j].ID
	})
	if len(report.TopUnused) > 10 {
		report.TopUnused = report.TopUnused[:10]
	}
	report.Standing, err = s.standing(project)
	return report, err
}

// standing is the memories in use with a contradiction no verification has
// answered, oldest first: of project and global ones when one is named.
func (s *Store) standing(project *string) ([]AuditMemory, error) {
	rows, err := s.db.Query(`SELECT `+recordColumns+` FROM memories m
	          WHERE m.state = 'active' AND NOT `+replaced+`
	            AND EXISTS (SELECT 1 FROM memory_events e WHERE e.memory_id = m.id AND e.kind = ?1
	                         AND e.id > COALESCE((SELECT MAX(v.id) FROM memory_events v
	                                               WHERE v.memory_id = m.id AND v.kind = ?2), 0))
	          ORDER BY m.id`, HistoryContradicted, HistoryVerified)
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
		if project != nil && r.Project != nil && !SameProject(*r.Project, *project) {
			continue
		}
		records = append(records, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	hits, err := withCounts(s.db, records, s.now())
	if err != nil {
		return nil, err
	}
	out := make([]AuditMemory, len(hits))
	for i, h := range hits {
		out[i] = AuditMemory{ID: h.ID, Kind: h.Kind, Content: h.Content, Project: h.Project, Note: h.Note}
	}
	return out, nil
}

func isTemporaryProject(project string) bool {
	project = NormalizeProject(project)
	return project == "/tmp" || strings.HasPrefix(project, "/tmp/") ||
		project == "/private/tmp" || strings.HasPrefix(project, "/private/tmp/")
}
