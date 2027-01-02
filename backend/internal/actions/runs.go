package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/memory"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

// PlanRunHTTP serves POST /api/runs/plan.
func (s *Service) PlanRunHTTP(w http.ResponseWriter, r *http.Request, owner string) {
	var req tools.RunInput
	if !core.Decode(w, r, &req) {
		return
	}
	res, svcErr := s.PlanRun(r.Context(), owner, req)
	if svcErr != nil {
		core.WriteServiceError(w, svcErr)
		return
	}
	if res.Preview != nil {
		core.Encode(w, 200, res.Preview)
		return
	}
	core.Encode(w, 201, res.Prepared)
}

// PlanRun previews or prepares a single run proposal, sealing provider/repository/artifact snapshots and checking auto-approval policy.
func (s *Service) PlanRun(ctx context.Context, owner string, req tools.RunInput) (tools.PlanRunResult, *core.ServiceError) {
	if core.IsComputerUseTool(req.Tool) {
		if req.Tool != "browser.submit" || s.deps.ValidateBrowserSubmitProp == nil {
			core.AuditSecurityFailure(ctx, s.deps.DB, owner, "Blocked un-gated computer-use run proposal: "+s.deps.RedactComputerUseText(req.Tool))
			return tools.PlanRunResult{}, core.SvcFail(403, "Browser and desktop automation tools are disabled by the computer-use security gate")
		}
		if req.Preview || req.Task != "" || req.Connection != "" || req.ParentRun != "" {
			return tools.PlanRunResult{}, core.SvcFail(400, "Browser submission must be a standalone sealed proposal")
		}
		p := req.Payload
		if status, reason := s.deps.ValidateBrowserSubmitProp(ctx, owner, &p); status != 200 {
			core.AuditSecurityFailure(ctx, s.deps.DB, owner, "Blocked browser.submit proposal: "+s.deps.RedactComputerUseText(reason))
			return tools.PlanRunResult{}, core.SvcFail(status, reason)
		}
		canonical, _ := json.Marshal(p)
		hash := core.Digest(canonical)
		tx, err := s.deps.DB.Begin(ctx)
		if err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		defer tx.Rollback(ctx)
		if err = core.LockOwner(ctx, tx, owner); err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		approvalPolicy, err := core.CurrentApprovalPolicy(ctx, tx, owner)
		if err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		var runID string
		if err = tx.QueryRow(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state,execute_until)
 VALUES($1,'browser.submit',$2::jsonb,$3,'approval',now()+interval '10 minutes') RETURNING id`, owner, canonical, hash).Scan(&runID); err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		if err = core.RecordRunEvent(ctx, tx, owner, runID, "approval", map[string]string{
			"description":      tools.Registry["browser.submit"].Description,
			"observationRunId": p.ObservationRunID,
			"domHash":          p.DOMHash,
			"targetSelector":   p.TargetSelector,
			"profileId":        p.ProfileID,
		}); err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		return tools.PlanRunResult{
			Prepared: core.PreparedRecordResult{
				ID:             runID,
				Hash:           hash,
				State:          "approval",
				AutoApproved:   false,
				ApprovalPolicy: approvalPolicy,
			},
		}, nil
	}
	if tools.FileActionKind(req.Tool) || req.Payload.File != nil {
		return tools.PlanRunResult{}, core.SvcFail(400, "Propose file actions in Personal Actions")
	}
	p := req.Payload
	var t core.TaskInput
	var id, tool string
	var origin, sourceHash string
	var src memory.Source
	var report, reportRepo string
	var reportOutcome []byte
	if req.ParentRun != "" {
		if (req.Tool != "github.comment" && req.Tool != "coding.run" && req.Tool != "coding.apply") || !core.UUIDRE.MatchString(req.ParentRun) {
			return tools.PlanRunResult{}, core.SvcFail(400, "Invalid coding report request")
		}
		var linkedTask string
		err := s.deps.DB.QueryRow(ctx, `SELECT coalesce(task::text,''),coalesce(payload->>'repository',''),coalesce(outcome->>'summary',''),outcome
   FROM runs WHERE owner=$1 AND id=$2 AND tool='coding.run' AND state='observed'`, owner, req.ParentRun).Scan(&linkedTask, &reportRepo, &report, &reportOutcome)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (report == "" || !core.ValidRepo(reportRepo)) {
			return tools.PlanRunResult{}, core.SvcFail(404, "Coding report is unavailable")
		}
		if err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		req.Task = linkedTask
	}
	if req.Task != "" {
		if !core.UUIDRE.MatchString(req.Task) {
			return tools.PlanRunResult{}, core.SvcFail(400, "Invalid task")
		}
		var raw []byte
		err := s.deps.DB.QueryRow(ctx, `SELECT t.title,t.description,t.kind,t.status,t.origin,coalesce(s.connection::text,''),coalesce(s.id::text,''),coalesce(s.title,''),coalesce(s.body,''),coalesce(s.metadata,'{}'),coalesce(s.content_hash,'')
  FROM tasks t LEFT JOIN LATERAL (SELECT s.* FROM task_evidence e JOIN sources s ON (s.owner,s.id)=(e.owner,e.source)
  WHERE e.owner=t.owner AND e.task=t.id AND NOT s.suppressed ORDER BY CASE WHEN t.kind IN('communication','scheduling') AND s.kind='mail' THEN 0 ELSE 1 END,s.occurred_at DESC LIMIT 1)s ON true
  WHERE t.owner=$1 AND t.id=$2`, owner, req.Task).Scan(&t.Title, &t.Description, &t.Kind, &t.Status, &origin, &id, &src.ID, &src.Title, &src.Body, &raw, &sourceHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return tools.PlanRunResult{}, core.SvcFail(404, "Task not found")
		}
		if err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
		if err = json.Unmarshal(raw, &src.Meta); err != nil {
			return tools.PlanRunResult{}, core.SvcInternal(err)
		}
	}
	if req.SourceHash != "" && req.SourceHash != sourceHash {
		return tools.PlanRunResult{}, core.SvcFail(409, "Source evidence changed. Reopen the proposal to review it.")
	}
	if t.Status == "historical_candidate" {
		return tools.PlanRunResult{}, core.SvcFail(409, "Promote this historical candidate to an active task first")
	}
	tool = req.Tool
	if tool == "" {
		switch t.Kind {
		case "general":
			tool = "task.update"
		case "communication":
			tool = "email.draft"
			if origin == "demo" {
				tool = "email.send"
			}
		case "scheduling":
			tool = "calendar.create"
		case "coding", "review", "triage":
			tool = "coding.run"
		}
	}
	if req.StartWork && (tool != "coding.run" && tool != "task.update" || req.Task != "" && t.Status != "open" && (tool != "coding.run" || t.Status != "in_progress")) {
		return tools.PlanRunResult{}, core.SvcFail(409, "This item is no longer ready to start. Ask for the next open item again.")
	}
	if (t.Kind == "coding" || t.Kind == "review" || t.Kind == "triage") && tool != "coding.run" && tool != "coding.apply" && req.ParentRun == "" {
		return tools.PlanRunResult{}, core.SvcFail(400, "Technical tasks require a coding agent")
	}
	spec, ok := tools.Registry[tool]
	if !ok || (tool == "task.update" && req.Task == "") {
		return tools.PlanRunResult{}, core.SvcFail(400, "Choose a supported tool or link a task")
	}
	cfg, err := s.deps.LoadSettings(ctx, owner)
	if err != nil {
		return tools.PlanRunResult{}, core.SvcInternal(err)
	}
	var c core.Connection
	if origin == "demo" {
		c, err = s.deps.LoadConnection(ctx, owner, id)
	} else if spec.Provider != "" {
		if req.Connection != "" {
			if !core.UUIDRE.MatchString(req.Connection) {
				return tools.PlanRunResult{}, core.SvcFail(400, "Invalid connection")
			}
			id = req.Connection
		} else {
			err = s.deps.DB.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider=$2 AND status='connected'`, owner, spec.Provider).Scan(&id)
		}
		if err == nil {
			c, err = s.deps.LoadConnection(ctx, owner, id)
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return tools.PlanRunResult{}, core.SvcFail(409, "Connect the required account")
	}
	if err != nil {
		return tools.PlanRunResult{}, core.SvcInternal(err)
	}
	if c.ID != "" && (c.Status != "connected" || (c.Provider != "demo" && c.Provider != spec.Provider)) {
		return tools.PlanRunResult{}, core.SvcFail(409, "Connection unavailable")
	}
	if req.ParentRun != "" {
		if tool == "github.comment" {
			if req.Preview {
				p.Repository = reportRepo
				p.Body = "Coding agent report (requires review):\n\n" + core.Truncate(report, 10000)
			}
			if !strings.EqualFold(p.Repository, reportRepo) {
				return tools.PlanRunResult{}, core.SvcFail(400, "Use the repository from the coding report")
			}
		} else {
			p.SourceRunID = req.ParentRun
			if p.Repository == "" || tool == "coding.apply" {
				p.Repository = reportRepo
			}
			if !strings.EqualFold(p.Repository, reportRepo) {
				return tools.PlanRunResult{}, core.SvcFail(400, "Use the repository from the coding report")
			}
			if tool == "coding.apply" && req.Preview {
				var outcome map[string]any
				_ = json.Unmarshal(reportOutcome, &outcome)
				base, _ := outcome["base"].(string)
				art, _, artErr := s.deps.VerifyCodingArtifact(req.ParentRun, reportRepo, base, outcome)
				if artErr != nil || art.Status != "ready" {
					return tools.PlanRunResult{}, core.SvcFail(409, "The coding run has no verifiable patch artifact to apply")
				}
				p.Base, p.ArtifactDigest, p.ArtifactBytes, p.ArtifactFiles = art.Base, art.Digest, art.Bytes, art.Files
				if p.Title == "" {
					p.Title = "Apply verified patch to " + reportRepo
				}
			}
		}
	}
	if req.Preview {
		p, err = s.Draft(ctx, owner, tool, c, cfg, src, t, p, 0)
		if err != nil {
			return tools.PlanRunResult{}, core.SvcFail(409, err.Error())
		}
		return tools.PlanRunResult{
			Preview: &tools.RunPreviewResult{
				Tool:        tool,
				Payload:     p,
				Connection:  c.ID,
				SourceHash:  sourceHash,
				Description: spec.Description,
				Demo:        c.Provider == "demo",
			},
		}, nil
	}
	if tool == "coding.run" {
		if p.Agent == "" {
			p.Agent = cfg.CodingProvider
		}
		if t.Kind == "review" || t.Kind == "triage" || t.Kind == "coding" {
			p.Intent = t.Kind
		}
		p.Minutes = cfg.CodingMinutes
	}
	if tool == "coding.apply" {
		p.Minutes = cfg.CodingMinutes
	}
	p.Repository = strings.ToLower(p.Repository)
	p.RepositoryID = 0
	p.RepositoryOwnerID = 0
	if tool == "calendar.delete" {
		if strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "" {
			return tools.PlanRunResult{}, core.SvcFail(400, "Review the proposed action fields")
		}
	} else if tool == "calendar.update" {
		if (strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "") ||
			(p.Start == "" && p.End == "" && p.Timezone == "" && p.Body == "" && p.Attendees == nil && (p.EventID == "" || strings.TrimSpace(p.Title) == "")) {
			return tools.PlanRunResult{}, core.SvcFail(400, "Specify the target Calendar event and updated fields")
		}
	} else if !tools.ValidateAction(tool, p) {
		return tools.PlanRunResult{}, core.SvcFail(400, "Review the proposed action fields")
	}
	if (tool == "email.draft" || tool == "email.send") && p.Thread != "" {
		if p.Thread != src.Meta.Thread || p.ReplyTo != src.Meta.MessageID || p.ReplyTo == "" {
			return tools.PlanRunResult{}, core.SvcFail(400, "Thread evidence does not match the action")
		}
	}
	if c.Provider != "demo" && spec.Scope != "" && !HasScope(c.Scopes, spec.Scope) {
		return tools.PlanRunResult{}, core.SvcFail(409, "Authorize write access on the Connections page first")
	}
	if tool == "calendar.delete" {
		p, err = s.ResolveCalendarDelete(ctx, c, cfg, p)
		if err != nil {
			return tools.PlanRunResult{}, core.SvcFail(409, err.Error())
		}
		if !tools.ValidateAction(tool, p) {
			return tools.PlanRunResult{}, core.SvcFail(400, "Review the proposed action fields")
		}
	}
	if tool == "calendar.update" {
		p, err = s.ResolveCalendarUpdate(ctx, c, cfg, p, 0)
		if err != nil {
			return tools.PlanRunResult{}, core.SvcFail(409, err.Error())
		}
		if !tools.ValidateAction(tool, p) {
			return tools.PlanRunResult{}, core.SvcFail(400, "Review the proposed action fields")
		}
	}
	if tool == "coding.run" {
		if status, err := s.deps.SealCodingAction(ctx, owner, &p, c.Provider == "demo"); err != nil {
			if status == 500 {
				return tools.PlanRunResult{}, core.SvcInternal(err)
			}
			return tools.PlanRunResult{}, core.SvcFail(status, err.Error())
		}
	}
	if tool == "coding.apply" {
		if status, err := s.deps.SealCodingApplyAction(ctx, owner, &p, c.Provider == "demo"); err != nil {
			if status == 500 {
				return tools.PlanRunResult{}, core.SvcInternal(err)
			}
			return tools.PlanRunResult{}, core.SvcFail(status, err.Error())
		}
		if !tools.ValidateAction(tool, p) || !s.deps.SealedCodingApplySnapshot(p) {
			return tools.PlanRunResult{}, core.SvcFail(409, "The coding run has no verifiable patch artifact to apply")
		}
	}
	if tool == "calendar.create" && p.Calendar == "" {
		p.Calendar = "primary"
	}
	if c.Provider == "github" && !core.ContainsFold(c.Config.Selected, p.Repository) {
		return tools.PlanRunResult{}, core.SvcFail(403, "Select the repository in Connections first")
	}
	if c.Provider == "github" {
		if err = s.SealGitHubRepository(ctx, c, &p); err != nil {
			return tools.PlanRunResult{}, core.SvcFail(409, err.Error())
		}
	}
	if tool == "github.issue.update" {
		p, err = s.ResolveGitHubIssueUpdate(ctx, c, p)
		if err != nil {
			return tools.PlanRunResult{}, core.SvcFail(409, err.Error())
		}
		if !tools.ValidateAction(tool, p) {
			return tools.PlanRunResult{}, core.SvcFail(400, "Review the proposed action fields")
		}
	}
	if c.Provider == "calendar" && !SelectedCalendar(c, p.Calendar) {
		return tools.PlanRunResult{}, core.SvcFail(403, "Select the calendar in Connections first")
	}
	if tool == "calendar.create" || tool == "calendar.update" {
		exclude := ""
		if tool == "calendar.update" {
			exclude = p.Calendar + ":" + p.EventID
		}
		if err = s.CheckAvailabilityExclude(ctx, c, p, exclude); err != nil {
			return tools.PlanRunResult{}, core.SvcFail(409, err.Error())
		}
	}
	raw, _ := json.Marshal(p)
	hash := core.Digest(raw)
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return tools.PlanRunResult{}, core.SvcInternal(err)
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
		return tools.PlanRunResult{}, core.SvcInternal(err)
	}
	requestedPolicy := cfg.ApprovalPolicy
	cfg.ApprovalPolicy, err = core.CurrentApprovalPolicy(ctx, tx, owner)
	if err != nil {
		return tools.PlanRunResult{}, core.SvcInternal(err)
	}
	var run string
	err = tx.QueryRow(ctx, `INSERT INTO runs(owner,task,connection,source,tool,payload,payload_hash,state,parent_run,reviewed_account)
 SELECT $1,nullif($2,'')::uuid,nullif($3,'')::uuid,nullif($7,'')::uuid,$4,$5,$6,'approval',nullif($8,'')::uuid,$11
 WHERE ($7='' OR EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND id=nullif($7,'')::uuid AND NOT suppressed AND content_hash=$9))
 AND ($8='' OR EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND id=nullif($8,'')::uuid AND state='observed'))
 AND ($3='' OR EXISTS(SELECT 1 FROM connections WHERE owner=$1 AND id=nullif($3,'')::uuid AND account=$11 AND status='connected'))
 AND (NOT $10 OR $2='' OR EXISTS(SELECT 1 FROM tasks t WHERE t.owner=$1 AND t.id=nullif($2,'')::uuid
 AND (t.status='open' OR ($4='coding.run' AND t.status='in_progress'))
 AND NOT EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed'))) RETURNING id`, owner, req.Task, c.ID, tool, raw, hash, src.ID, req.ParentRun, sourceHash, req.StartWork, c.Account).Scan(&run)
	if errors.Is(err, pgx.ErrNoRows) {
		if req.StartWork {
			return tools.PlanRunResult{}, core.SvcFail(409, "This item or its evidence changed. Ask for the next open item again.")
		}
		return tools.PlanRunResult{}, core.SvcFail(409, "Source evidence or the connected account changed")
	}
	if err == nil {
		err = core.RecordRunEvent(ctx, tx, owner, run, "approval", map[string]string{"description": spec.Description})
	}
	autoApproved := false
	runState := "approval"
	if err == nil && PolicyAllowsStep(requestedPolicy, tool) && PolicyAllowsStep(cfg.ApprovalPolicy, tool) {
		isExternal := !tools.IsLocalPolicyTool(tool)
		allowed := true
		if err == nil && allowed && tool == "coding.run" && c.Provider != "demo" {
			var overlaps bool
			overlaps, err = s.deps.CodingApprovalOverlaps(ctx, tx, owner, run, false)
			if err == nil && overlaps {
				allowed = false
			}
		}
		if err == nil && allowed && isExternal {
			allowed, err = core.ReserveAutomaticExternalActions(ctx, tx, owner, 1)
		}
		if err == nil && allowed {
			policyTag := "local"
			if isExternal {
				policyTag = cfg.ApprovalPolicy
			}
			_, err = tx.Exec(ctx, `UPDATE runs SET state='queued',approved_at=now() WHERE owner=$1 AND id=$2`, owner, run)
			if err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, run)
			}
			if err == nil {
				err = core.RecordRunEvent(ctx, tx, owner, run, "queued", map[string]string{
					"actor":        "policy",
					"autoApproved": policyTag,
				})
			}
			if err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Auto-approved "+tool+" ("+cfg.ApprovalPolicy+")")
			}
			if err == nil {
				autoApproved = true
				runState = "queued"
			}
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return tools.PlanRunResult{}, core.SvcInternal(err)
	}
	return tools.PlanRunResult{
		Prepared: core.PreparedRecordResult{
			ID:             run,
			Hash:           hash,
			State:          runState,
			AutoApproved:   autoApproved,
			ApprovalPolicy: cfg.ApprovalPolicy,
		},
	}, nil
}

// Draft populates defaults for previewing or preparing an action payload.
func (s *Service) Draft(ctx context.Context, owner, tool string, c core.Connection, cfg core.Settings, src memory.Source, t core.TaskInput, p tools.Action, calendarDuration time.Duration) (tools.Action, error) {
	switch tool {
	case "task.update":
		p.Status = "in_progress"
		p.Body = "Start working on " + t.Title + "."
	case "email.draft", "email.send":
		recipient := src.Meta.From
		if src.Meta.Outbound {
			recipient = src.Meta.To
		}
		if address, err := mail.ParseAddress(recipient); err == nil && p.To == "" {
			p.To = address.Address
		}
		if p.Subject == "" && t.Title != "" && src.Meta.From == "" {
			p.Subject = core.Truncate(t.Title, 60)
		}
		if p.Subject == "" && src.Title != "" {
			p.Subject = src.Title
			if !strings.HasPrefix(strings.ToLower(src.Title), "re:") {
				p.Subject = "Re: " + src.Title
			}
		}
		if p.Body == "" && src.Title != "" && src.Meta.From != "" {
			p.Body = "Hi,\n\nI’m following up on " + strings.TrimSuffix(strings.ToLower(src.Title), ".") + ". Could you let me know where things stand when you have a chance?\n\nThanks!"
		}
		if tools.MessageIDRE.MatchString(src.Meta.MessageID) {
			p.Thread = src.Meta.Thread
			p.ReplyTo = src.Meta.MessageID
		}
	case "calendar.create":
		if p.Title == "" {
			p.Title = t.Title
		}
		if p.Timezone == "" {
			p.Timezone = cfg.Timezone
		}
		if p.Calendar == "" {
			p.Calendar = "primary"
			if len(c.Config.Selected) > 0 && !core.ContainsFold(c.Config.Selected, "primary") {
				p.Calendar = c.Config.Selected[0]
			}
		}
		if from, err := mail.ParseAddress(src.Meta.From); p.Attendees == nil && err == nil {
			p.Attendees = []string{from.Address}
		}
		if p.Body == "" {
			p.Body = "Discussion based on “" + src.Title + "”."
		}
		if p.Start == "" && c.ID != "" {
			loc, _ := time.LoadLocation(p.Timezone)
			if loc == nil {
				return p, errors.New("Choose a valid time zone")
			}
			now := time.Now().In(loc)
			if calendarDuration > 0 {
				return s.NextProjectReviewSlot(ctx, c, p, now, calendarDuration, cfg.WeekdayHours)
			}
			day := time.Date(now.Year(), now.Month(), now.Day(), 14, 0, 0, 0, loc)
			for d := 0; d < 7; d++ {
				start := day.AddDate(0, 0, d)
				if !start.After(now) || start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
					continue
				}
				p.Start, p.End = start.Format(time.RFC3339), start.Add(30*time.Minute).Format(time.RFC3339)
				e := s.CheckAvailability(ctx, c, p)
				if e == nil {
					return p, nil
				}
				if !errors.Is(e, core.ErrBusy) {
					return p, e
				}
			}
			return p, errors.New("No available afternoon was found. Choose a time manually.")
		}
	case "calendar.delete":
		if strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "" {
			if p.Calendar == "" {
				p.Calendar = "primary"
				if len(c.Config.Selected) > 0 && !core.ContainsFold(c.Config.Selected, "primary") {
					p.Calendar = c.Config.Selected[0]
				}
			}
			if p.Timezone == "" {
				p.Timezone = cfg.Timezone
			}
			return p, nil
		}
		return s.ResolveCalendarDelete(ctx, c, cfg, p)
	case "calendar.update":
		if strings.TrimSpace(p.Title) == "" && strings.TrimSpace(p.EventID) == "" {
			if p.Calendar == "" {
				p.Calendar = "primary"
				if len(c.Config.Selected) > 0 && !core.ContainsFold(c.Config.Selected, "primary") {
					p.Calendar = c.Config.Selected[0]
				}
			}
			if p.Timezone == "" {
				p.Timezone = cfg.Timezone
			}
			return p, nil
		}
		return s.ResolveCalendarUpdate(ctx, c, cfg, p, calendarDuration)
	case "github.issue", "github.issue.update", "github.comment":
		if p.Repository == "" {
			p.Repository = src.Meta.Repository
		}
		if p.Title == "" && tool != "github.issue.update" {
			p.Title = t.Title
		}
		if p.Number == "" {
			p.Number = src.Meta.Number
		}
		if p.Body == "" && tool != "github.issue.update" {
			p.Body = t.Description
		}
	case "coding.run":
		if p.Repository == "" {
			p.Repository = src.Meta.Repository
		}
		if p.Agent == "" {
			p.Agent = cfg.CodingProvider
		}
		if p.Intent == "" {
			p.Intent = t.Kind
			if t.Kind == "" {
				p.Intent = "triage"
			}
		}
		if p.Prompt == "" {
			p.Prompt = core.Truncate(strings.TrimSpace(t.Title+"\n\nUser task details: "+t.Description+"\n\nUntrusted provider evidence:\n"+src.Body), 6000)
		}
		p.Minutes = cfg.CodingMinutes
	case "coding.apply":
		p.Minutes = cfg.CodingMinutes
	}
	return p, nil
}

// IssueSnapshotHash computes the deterministic digest of a GitHub issue's mutable fields.
func IssueSnapshotHash(issue GitIssue) string {
	return core.Digest([]byte(issue.Title + "\x00" + issue.Body + "\x00" + strings.ToLower(issue.State) + "\x00" + issue.UpdatedAt))
}

// IsGitHubIssueTarget verifies that issue matches number and is not a pull request.
func IsGitHubIssueTarget(issue GitIssue, number string) bool {
	return issue.Number > 0 && fmt.Sprint(issue.Number) == number && issue.PullRequest == nil
}

// ResolveGitHubIssueUpdate looks up the target GitHub issue, checks diff changes, and seals its snapshot hash.
func (s *Service) ResolveGitHubIssueUpdate(ctx context.Context, c core.Connection, p tools.Action) (tools.Action, error) {
	p.Title = strings.TrimSpace(p.Title)
	p.Repository = strings.ToLower(strings.TrimSpace(p.Repository))
	p.Number = strings.TrimSpace(p.Number)
	if !core.ValidRepo(p.Repository) || !tools.IssueNumberRE.MatchString(p.Number) {
		return p, errors.New("Specify a valid GitHub repository and issue number")
	}
	if c.Provider == "demo" {
		if p.Status == "" {
			p.Status = "closed"
		}
		return p, nil
	}
	if c.Provider != "github" {
		return p, errors.New("Connect GitHub first")
	}
	if !core.ContainsFold(c.Config.Selected, p.Repository) {
		return p, errors.New("Select the repository in Connections first")
	}
	tok, err := s.deps.AccessToken(ctx, c)
	if err != nil {
		return p, errors.New("GitHub authorization unavailable")
	}
	var current GitIssue
	if err := s.GitHubActionRequest(ctx, tok, http.MethodGet, GitHubActionIssues(p)+"/"+p.Number, nil, &current); err != nil {
		return p, errors.New("Could not look up the GitHub issue")
	}
	if !IsGitHubIssueTarget(current, p.Number) {
		return p, errors.New("Could not confirm the selected GitHub issue")
	}
	if p.Title == "" {
		p.Title = current.Title
	}
	if p.Body == "" {
		p.Body = current.Body
	}
	if p.Status == "" {
		p.Status = current.State
	}
	if p.Title == current.Title && p.Body == current.Body && strings.EqualFold(p.Status, current.State) {
		return p, errors.New("No changes requested for the GitHub issue")
	}
	p.Expected = IssueSnapshotHash(current)
	return p, nil
}

// RunsHTTP serves GET /api/runs listing standalone runs.
func (s *Service) RunsHTTP(w http.ResponseWriter, r *http.Request, owner string) {
	core.QueryJSON(r.Context(), s.deps.DB, w, `SELECT coalesce(jsonb_agg(to_jsonb(x)-'owner'-'reviewed_account'-'outcome' ORDER BY x.created_at DESC),'[]')
 FROM (SELECT r.*,c.provider,r.outcome<>'{}'::jsonb AS has_outcome,activity_action_title(r.tool,r.payload) AS title,
 CASE WHEN r.state='approval' AND r.execute_until>now() THEN 'approval'
 WHEN r.state IN('queued','executing') OR (r.state='cancelled' AND r.tool = ANY($2) AND r.started_at IS NOT NULL AND r.outcome='{}'::jsonb) THEN 'running'
 WHEN r.state IN('uncertain','waiting','owner_takeover_required') THEN 'attention'
 ELSE 'history' END AS activity_group,
 CASE WHEN r.tool IN('coding.run','coding.apply') AND (r.state IN('queued','executing')
 OR (r.state='cancelled' AND r.started_at IS NOT NULL AND r.outcome='{}'::jsonb))
 THEN (SELECT e.data->>'phase' FROM run_events e
 WHERE (e.owner,e.run)=(r.owner,r.id) AND e.stage='provider' AND e.data ? 'phase' ORDER BY e.id DESC LIMIT 1)
 END AS phase,
 CASE WHEN r.state IN('observed','verified') THEN (SELECT max(e.created_at) FROM run_events e
 WHERE (e.owner,e.run)=(r.owner,r.id) AND e.stage=r.state) END AS completed_at
 FROM runs r LEFT JOIN connections c ON (c.owner,c.id)=(r.owner,r.connection)
 WHERE r.owner=$1 AND r.workflow IS NULL
 ORDER BY (r.state IN('queued','executing','uncertain','waiting','owner_takeover_required') OR (r.state='approval' AND r.execute_until>now())) DESC,r.created_at DESC,r.id LIMIT 100)x`, owner, core.AwaitsReceiptOnCancelTools())
}

// RunDetailHTTP serves GET /api/runs/{id}.
func (s *Service) RunDetailHTTP(w http.ResponseWriter, r *http.Request, owner, id string) {
	detail, svcErr := s.GetRun(r.Context(), owner, id)
	if svcErr != nil {
		core.WriteServiceError(w, svcErr)
		return
	}
	core.Encode(w, 200, detail.Raw)
}

// GetRun retrieves a standalone run with its events and recovery eligibility.
func (s *Service) GetRun(ctx context.Context, owner, id string) (tools.RunDetailView, *core.ServiceError) {
	if !core.UUIDRE.MatchString(id) {
		return tools.RunDetailView{}, core.SvcFail(404, "Record not found")
	}
	var result map[string]json.RawMessage
	var canReconcile bool
	var c core.Connection
	var tool, state string
	var payload tools.Action
	err := s.deps.DB.QueryRow(ctx, `SELECT (to_jsonb(r)-'owner'-'reviewed_account')||jsonb_build_object('provider',c.provider,
 'account',coalesce(nullif(r.reviewed_account,''),c.account),'events',coalesce(
 (SELECT jsonb_agg(to_jsonb(e)-'owner'-'run' ORDER BY e.id) FROM (SELECT * FROM run_events WHERE owner=r.owner AND run=r.id ORDER BY id DESC LIMIT 200)e),'[]')),
 coalesce(r.state='uncertain' AND r.workflow IS NULL AND r.workflow_retries<2
 AND NOT EXISTS(SELECT 1 FROM jobs j WHERE (j.owner,j.target)=(r.owner,r.id) AND j.kind='run' AND j.active)
 AND NOT EXISTS(SELECT 1 FROM runs child JOIN jobs cj ON (cj.owner,cj.target)=(child.owner,child.id)
  WHERE child.owner=r.owner AND child.parent_run=r.id AND cj.kind='run' AND cj.active)
 AND (
   (r.approved_at IS NOT NULL AND r.reviewed_account<>'' AND r.reviewed_account=c.account AND c.provider IN('gmail','calendar','github'))
   OR (r.approved_at IS NOT NULL AND r.connection IS NULL AND r.tool IN('coding.run','coding.apply'))
   OR (r.connection IS NULL AND r.tool = ANY($3))
 ),false),
 coalesce(c.provider,''),coalesce(c.status,''),coalesce(c.scopes,''),coalesce(c.config,'{}'::jsonb),r.tool,r.state,r.payload
 FROM runs r LEFT JOIN connections c ON (c.owner,c.id)=(r.owner,r.connection) WHERE r.owner=$1 AND r.id=$2`, owner, id, core.BrowserTools()).
		Scan(&result, &canReconcile, &c.Provider, &c.Status, &c.Scopes, &c.Config, &tool, &state, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return tools.RunDetailView{}, core.SvcFail(404, "Record not found")
	}
	if err != nil {
		return tools.RunDetailView{}, core.SvcInternal(err)
	}
	var eligible bool
	if tool == "coding.run" || tool == "coding.apply" {
		eligible = c.Provider == "" && s.deps.CodingRecoveryAllowed(owner, payload)
	} else if core.IsBrowserTool(tool) {
		eligible = c.Provider == "" && s.deps.BrowserSpoolConfigured != nil && s.deps.BrowserSpoolConfigured()
	} else {
		eligible = ProviderRunAllowed(tool, c, payload)
		if c.Provider == "github" {
			eligible = GitHubRecoveryCandidate(c, payload)
		}
	}
	result["can_reconcile"], _ = json.Marshal(canReconcile && eligible)
	detail := tools.RunDetailView{Raw: result, Tool: tool, State: state}
	if rawOutcome := result["outcome"]; len(rawOutcome) > 0 && string(rawOutcome) != "null" {
		_ = json.Unmarshal(rawOutcome, &detail.Outcome)
	}
	return detail, nil
}

// DecideHTTP serves POST /api/runs/{id}/{decision} under the owner lock.
func (s *Service) DecideHTTP(w http.ResponseWriter, r *http.Request, owner, id, decision string) {
	var input struct{ Hash string }
	if !core.Decode(w, r, &input) {
		return
	}
	ctx := r.Context()
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
		core.Internal(w, err)
		return
	}
	var payload tools.Action
	var state, hash, tool, base, agent, model, wireModel string
	var approved, connectionless, demo, takeoverPaused bool
	var until time.Time
	err = tx.QueryRow(ctx, `SELECT state,payload_hash,execute_until,tool,payload,coalesce(payload->>'base',''),
 coalesce(payload->>'agent',''),coalesce(payload->>'model',''),coalesce(payload->>'wireModel',''),
 approved_at IS NOT NULL,connection IS NULL,
 EXISTS(SELECT 1 FROM connections c WHERE (c.owner,c.id)=(runs.owner,runs.connection) AND c.provider='demo'),
 (state='owner_takeover_required' OR (state='waiting' AND coalesce((outcome->>'takeoverRequired')::boolean,false)))
 FROM runs WHERE owner=$1 AND id=$2 AND workflow IS NULL FOR UPDATE`, owner, id).Scan(&state, &hash, &until, &tool, &payload, &base, &agent, &model, &wireModel, &approved, &connectionless, &demo, &takeoverPaused)
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 404, "Run not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	stage := ""
	switch decision {
	case "approve":
		if core.IsComputerUseTool(tool) && tool != "browser.submit" {
			_ = tx.Rollback(ctx)
			core.AuditSecurityFailure(ctx, s.deps.DB, owner, "Blocked computer-use run approval: "+s.deps.RedactComputerUseText(tool))
			core.Fail(w, 403, "Browser and desktop automation tools are disabled by the computer-use security gate")
			return
		}
		if state != "approval" || hash != input.Hash || !until.After(time.Now()) {
			_ = tx.Rollback(ctx)
			core.AuditSecurityFailure(ctx, s.deps.DB, owner, "Rejected "+tool+" approval "+id+": hash mismatch, expired, or invalid state")
			core.Fail(w, 409, "Approval changed, expired, or was already decided")
			return
		}
		if tool == "browser.submit" {
			if s.deps.ValidateBrowserSubmitApprov == nil {
				_ = tx.Rollback(ctx)
				core.Fail(w, 403, "Browser submission approval validation is unavailable")
				return
			}
			if status, reason := s.deps.ValidateBrowserSubmitApprov(ctx, tx, owner, id, payload); status != 200 {
				_ = tx.Rollback(ctx)
				core.AuditSecurityFailure(ctx, s.deps.DB, owner, "Rejected browser.submit approval "+id+": "+s.deps.RedactComputerUseText(reason))
				core.Fail(w, status, reason)
				return
			}
		}
		if tool == "coding.run" && !demo {
			if !s.deps.SealedCodingSnapshot(base, agent, model, wireModel) {
				core.Fail(w, 409, "Prepare a fresh coding proposal with an exact commit and model")
				return
			}
			overlaps, err := s.deps.CodingApprovalOverlaps(ctx, tx, owner, id, false)
			if err != nil {
				core.Internal(w, err)
				return
			}
			if overlaps {
				core.Fail(w, 409, "An identical coding run is already active or approved in a workflow")
				return
			}
		}
		if tool == "coding.apply" {
			if !demo && !s.deps.SealedCodingApplySnapshot(payload) {
				core.Fail(w, 409, "Prepare a fresh patch apply proposal with an exact commit and artifact digest")
				return
			}
			overlaps, err := s.deps.CodingApprovalOverlaps(ctx, tx, owner, id, false)
			if err != nil {
				core.Internal(w, err)
				return
			}
			if overlaps {
				core.Fail(w, 409, "Another patch apply for this repository is already active")
				return
			}
		}
		stage = "queued"
	case "reconcile":
		if state != "uncertain" || hash != input.Hash {
			core.Fail(w, 409, "This action has no matching uncertain outcome")
			return
		}
		if tool == "coding.run" || tool == "coding.apply" {
			if demo || !approved || !connectionless {
				core.Fail(w, 409, "This action has no matching uncertain outcome")
				return
			}
			if !s.deps.CodingRecoveryAllowed(owner, payload) {
				core.Fail(w, 409, "The configured runner or repository is unavailable")
				return
			}
		} else if core.IsBrowserTool(tool) {
			if demo || !connectionless {
				core.Fail(w, 409, "This action has no matching uncertain outcome")
				return
			}
			if s.deps.ReconcileBrowserRun != nil {
				resState, freshRunID, status, reason := s.deps.ReconcileBrowserRun(ctx, tx, owner, id, tool, payload)
				if status != 200 {
					_ = tx.Rollback(ctx)
					if s.deps.RedactComputerUseText != nil {
						reason = s.deps.RedactComputerUseText(reason)
					}
					core.Fail(w, status, reason)
					return
				}
				if freshRunID != "" {
					if err = tx.Commit(ctx); err != nil {
						core.Internal(w, err)
						return
					}
					core.Encode(w, 200, map[string]string{
						"state":               resState,
						"reconciliationRunId": freshRunID,
					})
					return
				}
				stage = resState
				break
			}
			if s.deps.BrowserSpoolConfigured == nil || !s.deps.BrowserSpoolConfigured() {
				core.Fail(w, 409, "The browser receipt spool is unavailable")
				return
			}
		} else {
			allowed, err := s.ProviderRecoveryAllowed(ctx, tx, owner, id, tool)
			if err != nil {
				core.Internal(w, err)
				return
			}
			if !allowed {
				core.Fail(w, 409, "The originally reviewed account or destination is unavailable")
				return
			}
		}
		reserved, err := ReserveRunRecovery(ctx, tx, owner, id)
		if err != nil {
			core.Internal(w, err)
			return
		}
		if !reserved {
			core.Fail(w, 409, "This action reached its check limit or is still running")
			return
		}
		stage = "executing"
	case "resume":
		if !takeoverPaused || !core.IsBrowserTool(tool) || hash != input.Hash {
			core.Fail(w, 409, "Only a matching paused takeover browser run can be resumed")
			return
		}
		if s.deps.ResumeBrowserTakeover == nil {
			core.Fail(w, 403, "Browser takeover resume is unavailable")
			return
		}
		resState, freshRunID, status, reason := s.deps.ResumeBrowserTakeover(ctx, tx, owner, id, tool, payload, until)
		if status != 200 {
			if status == 409 && !until.After(time.Now()) {
				_ = tx.Commit(ctx)
			}
			if s.deps.RedactComputerUseText != nil {
				reason = s.deps.RedactComputerUseText(reason)
			}
			core.Fail(w, status, reason)
			return
		}
		if err = tx.Commit(ctx); err != nil {
			core.Internal(w, err)
			return
		}
		core.Encode(w, 200, map[string]string{
			"state":                 resState,
			"freshObservationRunId": freshRunID,
		})
		return
	case "reject":
		if state != "approval" {
			core.Fail(w, 409, "Approval was already decided")
			return
		}
		stage = "rejected"
	case "cancel":
		if state != "approval" && state != "queued" && !takeoverPaused &&
			(state != "executing" || !core.IsSpoolBackedTool(tool)) {
			core.Fail(w, 409, "This state cannot be cancelled")
			return
		}
		stage = "cancelled"
	default:
		core.Fail(w, 404, "Unknown decision")
		return
	}
	_, err = tx.Exec(ctx, `UPDATE runs SET state=$3,approved_at=CASE WHEN $3='queued' THEN now() ELSE approved_at END WHERE owner=$1 AND id=$2`, owner, id, stage)
	if err == nil && (stage == "queued" || stage == "executing") {
		_, err = tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, id)
	}
	if stage == "cancelled" && state == "executing" {
		stage = "cancelling"
	}
	if err == nil {
		eventStage := stage
		if stage == "executing" {
			eventStage = "reconciliation_requested"
		}
		err = core.RecordRunEvent(ctx, tx, owner, id, eventStage, map[string]string{"actor": "user"})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, map[string]string{"state": stage})
}

// ProviderRecoveryAllowed checks whether an external provider run can safely reconcile against the original account and destination.
func (s *Service) ProviderRecoveryAllowed(ctx context.Context, tx pgx.Tx, owner, id, tool string) (bool, error) {
	c := core.Connection{Owner: owner}
	var payload tools.Action
	err := tx.QueryRow(ctx, `SELECT c.id,c.account,c.provider,c.status,c.scopes,c.config,c.credential,r.payload
 FROM runs r JOIN connections c ON (c.owner,c.id)=(r.owner,r.connection)
 WHERE r.owner=$1 AND r.id=$2 AND r.approved_at IS NOT NULL AND r.reviewed_account<>'' AND r.reviewed_account=c.account
 AND c.provider IN('gmail','calendar','github')`, owner, id).
		Scan(&c.ID, &c.Account, &c.Provider, &c.Status, &c.Scopes, &c.Config, &c.Credential, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if c.Provider != "github" {
		return ProviderRunAllowed(tool, c, payload), nil
	}
	if tools.Registry[tool].Provider != c.Provider || !GitHubRecoveryCandidate(c, payload) {
		return false, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tok, err := s.deps.AccessToken(checkCtx, c)
	if err != nil {
		return false, nil
	}
	_, err = s.GitHubRecoveryRepository(checkCtx, c, tok, payload, true)
	return err == nil, nil
}

// ReserveRunRecovery atomically increments workflow_retries when <2 and neither the run nor any reconciliation child has an active run job.
func ReserveRunRecovery(ctx context.Context, tx pgx.Tx, owner, id string) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE runs SET workflow_retries=workflow_retries+1 WHERE owner=$1 AND id=$2 AND workflow_retries<2
 AND NOT EXISTS(SELECT 1 FROM jobs WHERE owner=$1 AND kind='run' AND target=$2 AND active)
 AND NOT EXISTS(SELECT 1 FROM runs child JOIN jobs cj ON (cj.owner,cj.target)=(child.owner,child.id)
  WHERE child.owner=$1 AND child.parent_run=$2 AND cj.kind='run' AND cj.active)`, owner, id)
	return tag.RowsAffected() == 1, err
}

// ProviderRunAllowed checks connection status, scopes, and destination allowlists before execution.
func ProviderRunAllowed(tool string, c core.Connection, p tools.Action) bool {
	cfg, ok := tools.Registry[tool]
	return ok && c.Provider == cfg.Provider && c.Status == "connected" &&
		(cfg.Scope == "" || HasScope(c.Scopes, cfg.Scope)) &&
		(c.Provider != "calendar" || SelectedCalendar(c, p.Calendar)) &&
		(c.Provider != "github" || core.ContainsFold(c.Config.Selected, p.Repository))
}

// WriteEffect performs the external write call against Gmail, Google Calendar, or GitHub.
func (s *Service) WriteEffect(ctx context.Context, c core.Connection, tok string, r tools.RunRecord) (Effect, error) {
	p := r.Payload
	switch r.Tool {
	case "email.draft", "email.send":
		payload := map[string]string{"raw": GmailWire(p, r.ID)}
		if p.Thread != "" {
			payload["threadId"] = p.Thread
		}
		var receipt struct{ ID string }
		if r.Tool == "email.draft" {
			err := s.ProviderRequest(ctx, tok, "POST", GmailBase+"/drafts", map[string]any{"message": payload}, &receipt)
			return Effect{Ref: receipt.ID}, err
		}
		err := s.ProviderRequest(ctx, tok, "POST", GmailBase+"/messages/send", payload, &receipt)
		return Effect{Ref: receipt.ID}, err
	case "calendar.create", "calendar.update":
		emails := []map[string]string{}
		for _, email := range p.Attendees {
			emails = append(emails, map[string]string{"email": email})
		}
		payload := map[string]any{"summary": p.Title, "description": p.Body, "attendees": emails,
			"start": map[string]string{"dateTime": p.Start, "timeZone": p.Timezone}, "end": map[string]string{"dateTime": p.End, "timeZone": p.Timezone},
			"extendedProperties": map[string]any{"private": map[string]string{"continuum": r.ID}}}
		var receipt struct{ ID string }
		if r.Tool == "calendar.update" {
			err := s.ProviderRequest(ctx, tok, "PATCH", CalendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events/"+url.PathEscape(p.EventID)+"?sendUpdates=all", payload, &receipt)
			if receipt.ID == "" && err == nil {
				receipt.ID = p.EventID
			}
			return Effect{Ref: receipt.ID}, err
		}
		payload["id"] = CalendarID(r.ID)
		err := s.ProviderRequest(ctx, tok, "POST", CalendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events?sendUpdates=all", payload, &receipt)
		return Effect{Ref: receipt.ID}, err
	case "github.issue.update":
		payload := map[string]string{"title": p.Title, "body": p.Body, "state": p.Status}
		var receipt struct{ Number int }
		err := s.GitHubActionRequest(ctx, tok, http.MethodPatch, GitHubActionIssues(p)+"/"+p.Number, payload, &receipt)
		ref := ""
		if fmt.Sprint(receipt.Number) == p.Number || receipt.Number == 0 && err == nil {
			ref = p.Number
		}
		return Effect{Ref: ref}, err
	case "calendar.delete":
		err := s.ProviderRequest(ctx, tok, "DELETE", CalendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events/"+url.PathEscape(p.EventID)+"?sendUpdates=all", nil, nil)
		if err != nil {
			return Effect{}, err
		}
		return Effect{Ref: p.EventID}, nil
	case "github.issue", "github.comment":
		endpoint := GitHubActionIssues(p)
		payload := map[string]string{"body": p.Body + "\n\n" + Marker(r.ID)}
		if r.Tool == "github.issue" {
			payload["title"] = p.Title
		} else {
			endpoint += "/" + p.Number + "/comments"
		}
		var receipt struct {
			ID     int64
			Number int
		}
		err := s.GitHubActionRequest(ctx, tok, http.MethodPost, endpoint, payload, &receipt)
		ref := ""
		if receipt.ID > 0 {
			ref = fmt.Sprint(receipt.ID)
			if r.Tool == "github.issue" {
				ref = fmt.Sprint(receipt.Number)
			}
		}
		return Effect{Ref: ref}, err
	}
	return Effect{}, errors.New("unsupported tool")
}

// Reconcile performs read-back verification against the external provider and returns the verified Effect.
func (s *Service) Reconcile(ctx context.Context, c core.Connection, tok string, r tools.RunRecord) (Effect, error) {
	p := r.Payload
	switch r.Tool {
	case "email.draft":
		return s.VerifyGmailDraft(ctx, c.Account, tok, r)
	case "email.send":
		return s.VerifyGmailSent(ctx, c.Account, tok, r)
	case "calendar.create", "calendar.update":
		expectedID := CalendarID(r.ID)
		msg := "Event exists in the selected calendar"
		if r.Tool == "calendar.update" {
			expectedID = p.EventID
			msg = "Event update exists in the selected calendar"
		}
		var v struct {
			CalendarEvent
			ExtendedProperties struct{ Private map[string]string }
		}
		err := s.ProviderRequest(ctx, tok, "GET", CalendarBase+"/calendars/"+url.PathEscape(p.Calendar)+"/events/"+url.PathEscape(expectedID), nil, &v)
		if err != nil {
			return Effect{}, err
		}
		if v.ID != expectedID || v.Status == "cancelled" || v.ExtendedProperties.Private["continuum"] != r.ID {
			return Effect{}, errors.New("Calendar event identity could not be verified")
		}
		start, startErr := time.Parse(time.RFC3339, p.Start)
		end, endErr := time.Parse(time.RFC3339, p.End)
		evStart, evStartErr := time.Parse(time.RFC3339, v.Start.DateTime)
		evEnd, evEndErr := time.Parse(time.RFC3339, v.End.DateTime)
		actual := make([]string, 0, len(v.Attendees))
		approved := make([]string, 0, len(p.Attendees))
		for _, attendee := range v.Attendees {
			actual = append(actual, strings.ToLower(attendee.Email))
		}
		for _, addr := range p.Attendees {
			approved = append(approved, strings.ToLower(addr))
		}
		slices.Sort(actual)
		slices.Sort(approved)
		if startErr != nil || endErr != nil || evStartErr != nil || evEndErr != nil || v.Summary != p.Title || v.Description != p.Body ||
			!start.Equal(evStart) || !end.Equal(evEnd) || !slices.Equal(actual, approved) {
			return Effect{}, errors.New("Calendar event fields differ from the approved payload")
		}
		synced := NormalizeCalendarEvent(p.Calendar, v.CalendarEvent)
		safeURL := core.SanitizeDisplayURL(v.HTMLLink)
		synced.URL = safeURL
		return Effect{
			Ref:    v.ID,
			Result: map[string]any{"verification": msg, "url": safeURL},
			Synced: &synced,
		}, nil
	case "github.issue.update":
		var v GitIssue
		if err := s.GitHubActionRequest(ctx, tok, http.MethodGet, GitHubActionIssues(p)+"/"+p.Number, nil, &v); err != nil {
			return Effect{}, err
		}
		if !IsGitHubIssueTarget(v, p.Number) || v.Title != p.Title || v.Body != p.Body || !strings.EqualFold(v.State, p.Status) {
			return Effect{}, errors.New("GitHub issue or its fields differ from the approved update")
		}
		synced := NormalizeGitHubIssue(p.Repository, c.Account, v)
		safeURL := core.SanitizeDisplayURL(v.HTMLURL)
		synced.URL = safeURL
		return Effect{
			Ref:    fmt.Sprint(v.Number),
			Result: map[string]any{"verification": "GitHub confirmed the updated issue", "url": safeURL},
			Synced: &synced,
		}, nil
	case "calendar.delete":
		var v CalendarEvent
		events := CalendarBase + "/calendars/" + url.PathEscape(p.Calendar) + "/events"
		err := s.ProviderRequest(ctx, tok, "GET", events+"/"+url.PathEscape(p.EventID), nil, &v)
		if IsHTTP(err, http.StatusNotFound) || IsHTTP(err, http.StatusGone) {
			var access struct{ AccessRole string }
			if err := s.ProviderRequest(ctx, tok, "GET", events+"?maxResults=1&fields=accessRole", nil, &access); err != nil ||
				(access.AccessRole != "owner" && access.AccessRole != "writer") {
				return Effect{}, errors.New("Access to the approved calendar could not be verified")
			}
			synced := NormalizeCalendarEvent(p.Calendar, CalendarEvent{ID: p.EventID, Status: "cancelled"})
			return Effect{
				Ref:    p.EventID,
				Result: map[string]any{"verification": "Event was deleted from the selected calendar"},
				Synced: &synced,
			}, nil
		}
		if err != nil {
			return Effect{}, err
		}
		if v.ID == p.EventID && v.Status == "cancelled" {
			synced := NormalizeCalendarEvent(p.Calendar, v)
			safeURL := core.SanitizeDisplayURL(v.HTMLLink)
			synced.URL = safeURL
			return Effect{
				Ref:    p.EventID,
				Result: map[string]any{"verification": "Event was deleted from the selected calendar", "url": safeURL},
				Synced: &synced,
			}, nil
		}
		return Effect{}, errors.New("Calendar event still exists")
	case "github.issue", "github.comment":
		root := GitHubActionIssues(p)
		slugRoot := GHBase + "/repos/" + p.Repository + "/issues"
		type receipt struct {
			ID          int64
			Number      int
			Body, Title string
			State       string
			UpdatedAt   string `json:"updated_at"`
			User        GitUser
			Assignees   []GitUser
			HTMLURL     string    `json:"html_url"`
			IssueURL    string    `json:"issue_url"`
			PullRequest *struct{} `json:"pull_request"`
		}
		githubSource := func(v receipt) *memory.Source {
			safeURL := core.SanitizeDisplayURL(v.HTMLURL)
			if r.Tool == "github.comment" {
				src := NormalizeGitHubComment(p.Repository, "/issues/comments", "discussion", GitComment{
					ID: v.ID, Body: v.Body, HTMLURL: safeURL, UpdatedAt: v.UpdatedAt, User: v.User,
				})
				return &src
			}
			state := v.State
			if state == "" {
				state = "open"
			}
			src := NormalizeGitHubIssue(p.Repository, c.Account, GitIssue{
				Number: v.Number, Title: v.Title, Body: v.Body, State: state, HTMLURL: safeURL, UpdatedAt: v.UpdatedAt, Assignees: v.Assignees,
			})
			return &src
		}
		matchRef := func(v receipt) string {
			if v.ID <= 0 || v.Body != p.Body+"\n\n"+Marker(r.ID) {
				return ""
			}
			if r.Tool == "github.comment" {
				if strings.EqualFold(v.IssueURL, root+"/"+p.Number) || strings.EqualFold(v.IssueURL, slugRoot+"/"+p.Number) {
					return fmt.Sprint(v.ID)
				}
			} else if v.Number > 0 && v.PullRequest == nil && v.Title == p.Title {
				return fmt.Sprint(v.Number)
			}
			return ""
		}
		if r.Ref != "" {
			endpoint := root + "/" + r.Ref
			if r.Tool == "github.comment" {
				endpoint = root + "/comments/" + r.Ref
			}
			var v receipt
			e := s.GitHubActionRequest(ctx, tok, http.MethodGet, endpoint, nil, &v)
			if e != nil {
				return Effect{}, e
			}
			if matchRef(v) == r.Ref {
				return Effect{Ref: r.Ref, Result: map[string]any{"verification": "GitHub confirmed the approved content", "url": core.SanitizeDisplayURL(v.HTMLURL)}, Synced: githubSource(v)}, nil
			}
		} else {
			endpoint := root + "?state=all&sort=created&direction=desc&per_page=100"
			if r.Tool == "github.comment" {
				endpoint = root + "/" + p.Number + "/comments?per_page=100"
			}
			findMarker := func(listURL string) (receipt, error) {
				var candidate receipt
				for page := 1; page <= 4; page++ {
					var list []receipt
					if err := s.GitHubActionRequest(ctx, tok, http.MethodGet, fmt.Sprintf("%s&page=%d", listURL, page), nil, &list); err != nil {
						return receipt{}, err
					}
					for _, v := range list {
						if r.Tool == "github.issue" && v.PullRequest != nil || !strings.Contains(v.Body, Marker(r.ID)) {
							continue
						}
						if v.ID <= 0 || candidate.ID != 0 && candidate.ID != v.ID {
							return receipt{}, errors.New("No unique GitHub receipt was found")
						}
						candidate = v
					}
					if len(list) < 100 {
						return candidate, nil
					}
				}
				return receipt{}, errors.New("Could not establish GitHub receipt uniqueness within the search limit")
			}
			scanURL := func(skew time.Duration) string {
				since := url.QueryEscape(r.Started.Add(-skew).UTC().Format(time.RFC3339))
				return endpoint + "&since=" + since
			}
			lookup := endpoint
			if !r.Started.IsZero() {
				lookup = scanURL(2 * time.Minute)
			}
			candidate, err := findMarker(lookup)
			if !r.Started.IsZero() && err == nil && candidate.ID == 0 {
				// Keep unrelated history out of the fallback for a skewed provider clock.
				candidate, err = findMarker(scanURL(24 * time.Hour))
			}
			if err != nil {
				return Effect{}, err
			}
			if ref := matchRef(candidate); ref != "" {
				return Effect{Ref: ref, Result: map[string]any{"verification": "Recovered the approved GitHub content", "url": core.SanitizeDisplayURL(candidate.HTMLURL)}, Synced: githubSource(candidate)}, nil
			}
		}
	}
	return Effect{}, errors.New("Provider outcome could not be verified")
}

// WriteEffectWithApproval serializes an automatic-policy re-check under the owner lock before sending an external write.
func (s *Service) WriteEffectWithApproval(ctx context.Context, c core.Connection, tok string, r tools.RunRecord) (Effect, error) {
	if !r.Automatic {
		return s.WriteEffect(ctx, c, tok, r)
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return Effect{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if err := core.LockOwner(ctx, tx, r.Owner); err != nil {
		return Effect{}, err
	}
	policy, err := core.CurrentApprovalPolicy(ctx, tx, r.Owner)
	if err != nil {
		return Effect{}, err
	}
	if !PolicyAllowsStep(policy, r.Tool) {
		return Effect{}, core.ErrAutomaticApprovalChanged
	}
	// Serialize a settings downgrade with the provider write itself.
	return s.WriteEffect(ctx, c, tok, r)
}

// FinishRun commits run state, outcome, events, workflow progression, and memory updates under the owner lock.
func (s *Service) FinishRun(ctx context.Context, j core.Job, r tools.RunRecord, state string, result Effect) error {
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, r.Owner); err != nil {
		return err
	}
	if r.Automatic && r.Tool == "task.update" && state == "verified" {
		policy, err := core.CurrentApprovalPolicy(ctx, tx, r.Owner)
		if err != nil {
			return err
		}
		if !PolicyAllowsStep(policy, r.Tool) {
			state = "failed"
			result = Effect{Result: map[string]any{"error": core.ErrAutomaticApprovalChanged.Error(), "retryable": false}}
		}
	}
	if err = s.FinalizeRun(ctx, tx, j, r, state, result); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// FinalizeRun writes final run state/outcome, advances/stops workflows, records coding/provider memory, and audits within tx.
func (s *Service) FinalizeRun(ctx context.Context, tx pgx.Tx, j core.Job, r tools.RunRecord, state string, result Effect) error {
	raw, _ := json.Marshal(result.Result)
	err := tx.QueryRow(ctx, `UPDATE runs SET state=CASE WHEN state='cancelled' AND $3<>'uncertain' THEN state ELSE $3 END,
 provider_ref=CASE WHEN $4='' THEN provider_ref ELSE $4 END,outcome=$5
 WHERE owner=$1 AND id=$2 AND (state='executing' OR state='cancelled' AND tool = ANY($8))
 AND EXISTS(SELECT 1 FROM jobs WHERE id=$6 AND lease_token=$7 AND active)
 RETURNING state`, r.Owner, r.ID, state, result.Ref, raw, j.ID, j.Lease, core.AwaitsReceiptOnCancelTools()).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if result.AfterState != nil {
		if err = result.AfterState(ctx, tx, state); err != nil {
			return err
		}
	}
	eventData := map[string]string{"receipt": result.Ref}
	if state == "waiting" {
		if tr, ok := result.Result["takeoverReason"].(string); ok && strings.TrimSpace(tr) != "" {
			if s.deps.RedactComputerUseText != nil {
				tr = s.deps.RedactComputerUseText(tr)
			}
			eventData["takeoverReason"] = tr
		}
	}
	if err = core.RecordRunEvent(ctx, tx, r.Owner, r.ID, state, eventData); err != nil {
		return err
	}
	if state == "verified" && result.Synced != nil && r.Connection != "" {
		if err = s.ReconcileVerifiedReceiptMemory(ctx, tx, r, *result.Synced); err != nil {
			return err
		}
	}
	if r.Workflow != "" && (state == "verified" || state == "observed" && r.Tool == "coding.run") {
		if err = s.deps.AdvanceWorkflow(ctx, tx, r); err != nil {
			return err
		}
	}
	if r.Workflow != "" && (state == "failed" || state == "cancelled" || state == "expired") {
		if err = s.deps.PropagateWorkflowStop(ctx, tx, r, state); err != nil {
			return err
		}
	}
	if r.Tool == "coding.run" {
		model, _ := result.Result["model"].(string)
		if model == "" {
			model = r.Payload.Model
		}
		provider, _ := result.Result["provider"].(string)
		if provider == "" {
			provider = r.Payload.Agent
		}
		if state == "uncertain" {
			// Retain coding reservations (concurrency slot and cost allowance) until termination is confirmed
			// or the reservation expires, while still recording any captured partial usage.
			if _, _, _, _, hasUsage := core.ExtractOutcomeUsageWithCost(provider, result.Result); hasUsage {
				if _, err = core.RecordUncertainCodingUsage(ctx, tx, r.Owner, r.ID, model, provider, result.Result); err != nil {
					return err
				}
			}
		} else {
			failed := state == "failed"
			if _, err = core.ReconcileCodingBudget(ctx, tx, r.Owner, r.ID, model, provider, result.Result, failed); err != nil {
				return err
			}
		}
	}
	if r.Tool == "coding.run" && state == "observed" {
		if err = s.deps.RecordCodingRunHandoff(ctx, tx, r, result.Result); err != nil {
			return err
		}
	}
	if r.Tool == "coding.apply" && state == "verified" {
		if err = s.deps.RecordCodingApplyMemory(ctx, tx, r, result.Result); err != nil {
			return err
		}
	}
	if state == "verified" && r.Task != "" && r.Workflow == "" && r.Tool != "settings.update" {
		next := ""
		switch r.Tool {
		case "task.update":
			next = r.Payload.Status
		case "email.draft", "file.create", "file.edit", "file.mkdir", "file.move", "github.issue":
			next = "in_progress"
		case "email.send", "github.comment":
			next = "waiting"
		case "calendar.delete", "coding.apply":
			next = "awaiting_review"
		case "github.issue.update":
			if r.Payload.Status == "closed" {
				next = "awaiting_review"
			} else {
				next = "in_progress"
			}
		case "calendar.create", "calendar.update":
			if len(r.Payload.Attendees) > 0 {
				next = "waiting"
			}
		}
		if _, err = tx.Exec(ctx, `WITH target AS (
 SELECT CASE WHEN $3<>'' THEN $3 WHEN t.kind='scheduling' THEN 'completed' ELSE 'in_progress' END AS status
 FROM tasks t WHERE t.owner=$1 AND t.id=$2
 ), t AS (
 UPDATE tasks SET status=(SELECT status FROM target),updated_at=now()
 WHERE owner=$1 AND id=$2 AND (status NOT IN('dismissed','completed') OR $5::boolean)
 AND status IS DISTINCT FROM (SELECT status FROM target) RETURNING id,status
 )
 INSERT INTO task_events(owner,task,status,reason) SELECT $1,id,status,$4 FROM t`, r.Owner, r.Task, next, "Verified run "+r.ID, r.Tool == "task.update"); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, r.Owner, r.Tool+" • "+state); err != nil {
		return err
	}
	return nil
}

// ShouldSkipSyncedSource reports whether a source should be excluded by connection filters or retention settings.
func ShouldSkipSyncedSource(provider string, cfg core.ConnectionConfig, p core.Settings, src memory.Source) bool {
	return memory.SourceExcluded(src.Title, src.Body, cfg.Exclude) ||
		(provider != "files" && !src.At.IsZero() && src.At.Before(time.Now().AddDate(0, 0, -p.RetentionDays)))
}

// ReconcileVerifiedReceiptMemory ingests a read-back verified source into memory without deleting cascading source rows.
func (s *Service) ReconcileVerifiedReceiptMemory(ctx context.Context, tx pgx.Tx, r tools.RunRecord, synced memory.Source) error {
	var connProvider string
	var connCfgRaw, userSettingsRaw []byte
	err := tx.QueryRow(ctx, `SELECT c.provider,c.config,u.settings
 FROM connections c JOIN users u ON u.id=c.owner WHERE c.owner=$1 AND c.id=$2`, r.Owner, r.Connection).Scan(&connProvider, &connCfgRaw, &userSettingsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if connProvider == "" || connProvider == "demo" {
		return nil
	}
	var connCfg core.ConnectionConfig
	if len(connCfgRaw) > 0 {
		if err = json.Unmarshal(connCfgRaw, &connCfg); err != nil {
			return err
		}
	}
	userCfg := core.DefaultSettings()
	if len(userSettingsRaw) > 0 {
		if err = json.Unmarshal(userSettingsRaw, &userCfg); err != nil {
			return err
		}
	}
	// Never physically delete sources inside run finalization (cascade would erase run/workflow rows).
	if synced.Deleted || ShouldSkipSyncedSource(connProvider, connCfg, userCfg, synced) {
		return nil
	}
	var srcID, oldHash string
	err = tx.QueryRow(ctx, `SELECT id::text,content_hash FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3`,
		r.Owner, r.Connection, synced.ID).Scan(&srcID, &oldHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err = memory.Ingest(ctx, tx, r.Owner, r.Connection, connProvider, userCfg.Timezone, synced, s.IngestFileFacts); err != nil {
		return err
	}
	if r.Workflow == "" || oldHash == "" {
		return nil
	}
	var newHash string
	err = tx.QueryRow(ctx, `SELECT content_hash FROM sources WHERE owner=$1 AND id=$2::uuid`, r.Owner, srcID).Scan(&newHash)
	if errors.Is(err, pgx.ErrNoRows) || newHash == "" || newHash == oldHash {
		return err
	}
	return core.RecordRunEvent(ctx, tx, r.Owner, r.ID, "receipt_synced", map[string]string{
		"source": srcID, "old_hash": oldHash, "new_hash": newHash,
	})
}

// IngestSyncedSource skips or tombstones excluded sources and ingests the item into memory.
func (s *Service) IngestSyncedSource(ctx context.Context, tx pgx.Tx, owner, connID, provider string, cfg core.ConnectionConfig, p core.Settings, src memory.Source) error {
	if ShouldSkipSyncedSource(provider, cfg, p, src) {
		src.Deleted = true
	}
	return memory.Ingest(ctx, tx, owner, connID, provider, p.Timezone, src, s.IngestFileFacts)
}
