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
	Enabled          bool     `json:"enabled"`
	Sources          []string `json:"sources"`
	Minutes          int      `json:"minutes"`
	QuietStart       string   `json:"quietStart"`
	QuietEnd         string   `json:"quietEnd"`
	DailyLimit       int      `json:"dailyLimit"`
	Confidence       int      `json:"confidence"`
	Prepare          bool     `json:"prepare"` // Legacy opt-in for Gmail acknowledgments.
	Mode             string   `json:"mode"`
	ProposalLimit    int      `json:"proposalLimit"`
	PerScanLimit     int      `json:"perScanLimit"`
	AttemptLimit     int      `json:"attemptLimit"`
	Notifications    bool     `json:"notifications"`
	ObservationTrial bool     `json:"observationTrial"`
	ObservationBatch int      `json:"observationBatch"`
	PersonalizeHome  bool     `json:"personalizeHome,omitempty"`
}

var proactiveProviders = []string{"gmail", "github", "calendar", "files", "tasks"}

func defaultProactive() proactiveConfig {
	return proactiveConfig{Sources: []string{}, Minutes: 60, QuietStart: "21:00", QuietEnd: "08:00", DailyLimit: 3, Confidence: 75, Mode: "observe", ProposalLimit: 2, PerScanLimit: 2, AttemptLimit: 2, ObservationBatch: 100}
}

func (p proactiveConfig) valid() bool {
	if p.Minutes < 5 || p.Minutes > 1440 || p.DailyLimit < 1 || p.DailyLimit > 20 || p.Confidence < 1 || p.Confidence > 100 ||
		(p.ObservationTrial && (p.Prepare || p.Mode != "observe")) || p.ObservationBatch < 10 || p.ObservationBatch > 200 ||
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
   OR coalesce(proactive_monitor.config->>'observationTrial','false')<>excluded.config->>'observationTrial'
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
	expires                                                         *time.Time
}

type proactiveSource struct {
	source
	provider, hash, remote, connection string
	scheduleChangedAt                  *time.Time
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
	defer tx.Rollback(context.WithoutCancel(ctx))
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
	limit := 200
	if p.ObservationTrial {
		limit = p.ObservationBatch
		scanCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ctx = scanCtx
	}
	// Take the newest record for each source in a bounded cursor window. Sync and import
	// use the same owner lock, so an older event cannot commit behind this cursor.
	var next int64
	var batchSize int
	rows, err := tx.Query(ctx, `WITH batch AS MATERIALIZED (
 SELECT id,source,content_hash FROM source_events WHERE owner=$1 AND id>$2
 AND ($2>0 OR created_at>=now()-interval '7 days') ORDER BY id LIMIT $3
 ), checkpoint AS (SELECT coalesce(max(id),$2) AS next,count(*) AS size FROM batch),
 newest AS (SELECT DISTINCT ON (source) source,content_hash,id FROM batch ORDER BY source,id DESC),
 selected AS (
 SELECT e.id,s.id AS source,s.kind,s.title,s.body,s.occurred_at,s.metadata,s.content_hash,c.provider,
        s.remote_id,s.connection,s.schedule_changed_at
 FROM newest e JOIN sources s ON s.owner=$1 AND s.id=e.source AND s.content_hash=e.content_hash AND NOT s.suppressed
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection) AND c.status='connected'
 WHERE c.provider=ANY($4)
 )
 SELECT checkpoint.next,checkpoint.size,coalesce(s.source::text,''),coalesce(s.kind,''),coalesce(s.title,''),
 coalesce(s.body,''),coalesce(s.occurred_at,now()),coalesce(s.metadata,'{}'),coalesce(s.content_hash,''),
 coalesce(s.provider,''),coalesce(s.remote_id,''),coalesce(s.connection::text,''),s.schedule_changed_at
 FROM checkpoint LEFT JOIN selected s ON true ORDER BY s.id`, j.owner, cursor, limit, p.Sources)
	if err != nil {
		return err
	}
	sources, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (proactiveSource, error) {
		var s proactiveSource
		var meta []byte
		err := row.Scan(&next, &batchSize, &s.ID, &s.Kind, &s.Title, &s.Body, &s.At, &meta, &s.hash, &s.provider,
			&s.remote, &s.connection, &s.scheduleChangedAt)
		if err == nil {
			err = json.Unmarshal(meta, &s.Meta)
		}
		return s, err
	})
	if err != nil {
		return err
	}
	duplicates, inspected, inspectedBytes := 0, 0, 0
	for _, s := range sources {
		if s.ID == "" {
			continue
		}
		inspected++
		inspectedBytes += len(s.Title) + len(s.Body)
		signals, err := proactiveSourceSignals(ctx, tx, j.owner, s, now, p.ObservationTrial)
		if err != nil {
			return err
		}
		for _, signal := range signals {
			tag, err := tx.Exec(ctx, `INSERT INTO proactive_suggestions(owner,key,provider,source,related,task,source_hash,related_hash,reason,confidence,due_at,observed_at,observation_trial,expires_at)
 VALUES($1,$2,$3,$4,nullif($5,'')::uuid,nullif($6,'')::uuid,$7,$8,$9,$10,$11,$12,$13,$14)
 ON CONFLICT(owner,key) DO UPDATE SET source=excluded.source,related=excluded.related,task=excluded.task,source_hash=excluded.source_hash,
 related_hash=excluded.related_hash,reason=excluded.reason,confidence=excluded.confidence,due_at=excluded.due_at,
 observed_at=excluded.observed_at,expires_at=excluded.expires_at
 WHERE proactive_suggestions.dismissed_at IS NULL AND (excluded.observation_trial OR proactive_suggestions.accepted_at IS NULL)
 AND (excluded.observed_at,excluded.source)>=(proactive_suggestions.observed_at,coalesce(proactive_suggestions.source,excluded.source))
 AND (proactive_suggestions.source,proactive_suggestions.related,proactive_suggestions.source_hash,proactive_suggestions.related_hash,proactive_suggestions.reason,proactive_suggestions.task)
 IS DISTINCT FROM (excluded.source,excluded.related,excluded.source_hash,excluded.related_hash,excluded.reason,excluded.task)`, j.owner,
				digest([]byte(signal.key)), signal.provider, signal.source, signal.related, signal.task, signal.hash,
				signal.relatedHash, signal.reason, signal.confidence, signal.due, signal.observed, p.ObservationTrial, signal.expires)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				duplicates++
			}
		}
	}
	if slices.Contains(p.Sources, "tasks") {
		if err = recordProactiveTasks(ctx, tx, j.owner, p.Sources, p.ObservationTrial); err != nil {
			return err
		}
	}
	if !p.quiet(now) {
		midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		if err = promoteProactive(ctx, tx, j.owner, midnight, p.DailyLimit); err != nil {
			return err
		}
		if !p.ObservationTrial && (p.Prepare || p.Mode == "prepare") {
			if err = a.prepareProactiveWork(ctx, tx, j.owner, p, now, midnight); err != nil {
				return err
			}
		}
	}
	minutes := p.Minutes
	if batchSize == limit {
		minutes = 0
		if p.ObservationTrial {
			minutes = 1
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE proactive_monitor SET cursor=$2,next_scan=now()+$3*interval '1 minute',
 last_scan=now(),inspected=inspected+$4,duplicates=duplicates+$5,processing_ms=processing_ms+$6,scans=scans+1,
 trial_scans=trial_scans+CASE WHEN $9 THEN 1 ELSE 0 END,
 trial_inspected=trial_inspected+CASE WHEN $9 THEN $4 ELSE 0 END,
 trial_bytes=trial_bytes+CASE WHEN $9 THEN $10 ELSE 0 END,
 trial_duplicates=trial_duplicates+CASE WHEN $9 THEN $5 ELSE 0 END,
 trial_processing_ms=trial_processing_ms+CASE WHEN $9 THEN $6 ELSE 0 END,
 trial_max_ms=greatest(trial_max_ms,CASE WHEN $9 THEN $6 ELSE 0 END)
 WHERE owner=$1 AND EXISTS(SELECT 1 FROM jobs WHERE id=$7 AND lease_token=$8 AND active AND lease_until>clock_timestamp())`,
		j.owner, next, minutes, inspected, duplicates, time.Since(start).Milliseconds(), j.id, j.lease, p.ObservationTrial, inspectedBytes)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("monitor lease expired")
	}
	return tx.Commit(ctx)
}

func proactiveSourceSignals(ctx context.Context, tx pgx.Tx, owner string, s proactiveSource, now time.Time, trial bool) ([]proactiveSignal, error) {
	p := proactiveSignal{key: s.provider + ":" + s.ID, provider: s.provider, source: s.ID, hash: s.hash, observed: now}
	if trial {
		signals, err := trialSourceSignals(ctx, tx, owner, s, now, p)
		for i := range signals {
			signals[i].key = "trial:" + signals[i].key
		}
		return signals, err
	}
	return baseProactiveSignals(ctx, tx, owner, s, now, p, false)
}

func baseProactiveSignals(ctx context.Context, tx pgx.Tx, owner string, s proactiveSource, now time.Time, p proactiveSignal, trial bool) ([]proactiveSignal, error) {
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
			if trial {
				p.key = "gmail:thread:" + s.connection + ":" + s.Meta.Thread
			}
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
			if trial {
				deadline.key = "calendar:deadline:" + s.connection + ":" + s.remote
			}
			signals = append(signals, deadline)
		}
		end, err := time.Parse(time.RFC3339, s.Meta.End)
		if err != nil || !end.After(now) || !end.After(start) || s.Meta.CalendarFree {
			return signals, nil
		}
		rows, err := tx.Query(ctx, `SELECT s.id,s.title,s.metadata,s.content_hash,s.remote_id,s.connection FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.owner=$1 AND s.kind='event' AND NOT s.suppressed AND s.id<>$2 AND c.provider='calendar' AND c.status='connected'
 AND s.occurred_at BETWEEN $3::timestamptz-interval '2 days' AND $4
 AND (NOT $5 OR coalesce(jsonb_array_length(nullif(s.metadata->'Recurrence','null')),0)=0)
 AND s.metadata->>'State' IN('confirmed','tentative') AND coalesce(s.metadata->>'CalendarFree','false')<>'true' ORDER BY s.occurred_at,s.id LIMIT 250`,
			owner, s.ID, start, end, trial)
		if err != nil {
			return nil, err
		}
		// shortcut: bound timed overlap checks to nearby events. Extend the interval index if long events or very dense calendars need coverage.
		overlaps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (proactiveSource, error) {
			var other proactiveSource
			var raw []byte
			err := row.Scan(&other.ID, &other.Title, &raw, &other.hash, &other.remote, &other.connection)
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
			if trial {
				pair := []string{s.connection + ":" + s.remote, other.connection + ":" + other.remote}
				slices.Sort(pair)
				conflict.key = "calendar:conflict:" + strings.Join(pair, "|")
			}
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
