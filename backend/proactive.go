package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type proactiveConfig struct {
	Enabled       bool     `json:"enabled"`
	Sources       []string `json:"sources"`
	Minutes       int      `json:"minutes"`
	QuietStart    string   `json:"quietStart"`
	QuietEnd      string   `json:"quietEnd"`
	DailyLimit    int      `json:"dailyLimit"`
	Confidence    int      `json:"confidence"`
	Prepare       bool     `json:"prepare"` // Legacy opt-in for Gmail acknowledgments.
	Mode          string   `json:"mode"`
	ProposalLimit int      `json:"proposalLimit"`
	PerScanLimit  int      `json:"perScanLimit"`
	AttemptLimit  int      `json:"attemptLimit"`
	Notifications bool     `json:"notifications"`
}

var proactiveProviders = []string{"gmail", "github", "calendar", "files", "tasks"}

func defaultProactive() proactiveConfig {
	return proactiveConfig{Sources: []string{}, Minutes: 60, QuietStart: "21:00", QuietEnd: "08:00", DailyLimit: 3, Confidence: 75, Mode: "observe", ProposalLimit: 2, PerScanLimit: 2, AttemptLimit: 2}
}

func (p proactiveConfig) valid() bool {
	if p.Minutes < 5 || p.Minutes > 1440 || p.DailyLimit < 1 || p.DailyLimit > 20 || p.Confidence < 1 || p.Confidence > 100 ||
		(p.Mode != "observe" && p.Mode != "prepare") || p.ProposalLimit < 1 || p.ProposalLimit > 5 ||
		p.PerScanLimit < 1 || p.PerScanLimit > 3 || p.AttemptLimit < 1 || p.AttemptLimit > 3 ||
		p.Enabled && len(p.Sources) == 0 || len(p.Sources) > len(proactiveProviders) {
		return false
	}
	if (p.QuietStart == "") != (p.QuietEnd == "") {
		return false
	}
	for _, value := range []string{p.QuietStart, p.QuietEnd} {
		if value != "" {
			if clock, err := time.Parse("15:04", value); err != nil || clock.Format("15:04") != value {
				return false
			}
		}
	}
	for i, provider := range p.Sources {
		if !slices.Contains(proactiveProviders, provider) || slices.Contains(p.Sources[:i], provider) {
			return false
		}
	}
	return true
}

func (p proactiveConfig) quiet(now time.Time) bool {
	hm := now.Format("15:04")
	if p.QuietStart > p.QuietEnd {
		return hm >= p.QuietStart || hm < p.QuietEnd
	}
	return hm >= p.QuietStart && hm < p.QuietEnd
}

func (a *app) proactiveSettings(w http.ResponseWriter, r *http.Request) {
	ctx, owner := r.Context(), uid(r)
	p := defaultProactive()
	if r.Method == "GET" {
		var raw []byte
		err := a.db.QueryRow(ctx, "SELECT config FROM proactive_monitor WHERE owner=$1", owner).Scan(&raw)
		if err == nil {
			err = json.Unmarshal(raw, &p)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			internal(w, err)
			return
		}
		encode(w, 200, p)
		return
	}
	if !decode(w, r, &p) {
		return
	}
	if !p.valid() {
		fail(w, 400, "Choose valid monitoring settings and at least one source when enabled")
		return
	}
	if p.Sources == nil {
		p.Sources = []string{}
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err == nil {
		raw, _ := json.Marshal(p)
		_, err = tx.Exec(ctx, `INSERT INTO proactive_monitor(owner,config) VALUES($1,$2)
 ON CONFLICT(owner) DO UPDATE SET config=excluded.config,next_scan=now(),cursor=CASE
 WHEN proactive_monitor.config->'sources' IS DISTINCT FROM excluded.config->'sources'
   OR proactive_monitor.config->>'enabled' IS DISTINCT FROM excluded.config->>'enabled'
 THEN 0 ELSE proactive_monitor.cursor END`, owner, raw)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, p)
}

type proactiveSignal struct {
	key, provider, source, related, task, hash, relatedHash, reason string
	confidence                                                      int
	due                                                             *time.Time
	observed                                                        time.Time
}

type proactiveSource struct {
	source
	provider, hash string
}

var (
	fileAttention = regexp.MustCompile(`(?mi)^\s*(?:[-*]\s+)?(?:TODO|BLOCKED):[ \t]+\S[^\r\n]*`)
	calendarDue   = regexp.MustCompile(`(?i)^deadline:\s+\S`)
)

func (a *app) scanProactive(ctx context.Context, j job) error {
	start := time.Now()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, j.owner); err != nil {
		return err
	}
	var raw []byte
	var zone string
	var cursor int64
	err = tx.QueryRow(ctx, `SELECT m.config,coalesce(u.settings->>'timezone','America/Los_Angeles'),m.cursor
 FROM proactive_monitor m JOIN users u ON u.id=m.owner WHERE m.owner=$1 AND m.config->>'enabled'='true'
 AND m.next_scan<=now() AND EXISTS(SELECT 1 FROM jobs WHERE id=$2 AND lease_token=$3 AND active AND lease_until>now())`,
		j.owner, j.id, j.lease).Scan(&raw, &zone, &cursor)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	p := defaultProactive()
	if err = json.Unmarshal(raw, &p); err != nil {
		return err
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return err
	}
	now := start.In(loc)
	// Take the newest record for each source in a bounded cursor window. Sync and import
	// use the same owner lock, so an older event cannot commit behind this cursor.
	var next int64
	var batchSize int
	err = tx.QueryRow(ctx, `SELECT coalesce(max(id),$2),count(*) FROM (
 SELECT id FROM source_events WHERE owner=$1 AND id>$2
 AND ($2>0 OR created_at>=now()-interval '7 days') ORDER BY id LIMIT 200
 ) batch`, j.owner, cursor).Scan(&next, &batchSize)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT s.id,s.kind,s.title,s.body,s.occurred_at,s.metadata,s.content_hash,c.provider
 FROM (SELECT DISTINCT ON (source) source,content_hash,id FROM source_events
 WHERE owner=$1 AND id>$2 AND id<=$3 ORDER BY source,id DESC) e
 JOIN sources s ON s.owner=$1 AND s.id=e.source AND s.content_hash=e.content_hash AND NOT s.suppressed
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection) AND c.status='connected'
 WHERE c.provider=ANY($4) AND ($2>0 OR e.id IN (SELECT id FROM source_events WHERE owner=$1 AND id<=$3 AND created_at>=now()-interval '7 days'))
 ORDER BY e.id`, j.owner, cursor, next, p.Sources)
	if err != nil {
		return err
	}
	sources, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (proactiveSource, error) {
		var s proactiveSource
		var meta []byte
		err := row.Scan(&s.ID, &s.Kind, &s.Title, &s.Body, &s.At, &meta, &s.hash, &s.provider)
		if err == nil {
			err = json.Unmarshal(meta, &s.Meta)
		}
		return s, err
	})
	if err != nil {
		return err
	}
	duplicates := 0
	for _, s := range sources {
		signals, err := proactiveSourceSignals(ctx, tx, j.owner, s, now)
		if err != nil {
			return err
		}
		for _, signal := range signals {
			tag, err := tx.Exec(ctx, `INSERT INTO proactive_suggestions(owner,key,provider,source,related,task,source_hash,related_hash,reason,confidence,due_at,observed_at)
 VALUES($1,$2,$3,$4,nullif($5,'')::uuid,nullif($6,'')::uuid,$7,$8,$9,$10,$11,$12)
 ON CONFLICT(owner,key) DO UPDATE SET source=excluded.source,related=excluded.related,task=excluded.task,source_hash=excluded.source_hash,
 related_hash=excluded.related_hash,reason=excluded.reason,confidence=excluded.confidence,due_at=excluded.due_at,observed_at=excluded.observed_at
 WHERE proactive_suggestions.dismissed_at IS NULL AND proactive_suggestions.accepted_at IS NULL
 AND (excluded.observed_at,excluded.source)>=(proactive_suggestions.observed_at,coalesce(proactive_suggestions.source,excluded.source))
 AND (proactive_suggestions.source_hash,proactive_suggestions.related_hash,proactive_suggestions.reason,proactive_suggestions.task)
 IS DISTINCT FROM (excluded.source_hash,excluded.related_hash,excluded.reason,excluded.task)`, j.owner,
				digest([]byte(signal.key)), signal.provider, signal.source, signal.related, signal.task, signal.hash,
				signal.relatedHash, signal.reason, signal.confidence, signal.due, signal.observed)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				duplicates++
			}
		}
	}
	if slices.Contains(p.Sources, "tasks") {
		if err = recordProactiveTasks(ctx, tx, j.owner, p.Sources); err != nil {
			return err
		}
	}
	if !p.quiet(now) {
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		if err = promoteProactive(ctx, tx, j.owner, midnight, p.DailyLimit); err != nil {
			return err
		}
		if p.Prepare || p.Mode == "prepare" {
			if err = a.prepareProactiveWork(ctx, tx, j.owner, p, now, midnight); err != nil {
				return err
			}
		}
	}
	minutes := p.Minutes
	if batchSize == 200 {
		minutes = 0
	}
	tag, err := tx.Exec(ctx, `UPDATE proactive_monitor SET cursor=$2,next_scan=now()+$3*interval '1 minute',
 last_scan=now(),inspected=inspected+$4,duplicates=duplicates+$5,processing_ms=processing_ms+$6,scans=scans+1
 WHERE owner=$1 AND EXISTS(SELECT 1 FROM jobs WHERE id=$7 AND lease_token=$8 AND active AND lease_until>clock_timestamp())`,
		j.owner, next, minutes, len(sources), duplicates, time.Since(start).Milliseconds(), j.id, j.lease)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("monitor lease expired")
	}
	return tx.Commit(ctx)
}

func proactiveSourceSignals(ctx context.Context, tx pgx.Tx, owner string, s proactiveSource, now time.Time) ([]proactiveSignal, error) {
	p := proactiveSignal{key: s.provider + ":" + s.ID, provider: s.provider, source: s.ID, hash: s.hash, observed: now}
	switch s.provider {
	case "gmail", "github":
		if s.provider == "gmail" && (s.At.Before(now.AddDate(0, 0, -7)) || s.Meta.Answered) ||
			s.provider == "github" && s.Meta.State != "open" {
			return nil, nil
		}
		if s.provider == "gmail" {
			p.observed = s.At
		}
		if s.provider == "github" && (!s.Meta.Assigned && !s.Meta.Review || s.Meta.Number == "" || s.Meta.Repository == "") {
			return nil, nil
		}
		c := discover(s.source, now.Location().String())
		if c == nil || c.status == "completed" {
			return nil, nil
		}
		p.confidence = int(c.confidence*100 + .5)
		key := c.key
		if s.provider == "gmail" {
			body := s.Body
			if quote := quotedMail.FindStringIndex(body); quote != nil {
				body = body[:quote[0]]
			}
			switch {
			case c.status == "waiting":
				p.reason = "mail_followup"
				p.confidence = 78
			case s.Meta.Outbound:
				p.reason = "mail_commitment"
				p.due = dueDate(mailPromise.FindString(body), s.At, now.Location().String())
			default:
				p.reason = "mail_reply"
				p.due = dueDate(mailRequest.FindString(body), s.At, now.Location().String())
				p.confidence = max(p.confidence, 80)
			}
			if p.due != nil && p.due.Before(now.AddDate(0, 0, -2)) {
				return nil, nil
			}
		} else {
			p.reason = "github_attention"
		}
		p.key = s.provider + ":" + key
		if s.provider == "gmail" && s.Meta.Thread != "" && !strings.HasPrefix(key, "github:") {
			p.key = "gmail:thread:" + s.Meta.Thread
		}
		err := tx.QueryRow(ctx, `SELECT coalesce((SELECT id::text FROM tasks WHERE owner=$1 AND dedup_key=$2),'')`, owner, key).Scan(&p.task)
		if err != nil {
			return nil, err
		}
	case "files":
		if s.Kind != "local_file" || !fileAttention.MatchString(s.Body) {
			return nil, nil
		}
		p.reason, p.confidence = "file_note", 80
		if s.Meta.FilePath != "" {
			p.key = "file:" + s.Meta.FilePath + ":" + digest([]byte(fileAttention.FindString(s.Body)))
		}
	case "calendar":
		if s.Kind != "event" || s.Meta.State != "confirmed" && s.Meta.State != "tentative" {
			return nil, nil
		}
		start, err := time.Parse(time.RFC3339, s.Meta.Start)
		if err != nil {
			start, err = time.ParseInLocation("2006-01-02", s.Meta.Start, now.Location())
		}
		if err != nil {
			return nil, nil
		}
		p.due = &start
		var signals []proactiveSignal
		if !start.Before(now) && calendarDue.MatchString(s.Title) {
			deadline := p
			deadline.reason, deadline.confidence = "calendar_deadline", 95
			signals = append(signals, deadline)
		}
		end, err := time.Parse(time.RFC3339, s.Meta.End)
		if err != nil || !end.After(now) || !end.After(start) || s.Meta.CalendarFree {
			return signals, nil
		}
		rows, err := tx.Query(ctx, `SELECT s.id,s.title,s.metadata,s.content_hash FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.owner=$1 AND s.kind='event' AND NOT s.suppressed AND s.id<>$2 AND c.provider='calendar' AND c.status='connected'
 AND s.occurred_at BETWEEN $3::timestamptz-interval '2 days' AND $4
 AND s.metadata->>'State' IN('confirmed','tentative') AND coalesce(s.metadata->>'CalendarFree','false')<>'true' ORDER BY s.occurred_at,s.id LIMIT 250`,
			owner, s.ID, start, end)
		if err != nil {
			return nil, err
		}
		// shortcut: bound timed overlap checks to nearby events. Extend the interval index if long events or very dense calendars need coverage.
		overlaps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (proactiveSource, error) {
			var other proactiveSource
			var raw []byte
			err := row.Scan(&other.ID, &other.Title, &raw, &other.hash)
			if err == nil {
				err = json.Unmarshal(raw, &other.Meta)
			}
			return other, err
		})
		if err != nil {
			return nil, err
		}
		for _, other := range overlaps {
			otherStart, errStart := time.Parse(time.RFC3339, other.Meta.Start)
			otherEnd, errEnd := time.Parse(time.RFC3339, other.Meta.End)
			if errStart != nil || errEnd != nil || !otherEnd.After(otherStart) || !otherStart.Before(end) || !start.Before(otherEnd) ||
				s.Title == other.Title && start.Equal(otherStart) && end.Equal(otherEnd) {
				continue
			}
			conflict := p
			conflict.reason, conflict.confidence = "calendar_conflict", 90
			conflict.related, conflict.relatedHash = other.ID, other.hash
			if other.ID < s.ID {
				conflict.source, conflict.related = other.ID, s.ID
				conflict.hash, conflict.relatedHash = other.hash, s.hash
			}
			conflict.key = "calendar:conflict:" + conflict.source + ":" + conflict.related
			overlap := start
			if otherStart.After(overlap) {
				overlap = otherStart
			}
			conflict.due = &overlap
			signals = append(signals, conflict)
		}
		return signals, nil
	default:
		return nil, nil
	}
	return []proactiveSignal{p}, nil
}
