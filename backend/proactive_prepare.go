package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type preparationCandidate struct {
	id, title, sourceConnection, sourceAccount, key, documentRequest string
	plan                                                             workflowPlan
	evidence                                                         workflowContext
	due                                                              *time.Time
	mail                                                             bool
}

func proactiveTargetCalendar(c connection) (string, bool) {
	if !hasScope(c.Scopes, calendarWrite) {
		return "", false
	}
	if len(c.Config.Selected) == 0 || containsFold(c.Config.Selected, "primary") {
		return "primary", true
	}
	return c.Config.Selected[0], true
}

func (a *app) prepareProactiveWork(ctx context.Context, tx pgx.Tx, owner string, config proactiveConfig, now, midnight time.Time) error {
	var calendar connection
	if config.Mode == "prepare" && slices.Contains(config.Sources, "calendar") {
		var err error
		calendar, err = a.workflowConnection(ctx, owner, "calendar")
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, ok := proactiveTargetCalendar(calendar); !ok {
			calendar = connection{}
		}
	}
	var files connection
	if config.Mode == "prepare" && slices.Contains(config.Sources, "files") && filesOwner(owner) {
		var err error
		files, err = a.workflowConnection(ctx, owner, "files")
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	// Expire proposals for superseded source revisions without recording user rejection.
	if _, err := tx.Exec(ctx, `WITH obsolete AS (
 UPDATE workflows w SET expires_at=least(w.expires_at,now()) FROM proactive_current p
 WHERE (w.owner,w.id)=(p.owner,p.workflow) AND w.owner=$1 AND w.automatic
 AND w.approved_at IS NULL AND w.cancelled_at IS NULL AND NOT p.observation_trial
 AND w.source IS NOT NULL AND p.source IS NOT NULL AND (w.source,w.source_hash) IS DISTINCT FROM (p.source,p.source_hash)
 RETURNING w.id
 ), detached AS (
 UPDATE proactive_suggestions SET workflow=NULL WHERE owner=$1 AND workflow IN(SELECT id FROM obsolete)
 ), expired AS (
 UPDATE runs SET state='expired' WHERE owner=$1 AND state='approval' AND workflow IN(SELECT id FROM obsolete) RETURNING id
 ) INSERT INTO run_events(owner,run,stage,data)
 SELECT $1,id,'expired','{"reason":"Observation source changed"}'::jsonb FROM expired`, owner); err != nil {
		return err
	}
	// Bound work per scan and per day. The account lock serializes preparation with sync and approvals.
	rows, err := tx.Query(ctx, `WITH candidates AS (
 SELECT p.id,p.title,p.due_at,
 coalesce(s.id::text,'') AS source, p.source_hash, coalesce(s.title,'') AS source_title,
 coalesce(s.url,'') AS source_url,coalesce(s.metadata,'{}') AS metadata,coalesce(s.connection::text,'') AS source_connection,coalesce(c.account,'') AS source_account,
 coalesce(t.id::text,'') AS task,t.updated_at,coalesce(t.title,'') AS task_title,coalesce(t.project,'') AS project,
 CASE WHEN t.origin='manual' AND t.description LIKE 'Update file %' THEN t.description ELSE '' END AS document_request,
 p.reason='mail_reply' AS mail,
 concat_ws(':',p.source_hash,p.related_hash,t.updated_at,p.due_at,p.reason) AS evidence_key,
 prep.preparation_key,prep.preparation_attempts,p.confidence,p.observed_at,
 row_number() OVER(PARTITION BY CASE WHEN p.reason='mail_reply' AND nullif(s.metadata->>'Thread','') IS NOT NULL
 THEN s.connection::text||':'||(s.metadata->>'Thread') ELSE coalesce(p.task,p.id)::text END
 ORDER BY (p.reason='mail_reply') DESC,p.due_at NULLS LAST,p.confidence DESC,p.id) AS rank
 FROM proactive_current p JOIN proactive_suggestions prep USING(owner,id) LEFT JOIN sources s ON (s.owner,s.id)=(p.owner,p.source)
 LEFT JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN proactive_confirmed_tasks t ON (t.owner,t.id)=(p.owner,p.task) AND t.status IN('open','in_progress')
 WHERE p.owner=$1 AND NOT p.observation_trial AND p.workflow IS NULL AND (p.shown_at IS NOT NULL OR ($3 AND t.id IS NOT NULL AND EXISTS(
 SELECT 1 FROM proactive_current surfaced WHERE surfaced.owner=p.owner AND surfaced.task=p.task AND surfaced.shown_at IS NOT NULL)))
 AND (p.accepted_at IS NULL OR p.classification='confirmed')
 AND (
   p.reason='mail_reply' AND $2=ANY(regexp_split_to_array(c.scopes,'[ ,]+'))
      AND s.metadata->>'MessageID'<>'' AND (p.task IS NULL OR p.task_status IN('suggested','open','in_progress'))
   OR $8 AND p.provider='tasks' AND t.origin='manual' AND t.description LIKE 'Update file %'
   OR $7 AND p.due_at>$4 AND p.due_at<=$4+interval '7 days'
      AND (p.reason='task_due' AND t.id IS NOT NULL OR p.reason='calendar_deadline' AND s.metadata->>'State'='confirmed')
 )
 AND NOT EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(p.owner,p.task) AND dep.status<>'completed')
 AND NOT EXISTS(SELECT 1 FROM proactive_suggestions prior WHERE prior.owner=p.owner AND prior.task=p.task
 AND (prior.dismissed_at IS NOT NULL OR prior.snoozed_until>now()))
 AND NOT EXISTS(SELECT 1 FROM workflows w WHERE w.owner=p.owner AND (w.source=p.source OR w.task=p.task
   OR EXISTS(SELECT 1 FROM proactive_suggestions prior WHERE prior.owner=p.owner AND prior.task=p.task AND prior.workflow=w.id)
   OR p.reason='mail_reply' AND w.automatic AND w.approved_at IS NULL AND w.cancelled_at IS NULL AND w.expires_at>now()
      AND EXISTS(SELECT 1 FROM proactive_current prior JOIN runs ack ON (ack.owner,ack.workflow)=(prior.owner,prior.workflow)
      WHERE (prior.owner,prior.workflow)=(w.owner,w.id) AND w.source=prior.source AND w.source_hash=prior.source_hash
      AND ack.tool='email.draft' AND ack.connection=s.connection AND ack.payload->>'thread'=nullif(s.metadata->>'Thread','')))
   AND (NOT w.automatic OR w.approved_at IS NOT NULL OR w.cancelled_at IS NOT NULL OR w.expires_at>now()
   OR w.source IS NULL OR p.source IS NULL OR (w.source,w.source_hash) IS NOT DISTINCT FROM (p.source,p.source_hash)))
 )
 SELECT id,title,due_at,source,source_hash,source_title,source_url,metadata,source_connection,source_account,task,updated_at,task_title,project,document_request,mail,evidence_key
 FROM candidates WHERE rank=1 AND (preparation_attempts<$9 OR preparation_key<>evidence_key)
 ORDER BY due_at NULLS LAST,confidence DESC,observed_at DESC,id LIMIT least($10,greatest(0,
 $5-(SELECT count(*) FROM workflows WHERE owner=$1 AND automatic AND created_at>=$6)))`,
		owner, gmailCompose, config.Mode == "prepare", now, config.ProposalLimit, midnight, calendar.ID != "", files.ID != "", config.AttemptLimit, config.PerScanLimit)
	if err != nil {
		return err
	}
	candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (preparationCandidate, error) {
		var item preparationCandidate
		var raw []byte
		src := &item.evidence.Evidence
		task := &item.evidence.Task
		err := row.Scan(&item.id, &item.title, &item.due, &item.plan.Source, &item.plan.SourceHash, &src.Title,
			&src.URL, &raw, &item.sourceConnection, &item.sourceAccount, &item.plan.Task, &item.plan.TaskVersion, &task.Title, &task.Project, &item.documentRequest, &item.mail, &item.key)
		src.ID = item.plan.Source
		item.plan.Version = 1
		if err == nil {
			err = json.Unmarshal(raw, &src.Meta)
		}
		return item, err
	})
	if err != nil || len(candidates) == 0 {
		return err
	}
	for _, item := range candidates {
		started := time.Now()
		plan, evidence := item.plan, item.evidence
		var steps []preparedWorkflowStep
		plan.Goal = truncate("Set aside time for "+item.title, 200)
		evidence.Reason = "A confirmed task or explicitly labeled Calendar deadline is due soon."
		if item.mail {
			evidence.Evidence.Kind = "mail"
			evidence.Reason = "A recent inbound message explicitly requested action."
			plan.Goal = truncate("Acknowledge "+item.title, 200)
			step := workflowStepInput{Tool: "email.draft", Payload: action{Body: "Hi,\n\nThanks for your message.\n"}}
			step.Payload, err = a.prepareWorkflowStep(ctx, connection{ID: item.sourceConnection, Owner: owner, Provider: "gmail"}, settings{}, step, plan.Goal, evidence, "")
			if err == nil && step.Payload.Thread != "" {
				steps = append(steps, preparedWorkflowStep{Spec: step, Connection: item.sourceConnection, Account: item.sourceAccount})
			}
		}
		if item.documentRequest != "" && files.ID != "" {
			step, ok, err := prepareProactiveDocument(ctx, tx, files, item.documentRequest)
			if err != nil {
				return err
			}
			if ok {
				plan.Goal = truncate("Update "+item.title, 200)
				evidence.Reason = "You confirmed a task with an exact document path and replacement text."
				steps = append(steps, preparedWorkflowStep{Spec: step, Connection: files.ID, Account: files.Account})
			}
		}
		if item.documentRequest == "" && calendar.ID != "" && item.due != nil && item.due.Before(now.AddDate(0, 0, 7)) && (!item.mail || item.plan.Task != "" && len(steps) == 1) {
			step, available, err := a.prepareProactiveCalendar(ctx, tx, calendar, item, now)
			if err != nil {
				return err
			}
			if available {
				steps = append([]preparedWorkflowStep{{Spec: step, Connection: calendar.ID, Account: calendar.Account}}, steps...)
				if item.mail {
					plan.Goal = truncate("Reserve time and prepare a reply for "+item.title, 200)
					evidence.Reason = "A recent inbound request has a confirmed deadline. The work session has no guests."
				}
			}
		}
		current, err := workflowEvidenceCurrent(ctx, tx, owner, plan)
		if err != nil {
			return err
		}
		if !current {
			continue
		}
		if len(steps) == 0 {
			if _, err = tx.Exec(ctx, `UPDATE proactive_suggestions SET preparation_attempts=
 CASE WHEN preparation_key=$3 THEN preparation_attempts+1 ELSE 1 END,preparation_key=$3 WHERE owner=$1 AND id=$2`, owner, item.id, item.key); err != nil {
				return err
			}
			continue
		}
		zero := 0
		if _, err = storeWorkflow(ctx, tx, owner, &plan, evidence, steps, time.Since(started), 0, &zero); err != nil {
			return err
		}
		expires := now.Add(24 * time.Hour)
		if steps[0].Spec.Tool == "calendar.create" {
			start, _ := time.Parse(time.RFC3339, steps[0].Spec.Payload.Start)
			if start.Before(expires) {
				expires = start
			}
		}
		if _, err = tx.Exec(ctx, `UPDATE workflows SET expires_at=$3,automatic=true WHERE owner=$1 AND id=$2`, owner, plan.ID, expires); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE proactive_suggestions p SET workflow=$3 WHERE owner=$1 AND id=$2`, owner, item.id, plan.ID); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) prepareProactiveCalendar(ctx context.Context, tx pgx.Tx, c connection, item preparationCandidate, now time.Time) (workflowStepInput, bool, error) {
	step := workflowStepInput{Tool: "calendar.create"}
	calendar, ok := proactiveTargetCalendar(c)
	if !ok {
		return step, false, nil
	}
	start := now.Add(2 * time.Hour).Round(time.Hour)
	if start.Hour() < 9 || start.Hour() >= 17 || start.Day() != now.Day() {
		day := now
		if start.Day() != now.Day() || start.Hour() >= 17 {
			day = now.AddDate(0, 0, 1)
		}
		start = time.Date(day.Year(), day.Month(), day.Day(), 10, 0, 0, 0, now.Location())
	}
	if start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
		start = start.AddDate(0, 0, int(time.Monday-start.Weekday()+7)%7)
	}
	end := start.Add(30 * time.Minute)
	if !end.Before(*item.due) {
		return step, false, nil
	}
	title := truncate("Work on "+strings.TrimSpace(item.title), 200)
	step.Payload = action{Calendar: calendar, Timezone: now.Location().String(), Title: title, Attendees: []string{}}
	var duplicate bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND connection=$2 AND NOT suppressed
 AND kind='event' AND occurred_at BETWEEN $3 AND $4 AND lower(title)=lower($5)
 AND (metadata->>'Calendar'=$6 OR $6='primary') AND metadata->>'State' IN ('confirmed','tentative'))
 OR EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND connection=$2 AND tool='calendar.create' AND state IN('approval','queued','executing','verified')
 AND lower(payload->>'title')=lower($5) AND payload->>'calendar'=$6
 AND CASE WHEN tool='calendar.create' THEN (payload->>'start')::timestamptz BETWEEN $3 AND $4 ELSE false END)`, c.Owner, c.ID, now, *item.due, title, calendar).Scan(&duplicate); err != nil {
		return step, false, err
	}
	if duplicate {
		return step, false, nil
	}
	// Free/busy is read-only and has a short deadline so pause and sync stay responsive.
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Keep the original first slot eligible because the weekday search starts on the next minute.
	payload, err := a.nextWeekdayCalendarSlot(check, c, step.Payload, start.Add(-time.Minute), *item.due, 30*time.Minute, nil)
	if err != nil || !validateAction(step.Tool, payload) {
		return step, false, nil
	}
	step.Payload = payload
	return step, true, nil
}

// shortcut: only stage literal document changes from user-authored tasks until there is a reviewed project-to-file mapping.
func prepareProactiveDocument(ctx context.Context, tx pgx.Tx, files connection, request string) (workflowStepInput, bool, error) {
	step := workflowStepInput{Tool: "file.edit"}
	first, body, found := strings.Cut(request, "\n")
	path, endsWithColon := strings.CutSuffix(strings.TrimSpace(strings.TrimPrefix(first, "Update file ")), ":")
	if !found || !endsWithColon || strings.TrimSpace(body) == "" {
		return step, false, nil
	}
	var err error
	step.Payload, err = prepareFileAction(files, step.Tool, action{File: &fileAction{Path: path}, Body: body})
	if err != nil || step.Payload.File.Previous == body {
		return step, false, nil
	}
	var duplicate bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND connection=$2
 AND tool='file.edit' AND state IN('approval','queued','executing')
 AND payload->'file'->>'path'=$3 AND payload->>'body'=$4)`, files.Owner, files.ID, path, body).Scan(&duplicate)
	return step, !duplicate, err
}
