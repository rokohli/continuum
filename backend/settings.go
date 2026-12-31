package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"continuum/internal/actions"
	"continuum/internal/core"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

type weekdayHours = core.WeekdayHours

type settings = core.Settings

func defaults() settings { return core.DefaultSettings() }

func validApprovalPolicy(policy string) bool {
	return policy == "ask" || policy == "local" || policy == "full"
}

func isLocalPolicyTool(tool string) bool { return tools.IsLocalPolicyTool(tool) }

func policyAllowsStep(policy, tool string) bool { return actions.PolicyAllowsStep(policy, tool) }

func policyAllowsWorkflow(policy string, steps []preparedWorkflowStep) bool {
	return actions.PolicyAllowsWorkflow(policy, steps)
}

const autoExternalDailyLimit = core.AutoExternalDailyLimit

func reserveAutomaticExternalActions(ctx context.Context, tx pgx.Tx, owner string, requested int) (bool, error) {
	return core.ReserveAutomaticExternalActions(ctx, tx, owner, requested)
}

func currentApprovalPolicy(ctx context.Context, tx pgx.Tx, owner string) (policy string, err error) {
	return core.CurrentApprovalPolicy(ctx, tx, owner)
}

func (a *app) loadSettings(ctx context.Context, owner string) (settings, error) {
	p := defaults()
	var raw []byte
	err := a.db.QueryRow(ctx, "SELECT settings FROM users WHERE id=$1", owner).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	return p, err
}

func (a *app) settings(w http.ResponseWriter, r *http.Request) {
	ctx, owner := r.Context(), uid(r)
	p, err := a.loadSettings(ctx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	if q := r.URL.Query().Get("lifecycle"); q == "1" || q == "true" {
		lifecycle, err := a.collectModelLifecycle(ctx, owner, p)
		if err != nil {
			internal(w, err)
			return
		}
		encode(w, 200, struct {
			settings
			Lifecycle *modelLifecycle `json:"lifecycle"`
		}{settings: p, Lifecycle: &lifecycle})
		return
	}
	encode(w, 200, p)
}

func (a *app) setApprovalPolicy(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ApprovalPolicy string `json:"approvalPolicy"`
	}
	if !decode(w, r, &input) {
		return
	}
	if !validApprovalPolicy(input.ApprovalPolicy) {
		fail(w, 400, "Choose ask, local, or full approval policy")
		return
	}
	ctx, owner := r.Context(), uid(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	p := defaults()
	if err = tx.QueryRow(ctx, `UPDATE users SET settings=settings||jsonb_build_object('approvalPolicy',$2::text) WHERE id=$1 RETURNING settings`, owner, input.ApprovalPolicy).Scan(&p); err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Approval policy set to "+input.ApprovalPolicy)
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

var modelRE = regexp.MustCompile(`^[a-zA-Z0-9._:/-]{0,120}$`)

func (a *app) saveSettings(w http.ResponseWriter, r *http.Request) {
	input := struct {
		settings
		ResetWeekdayHours bool `json:"resetWeekdayHours"`
		Reindex           bool `json:"reindex"`
	}{settings: defaults()}
	if !decode(w, r, &input) {
		return
	}
	p := input.settings
	if p.ApprovalPolicy == "" {
		p.ApprovalPolicy = "ask"
	}
	if input.ResetWeekdayHours && p.WeekdayHours != nil {
		fail(w, 400, "Choose custom weekday hours or reset to the default window")
		return
	}
	if _, _, ok := p.WeekdayHours.Clocks(); !ok {
		fail(w, 400, "Choose a weekday start time before the end time")
		return
	}
	_, zoneErr := time.LoadLocation(p.Timezone)
	if zoneErr != nil || p.Timezone == "Local" || !modelRE.MatchString(p.Model) || !modelRE.MatchString(p.EmbeddingModel) ||
		(p.Inference != "off" && p.Inference != "ollama" && p.Inference != "cloud") ||
		!validApprovalPolicy(p.ApprovalPolicy) ||
		p.RetentionDays < 7 || p.RetentionDays > 3650 || p.SyncMinutes < 5 || p.SyncMinutes > 1440 || p.DailyCents < 0 || p.DailyCents > 100000 ||
		p.DailyTokens < 0 || p.DailyTokens > 1000000000 || p.MaxConcurrentCoding < 0 || p.MaxConcurrentCoding > 100 ||
		!(codingProvider(p.CodingProvider) || p.CodingProvider == "auto") || p.CodingMinutes < 1 || p.CodingMinutes > 30 {
		fail(w, 400, "Invalid settings")
		return
	}
	if p.EmbeddingModel != "" && isRemoteOllamaName(p.EmbeddingModel) {
		fail(w, 400, "Embedding model must be a local Ollama model, not a cloud-proxied model")
		return
	}
	if p.Inference == "ollama" && p.Model != "" && isRemoteOllamaName(p.Model) {
		fail(w, 400, "Local Ollama cannot use a cloud-proxied model; choose a local model or switch inference to Hosted with consent")
		return
	}
	if p.Inference == "cloud" && (os.Getenv("CLOUD_MODEL_KEY") == "" || os.Getenv("CLOUD_MODEL_CENTS_PER_CALL") == "" ||
		p.Model != os.Getenv("CLOUD_MODEL_NAME")) {
		fail(w, 400, "Cloud inference requires configured credentials, model, and per-call cost ceiling")
		return
	}
	ctx := r.Context()
	owner := uid(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	prev := defaults()
	var prevRaw []byte
	if err = tx.QueryRow(ctx, `SELECT settings FROM users WHERE id=$1`, owner).Scan(&prevRaw); err != nil {
		internal(w, err)
		return
	}
	if err = json.Unmarshal(prevRaw, &prev); err != nil {
		internal(w, err)
		return
	}
	raw, _ := json.Marshal(p)
	err = tx.QueryRow(ctx, `UPDATE users SET settings=(CASE WHEN $3 THEN settings-'weekdayHours' ELSE settings END)||$2::jsonb,
 retention_check_at=now() WHERE id=$1 RETURNING settings`, owner, raw, input.ResetWeekdayHours).Scan(&p)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE connections SET next_sync=now() WHERE owner=$1`, owner)
	}
	embeddingChanged := strings.TrimSpace(p.EmbeddingModel) != strings.TrimSpace(prev.EmbeddingModel)
	if err == nil && strings.TrimSpace(p.EmbeddingModel) == "" {
		_, err = tx.Exec(ctx, `UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL WHERE owner=$1 AND kind='embed' AND active`, owner)
	} else if err == nil && (embeddingChanged || input.Reindex) {
		if err = enqueueEmbedJobsTx(ctx, tx, owner); err != nil {
			internal(w, err)
			return
		}
		auditMsg := "Embedding reindex queued for " + p.EmbeddingModel
		if embeddingChanged {
			auditMsg = "Embedding model changed to " + p.EmbeddingModel
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, auditMsg)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,'Settings updated')`, owner)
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

func (a *app) applySettingsAction(ctx context.Context, owner string, upd settingsAction) (settings, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return settings{}, err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		return settings{}, err
	}
	patch := map[string]any{}
	if upd.Timezone != "" {
		patch["timezone"] = upd.Timezone
	}
	if upd.WeekdayHours != nil {
		patch["weekdayHours"] = upd.WeekdayHours
	}
	if upd.SyncMinutes != 0 {
		patch["syncMinutes"] = upd.SyncMinutes
	}
	if upd.RetentionDays != 0 {
		patch["retentionDays"] = upd.RetentionDays
	}
	if upd.CodingMinutes != 0 {
		patch["codingMinutes"] = upd.CodingMinutes
	}
	if upd.CodingProvider != "" {
		patch["codingProvider"] = upd.CodingProvider
	}
	raw, _ := json.Marshal(patch)
	updated := defaults()
	if err = tx.QueryRow(ctx, `UPDATE users SET settings=(CASE WHEN $3 THEN settings-'weekdayHours' ELSE settings END)||$2::jsonb,
 retention_check_at=now() WHERE id=$1 RETURNING settings`, owner, raw, upd.ResetWeekdayHours).Scan(&updated); err != nil {
		return settings{}, err
	}
	if upd.SyncMinutes != 0 {
		if _, err = tx.Exec(ctx, `UPDATE connections SET next_sync=now() WHERE owner=$1`, owner); err != nil {
			return settings{}, err
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,'Settings updated via approved action')`, owner); err != nil {
		return settings{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return settings{}, err
	}
	return updated, nil
}
