package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

type browserSubmitValidated struct {
	policy   core.ComputerUsePolicy
	host     core.ComputerUseHost
	origin   string
	cleanURL string
	seal     string
}

type browserQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (a *app) validateBrowserSubmit(ctx context.Context, q browserQueryer, owner string, p tools.Action, requireSeal bool) (browserSubmitValidated, int, string) {
	var out browserSubmitValidated
	rawURL := strings.TrimSpace(p.URL)
	if rawURL == "" {
		return out, 403, "Browser submission requires a valid observation-bound proposal seal"
	}
	if len(rawURL) > 2048 || core.HasControlOrBidi(false, rawURL, p.HostID, p.ProfileID, p.ObservationRunID, p.DOMHash, p.TargetSelector, p.ActionHash) || core.ContainsUnsafeURI(rawURL) {
		return out, 400, "Invalid browser submission payload"
	}
	if execengine.HasCredentialBearingURL(rawURL) {
		return out, 403, "Credential-bearing URLs and sensitive query parameters are blocked"
	}
	origin, cleanURL, ok := execengine.NormalizeComputerUseDestinationURL(rawURL)
	if !ok {
		return out, 403, "Destination URL uses an unsafe scheme, private network, or invalid origin"
	}
	cleanURL = execengine.PreserveSafeURLFragment(rawURL, cleanURL)
	parsed, err := url.Parse(origin)
	if err != nil || !execengine.IsLoopbackHostname(parsed.Hostname()) {
		return out, 403, "Slice 2 browser submission supports loopback fixture origins only"
	}

	hostID := strings.ToLower(strings.TrimSpace(p.HostID))
	if !core.UUIDRE.MatchString(hostID) {
		return out, 403, "Pair and select a trusted host before browser submission"
	}
	obsID := strings.ToLower(strings.TrimSpace(p.ObservationRunID))
	if !core.UUIDRE.MatchString(obsID) {
		return out, 403, "Browser submission requires a valid observation-bound browser.inspect receipt"
	}
	domHash := strings.ToLower(strings.TrimSpace(p.DOMHash))
	if !tools.SHA256RE.MatchString(domHash) {
		return out, 403, "Browser submission requires a valid SHA-256 domHash from the bound observation"
	}
	targetSel := strings.TrimSpace(p.TargetSelector)
	if targetSel == "" || len(targetSel) > 240 {
		return out, 400, "Browser submission requires a target form or submit control selector"
	}
	if len(p.FormValues) > 20 {
		return out, 400, "Browser submission supports at most 20 form fields"
	}
	for k, v := range p.FormValues {
		if strings.TrimSpace(k) == "" || len(k) > 120 || len(v) > 2000 || core.HasControlOrBidi(true, k, v) || core.ContainsUnsafeURI(v) {
			return out, 400, "Invalid form field name or value"
		}
		if execengine.IsSensitiveFormField(k) {
			return out, 403, "Sensitive credential or payment fields cannot be submitted automatically"
		}
	}

	policy, err := a.loadComputerUsePolicyTx(ctx, q, owner)
	if err != nil {
		return out, 500, "Could not load computer-use policy"
	}
	if policy.EmergencyStop {
		return out, 403, "Computer-use emergency stop is active"
	}
	if !policy.BrowserEnabled {
		return out, 403, "Browser automation is disabled in Settings"
	}
	if !policy.AllowWrites {
		return out, 403, "Consequential browser writes are disabled in Settings"
	}
	if !policy.IsolatedProfile {
		return out, 403, "Browser automation requires an isolated profile"
	}
	if policy.CredentialMode != execengine.ComputerUseCredentialMode {
		return out, 403, "Credential handling must remain owner_takeover_only"
	}
	if !slices.Contains(policy.AllowedOrigins, origin) {
		return out, 403, "Origin " + origin + " is outside the approved site allowlist"
	}

	var host core.ComputerUseHost
	err = q.QueryRow(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 AND id=$2`, owner, hostID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if err != nil || host.Status != "paired" || !host.BrowserAllowed {
		return out, 403, "Trusted host is unpaired, revoked, or not authorized for browser access"
	}
	profileID := strings.ToLower(strings.TrimSpace(p.ProfileID))
	if profileID == "" {
		profileID = strings.ToLower(strings.TrimSpace(host.ProfileID))
	}
	if !execengine.IsIsolatedBrowserProfile(profileID) || !strings.EqualFold(profileID, host.ProfileID) {
		return out, 409, "Browser profile does not match the paired isolated host"
	}
	if ready, reason := execengine.BrowserInspectRuntimeReady(host.ProfileID, host.Fingerprint); !ready {
		return out, 409, reason
	}

	sealedPolicyVersion := 0
	if strings.TrimSpace(p.Expected) != "" {
		if v, convErr := strconv.Atoi(strings.TrimSpace(p.Expected)); convErr == nil {
			sealedPolicyVersion = v
		}
	}
	if sealedPolicyVersion > 0 && policy.PolicyVersion != sealedPolicyVersion {
		return out, 409, "Browser policy version changed since the proposal was sealed"
	}
	if requireSeal && sealedPolicyVersion <= 0 {
		return out, 403, "Browser submission requires a sealed policyVersion"
	}

	var obsState string
	var obsPayloadRaw, obsOutcomeRaw []byte
	err = q.QueryRow(ctx, `SELECT state,payload,outcome FROM runs WHERE owner=$1 AND id=$2 AND tool='browser.inspect'`, owner, obsID).
		Scan(&obsState, &obsPayloadRaw, &obsOutcomeRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, 409, "Bound browser.inspect observation was not found for this owner"
	}
	if err != nil {
		return out, 500, "Could not load bound browser.inspect observation"
	}
	if obsState != "observed" {
		return out, 409, "Bound browser.inspect observation is not in observed state"
	}
	var obsPayload tools.Action
	if err := json.Unmarshal(obsPayloadRaw, &obsPayload); err != nil {
		return out, 409, "Bound browser.inspect payload is unreadable"
	}
	var obsOutcome map[string]any
	if err := json.Unmarshal(obsOutcomeRaw, &obsOutcome); err != nil {
		return out, 409, "Bound browser.inspect receipt is unreadable"
	}
	if takeover, _ := obsOutcome["takeoverRequired"].(bool); takeover {
		return out, 409, "Cannot submit from an observation that stopped at an owner takeover gate"
	}
	obsOrigin, obsCleanURL, obsOK := execengine.NormalizeComputerUseDestinationURL(obsPayload.URL)
	if !obsOK {
		return out, 409, "Bound browser.inspect destination URL is invalid"
	}
	obsCleanURL = execengine.PreserveSafeURLFragment(obsPayload.URL, obsCleanURL)
	if obsOrigin != origin || obsCleanURL != cleanURL {
		return out, 409, "Destination URL or origin does not match the bound browser.inspect receipt"
	}
	if !strings.EqualFold(strings.TrimSpace(obsPayload.HostID), host.ID) || !strings.EqualFold(strings.TrimSpace(obsPayload.ProfileID), host.ProfileID) {
		return out, 409, "Host or profile does not match the bound browser.inspect receipt"
	}
	obsPolicyVersion, _ := strconv.Atoi(strings.TrimSpace(obsPayload.Expected))
	if obsPolicyVersion != policy.PolicyVersion {
		return out, 409, "Policy version changed since the bound browser.inspect observation"
	}
	obsDOMHash, _ := obsOutcome["domHash"].(string)
	if !tools.SHA256RE.MatchString(strings.ToLower(strings.TrimSpace(obsDOMHash))) || !strings.EqualFold(strings.TrimSpace(obsDOMHash), domHash) {
		return out, 409, "DOM hash does not match the bound browser.inspect receipt"
	}

	seal := execengine.SealComputerUseAction(core.ComputerUseActionRequest{
		Tool:                "browser.submit",
		Mode:                "browser",
		ActionKind:          "write",
		Operation:           "submit",
		Destination:         cleanURL,
		Target:              targetSel,
		Payload:             p.FormValues,
		HostID:              host.ID,
		ProfileID:           host.ProfileID,
		ObservationRunID:    obsID,
		DOMHash:             domHash,
		SealedPolicyVersion: policy.PolicyVersion,
	}, cleanURL, host.ProfileID, policy.PolicyVersion)
	if requireSeal && (strings.TrimSpace(p.ActionHash) == "" || !strings.EqualFold(strings.TrimSpace(p.ActionHash), seal)) {
		return out, 409, "Action seal mismatch: destination, payload, host, profile, observation, or policy changed"
	}

	out = browserSubmitValidated{
		policy:   policy,
		host:     host,
		origin:   origin,
		cleanURL: cleanURL,
		seal:     seal,
	}
	return out, 200, ""
}

func (a *app) validateBrowserSubmitProposal(ctx context.Context, owner string, p *tools.Action) (int, string) {
	v, status, reason := a.validateBrowserSubmit(ctx, a.db, owner, *p, true)
	if status != 200 {
		return status, reason
	}
	p.URL = v.cleanURL
	p.HostID = v.host.ID
	p.ProfileID = v.host.ProfileID
	p.Expected = strconv.Itoa(v.policy.PolicyVersion)
	p.ObservationRunID = strings.ToLower(strings.TrimSpace(p.ObservationRunID))
	p.DOMHash = strings.ToLower(strings.TrimSpace(p.DOMHash))
	p.TargetSelector = strings.TrimSpace(p.TargetSelector)
	p.ActionHash = v.seal
	return 200, ""
}

func (a *app) validateBrowserSubmitApproval(ctx context.Context, tx pgx.Tx, owner, _ string, p tools.Action) (int, string) {
	_, status, reason := a.validateBrowserSubmit(ctx, tx, owner, p, true)
	if status != 200 {
		return status, reason
	}
	return 200, ""
}

func (a *app) resumeBrowserTakeover(ctx context.Context, tx pgx.Tx, owner, id, tool string, p tools.Action, until time.Time) (string, string, int, string) {
	if !until.After(time.Now()) {
		_, _ = tx.Exec(ctx, `UPDATE runs SET state='expired' WHERE owner=$1 AND id=$2 AND state='owner_takeover_required'`, owner, id)
		return "", "", 409, "This paused browser run expired before resuming"
	}
	rawURL := strings.TrimSpace(p.URL)
	if execengine.HasCredentialBearingURL(rawURL) {
		return "", "", 403, "Credential-bearing URLs and sensitive query parameters are blocked"
	}
	origin, cleanURL, ok := execengine.NormalizeComputerUseDestinationURL(rawURL)
	if !ok {
		return "", "", 403, "Destination URL uses an unsafe scheme, private network, or invalid origin"
	}
	cleanURL = execengine.PreserveSafeURLFragment(rawURL, cleanURL)
	parsed, err := url.Parse(origin)
	if err != nil || !execengine.IsLoopbackHostname(parsed.Hostname()) {
		return "", "", 403, "Only loopback fixture origins can be resumed"
	}
	policy, err := a.loadComputerUsePolicyTx(ctx, tx, owner)
	if err != nil {
		return "", "", 500, "Could not load computer-use policy"
	}
	if policy.EmergencyStop || !policy.BrowserEnabled || !policy.IsolatedProfile || policy.CredentialMode != execengine.ComputerUseCredentialMode {
		return "", "", 403, "Browser access is stopped or disabled in Settings"
	}
	if tool == "browser.submit" && !policy.AllowWrites {
		return "", "", 403, "Consequential browser writes are disabled in Settings"
	}
	if !slices.Contains(policy.AllowedOrigins, origin) {
		return "", "", 403, "Origin " + origin + " is outside the approved site allowlist"
	}
	sealedVersion, _ := strconv.Atoi(strings.TrimSpace(p.Expected))
	if sealedVersion > 0 && policy.PolicyVersion != sealedVersion {
		return "", "", 409, "Browser policy changed since this run paused; start a fresh inspection"
	}
	hostID := strings.ToLower(strings.TrimSpace(p.HostID))
	var host core.ComputerUseHost
	err = tx.QueryRow(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 AND id=$2`, owner, hostID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if err != nil || host.Status != "paired" || !host.BrowserAllowed {
		return "", "", 403, "Trusted host is unpaired or revoked"
	}
	if !execengine.IsIsolatedBrowserProfile(host.ProfileID) {
		return "", "", 409, "Paired host profile is not isolated"
	}
	if ready, reason := execengine.BrowserInspectRuntimeReady(host.ProfileID, host.Fingerprint); !ready {
		return "", "", 409, reason
	}

	// Never blindly replay a stale browser.submit after takeover: trigger a fresh read-only observation instead.
	freshPayload := tools.Action{
		URL:       cleanURL,
		HostID:    host.ID,
		ProfileID: host.ProfileID,
		Expected:  strconv.Itoa(policy.PolicyVersion),
	}
	canonical, _ := json.Marshal(freshPayload)
	freshHash := core.Digest(canonical)
	var freshRunID string
	if err := tx.QueryRow(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state,parent_run,execute_until)
 VALUES($1,'browser.inspect',$2::jsonb,$3,'queued',$4,now()+interval '60 seconds') RETURNING id`,
		owner, canonical, freshHash, id).Scan(&freshRunID); err != nil {
		return "", "", 500, "Could not schedule fresh browser observation"
	}
	if err := core.RecordRunEvent(ctx, tx, owner, freshRunID, "queued", map[string]string{
		"actor":     "user",
		"mode":      "resume_fresh_observation",
		"origin":    origin,
		"profileId": host.ProfileID,
	}); err != nil {
		return "", "", 500, "Could not record fresh observation event"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, freshRunID); err != nil {
		return "", "", 500, "Could not enqueue fresh browser observation job"
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET state='cancelled',outcome=jsonb_build_object(
 'summary','Resumed by running a fresh read-only observation. Review the new receipt before submitting again.',
 'freshObservationRunId',$3::text) WHERE owner=$1 AND id=$2`, owner, id, freshRunID); err != nil {
		return "", "", 500, "Could not update paused run"
	}
	if err := core.RecordRunEvent(ctx, tx, owner, id, "resumed", map[string]string{
		"actor":                 "user",
		"mode":                  "fresh_observation",
		"freshObservationRunId": freshRunID,
	}); err != nil {
		return "", "", 500, "Could not record resume event"
	}
	return "cancelled", freshRunID, 200, ""
}

func (a *app) finishBrowserSubmitReceipt(ctx context.Context, j job, r runRecord, b []byte) error {
	var receipt struct {
		Status string         `json:"status"`
		Result map[string]any `json:"result"`
	}
	if jsonErr := json.Unmarshal(b, &receipt); jsonErr != nil {
		return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
			"error": "Browser runner returned an unreadable submission receipt; verify target state before retrying",
		}})
	}
	redacted := execengine.RedactBrowserSubmitReceipt(receipt.Result)
	state := receipt.Status
	switch state {
	case "verified":
		if verified, _ := redacted["readBackVerified"].(bool); !verified {
			state = "uncertain"
			redacted["error"] = "Submission returned without verified post-submit read-back evidence"
		}
	case "owner_takeover_required", "failed", "cancelled", "uncertain":
	default:
		state = "uncertain"
		if _, hasErr := redacted["error"]; !hasErr {
			redacted["error"] = "Invalid browser submission receipt status"
		}
	}
	return a.finishRun(ctx, j, r, state, effect{
		ref:    "browser-submit:" + r.ID,
		result: redacted,
	})
}

func (a *app) reconcileBrowserSubmit(ctx context.Context, j job, r runRecord) error {
	spool := codingSpool()
	if spool == "" {
		return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
			"error": "Browser submission receipt spool is unavailable after worker recovery; verify target state before retrying",
		}})
	}
	dir := filepath.Join(spool, r.ID)
	if b, err := os.ReadFile(filepath.Join(dir, "result.json")); err == nil {
		return a.finishBrowserSubmitReceipt(ctx, j, r, b)
	}
	_, reqErr := os.Stat(filepath.Join(dir, "request.json"))
	_, startedErr := os.Stat(filepath.Join(dir, "started"))
	if errors.Is(reqErr, os.ErrNotExist) && errors.Is(startedErr, os.ErrNotExist) {
		if r.State == "cancelled" {
			return a.finishRun(ctx, j, r, "cancelled", effect{result: map[string]any{
				"summary":   "Cancelled before browser submission was dispatched.",
				"submitted": false,
			}})
		}
		var retries int
		_ = a.db.QueryRow(ctx, `SELECT workflow_retries FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&retries)
		if r.State == "uncertain" || retries > 0 {
			return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
				"error": "Browser submission receipt is unavailable after recovery cleanup. Verify the target page before retrying; do not duplicate-submit.",
			}})
		}
		return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{
			"error":     "Browser submission did not start before worker recovery",
			"submitted": false,
			"retryable": false,
		}})
	}
	return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
		"error": "Browser submission outcome is uncertain after worker recovery. Verify the target page before retrying; do not duplicate-submit.",
	}})
}

func (a *app) executeBrowserSubmit(ctx context.Context, j job, r runRecord) error {
	fail := func(reason string, audit bool) error {
		clean := execengine.RedactComputerUseText(reason)
		if audit {
			a.auditSecurityFailure(ctx, r.Owner, "Blocked browser.submit dispatch: "+clean)
		}
		return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{
			"error":     clean,
			"submitted": false,
			"retryable": false,
		}})
	}

	if !r.Expires.IsZero() && !r.Expires.After(time.Now()) {
		return a.finishRun(ctx, j, r, "expired", effect{result: map[string]any{
			"error":     "Browser submission execution window expired before dispatch",
			"submitted": false,
			"retryable": false,
		}})
	}
	var runState string
	if qErr := a.db.QueryRow(ctx, `SELECT state FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&runState); qErr == nil && runState == "cancelled" {
		return a.finishRun(ctx, j, r, "cancelled", effect{result: map[string]any{
			"summary":   "Cancelled before browser submission was dispatched.",
			"submitted": false,
		}})
	}

	validated, status, reason := a.validateBrowserSubmit(ctx, a.db, r.Owner, r.Payload, true)
	if status != 200 {
		return fail(reason, status == 403 || status == 409)
	}

	spool := codingSpool()
	if spool == "" {
		return fail("Isolated runner spool is not configured", true)
	}
	dir := filepath.Join(spool, r.ID)
	reqPath := filepath.Join(dir, "request.json")
	resPath := filepath.Join(dir, "result.json")
	startedPath := filepath.Join(dir, "started")
	cancelPath := filepath.Join(dir, "cancel")

	deadline := r.Expires
	if max := time.Now().Add(30 * time.Second); deadline.IsZero() || deadline.After(max) {
		deadline = max
	}
	if !r.Expires.IsZero() && !r.Expires.After(time.Now()) {
		return a.finishRun(ctx, j, r, "expired", effect{result: map[string]any{
			"error":     "Browser submission execution window expired before dispatch",
			"submitted": false,
			"retryable": false,
		}})
	}

	if _, statErr := os.Stat(reqPath); errors.Is(statErr, os.ErrNotExist) {
		if qErr := a.db.QueryRow(ctx, `SELECT state FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&runState); qErr == nil && runState == "cancelled" {
			return a.finishRun(ctx, j, r, "cancelled", effect{result: map[string]any{
				"summary":   "Cancelled before browser submission was dispatched.",
				"submitted": false,
			}})
		}
		envelope := map[string]any{
			"id":       r.ID,
			"kind":     "browser-submit",
			"deadline": deadline.UTC().Format(time.RFC3339),
			"action": map[string]any{
				"tool":                "browser.submit",
				"mode":                "browser",
				"actionKind":          "write",
				"operation":           "submit",
				"destination":         validated.cleanURL,
				"url":                 validated.cleanURL,
				"hostId":              validated.host.ID,
				"profileId":           validated.host.ProfileID,
				"observationRunId":    strings.ToLower(strings.TrimSpace(r.Payload.ObservationRunID)),
				"domHash":             strings.ToLower(strings.TrimSpace(r.Payload.DOMHash)),
				"targetSelector":      strings.TrimSpace(r.Payload.TargetSelector),
				"target":              strings.TrimSpace(r.Payload.TargetSelector),
				"formValues":          r.Payload.FormValues,
				"approvalHash":        validated.seal,
				"sealedPolicyVersion": validated.policy.PolicyVersion,
			},
			"policy": map[string]any{
				"browserEnabled":  validated.policy.BrowserEnabled,
				"desktopEnabled":  false,
				"allowWrites":     validated.policy.AllowWrites,
				"allowDownloads":  false,
				"allowUploads":    false,
				"isolatedProfile": validated.policy.IsolatedProfile,
				"credentialMode":  validated.policy.CredentialMode,
				"allowedOrigins":  validated.policy.AllowedOrigins,
				"emergencyStop":   validated.policy.EmergencyStop,
				"policyVersion":   validated.policy.PolicyVersion,
				"host": map[string]any{
					"id":             validated.host.ID,
					"fingerprint":    validated.host.Fingerprint,
					"profileId":      validated.host.ProfileID,
					"browserAllowed": validated.host.BrowserAllowed,
					"status":         validated.host.Status,
				},
			},
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		payload, err := json.Marshal(envelope)
		if err != nil {
			return err
		}
		if err := execengine.AtomicFile(reqPath, payload); err != nil {
			return err
		}
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	lastPolicyCheck := time.Now()
	cancelRequested := false
	cancelReason := "Cancelled before browser runner started."
	for {
		if b, readErr := os.ReadFile(resPath); readErr == nil {
			return a.finishBrowserSubmitReceipt(ctx, j, r, b)
		}
		if time.Now().After(deadline) {
			_ = execengine.AtomicFile(cancelPath, nil)
			if _, startedErr := os.Stat(startedPath); startedErr == nil {
				return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
					"error": "Browser submission timed out after runner start. Verify the target page before retrying.",
				}})
			}
			if cancelRequested {
				return a.finishRun(ctx, j, r, "cancelled", effect{result: map[string]any{
					"summary":   cancelReason,
					"submitted": false,
				}})
			}
			return fail("Browser runner did not pick up the submission before timeout", false)
		}
		if !cancelRequested && time.Since(lastPolicyCheck) >= 250*time.Millisecond {
			lastPolicyCheck = time.Now()
			cancelled := false
			if qErr := a.db.QueryRow(ctx, `SELECT state FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&runState); qErr == nil && runState == "cancelled" {
				cancelled = true
			}
			if !cancelled {
				curPolicy, pErr := a.loadComputerUsePolicyTx(ctx, a.db, r.Owner)
				if pErr == nil && (curPolicy.EmergencyStop || !curPolicy.BrowserEnabled || !curPolicy.AllowWrites || curPolicy.PolicyVersion != validated.policy.PolicyVersion) {
					cancelled = true
					cancelReason = "Cancelled because browser access or policy changed."
				}
			}
			if cancelled {
				_ = execengine.AtomicFile(cancelPath, nil)
				cancelRequested = true
				continue
			}
		}
		select {
		case <-ctx.Done():
			_ = execengine.AtomicFile(cancelPath, nil)
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
