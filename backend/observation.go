package main

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	activeFileLine = regexp.MustCompile(`(?i)^(?:[-*]\s+)?(?:\[ \]\s+|(?:TODO|BLOCKED):\s+)\S`)
	blockerLine    = regexp.MustCompile(`(?mi)^\s*(?:[-*]\s+)?(?:\[ \]\s+)?BLOCKED:\s+\S`)
)

func trialSourceSignals(ctx context.Context, tx pgx.Tx, owner string, s proactiveSource, now time.Time, signal proactiveSignal) ([]proactiveSignal, error) {
	if s.provider == "files" || s.provider == "github" {
		expires := s.At.AddDate(0, 0, 30)
		if !expires.After(now) {
			return nil, nil
		}
		signal.expires = &expires
	}
	switch s.provider {
	case "files":
		if s.Kind != "local_file" || s.Meta.FileType == "code" || s.Meta.FileType == "json" {
			return nil, nil
		}
		for _, line := range importEvidenceLines(s.Body) {
			line = strings.TrimSpace(line)
			if !activeFileLine.MatchString(line) {
				continue
			}
			signal.key = "file:" + s.connection + ":" + s.remote
			signal.reason, signal.confidence = "file_note", 80
			if blockerLine.MatchString(line) {
				signal.reason, signal.confidence = "file_blocker", 90
			}
			signal.due = dueDate(line, s.At, now.Location().String())
			if ref := issueReference.FindStringSubmatch(line); ref != nil && validRepo(ref[1]) {
				repo, number := strings.ToLower(ref[1]), ref[3]
				var closed bool
				err := tx.QueryRow(ctx, `SELECT coalesce((SELECT id::text FROM tasks WHERE owner=$1 AND dedup_key=$2),''),
 EXISTS(SELECT 1 FROM sources issue JOIN connections c ON (c.owner,c.id)=(issue.owner,issue.connection)
 JOIN proactive_monitor m ON m.owner=issue.owner AND m.config->'sources' ? c.provider
 WHERE issue.owner=$1 AND c.status='connected' AND c.provider='github' AND NOT issue.suppressed AND issue.kind IN('issue','pull')
 AND lower(issue.metadata->>'Repository')=$3 AND issue.metadata->>'Number'=$4 AND issue.metadata->>'State'='closed')`,
					owner, "github:"+repo+"#"+number, repo, number).Scan(&signal.task, &closed)
				if err != nil {
					return nil, err
				}
				if closed {
					return nil, nil
				}
			}
			// shortcut: one explicit item per file section, expand when owner feedback identifies material misses.
			return []proactiveSignal{signal}, nil
		}
		return nil, nil
	case "calendar":
		if len(s.Meta.Recurrence) > 0 {
			return nil, nil
		}
	}
	signals, err := baseProactiveSignals(ctx, tx, owner, s, now, signal, true)
	if err != nil {
		return nil, err
	}
	if s.provider == "github" && blockerLine.MatchString(s.Title+"\n"+s.Body) {
		for i := range signals {
			signals[i].reason = "github_blocker"
		}
	}
	if s.provider == "calendar" && s.scheduleChangedAt != nil &&
		(s.Meta.State == "confirmed" || s.Meta.State == "tentative") {
		if start, err := time.Parse(time.RFC3339, s.Meta.Start); err == nil && start.After(now) {
			expires := s.scheduleChangedAt.AddDate(0, 0, 7)
			signal.key = "calendar:moved:" + s.connection + ":" + s.remote
			signal.reason, signal.confidence = "calendar_moved", 90
			signal.due, signal.expires = &start, &expires
			signals = append(signals, signal)
		}
	}
	return signals, nil
}
