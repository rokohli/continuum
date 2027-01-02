package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"continuum/internal/actions"
	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

const browserObservationTTL = 10 * time.Minute

func persistBrowserObservationTx(ctx context.Context, tx pgx.Tx, r runRecord, redacted map[string]any) error {
	domHash, _ := redacted["domHash"].(string)
	domHash = strings.ToLower(strings.TrimSpace(domHash))
	if !tools.SHA256RE.MatchString(domHash) {
		return nil
	}
	if takeover, _ := redacted["takeoverRequired"].(bool); takeover {
		return nil
	}
	hostID := strings.ToLower(strings.TrimSpace(r.Payload.HostID))
	if !core.UUIDRE.MatchString(hostID) {
		return nil
	}
	policyVersion, err := strconv.Atoi(strings.TrimSpace(r.Payload.Expected))
	if err != nil || policyVersion <= 0 {
		return nil
	}
	origin, cleanURL, ok := execengine.NormalizeComputerUseDestinationURL(r.Payload.URL)
	if !ok {
		return nil
	}
	cleanURL = execengine.PreserveSafeURLFragment(r.Payload.URL, cleanURL)
	parsed, err := url.Parse(origin)
	if err != nil || !execengine.IsLoopbackHostname(parsed.Hostname()) {
		return nil
	}
	profileID := strings.ToLower(strings.TrimSpace(r.Payload.ProfileID))
	if !execengine.IsIsolatedBrowserProfile(profileID) {
		return nil
	}
	if rawObsURL, _ := redacted["url"].(string); strings.TrimSpace(rawObsURL) != "" {
		rOrigin, rClean, rOK := execengine.NormalizeComputerUseDestinationURL(rawObsURL)
		if !rOK || rOrigin != origin {
			return nil
		}
		_ = rClean
	}
	// Ensure the host belongs to this owner before recording an eligible observation.
	var hostProfile string
	err = tx.QueryRow(ctx, `SELECT profile_id FROM computer_use_hosts WHERE owner=$1 AND id=$2`, r.Owner, hostID).Scan(&hostProfile)
	if err != nil || !strings.EqualFold(hostProfile, profileID) {
		return nil
	}
	// ON CONFLICT DO NOTHING makes receipt replay idempotent and prevents extending expires_at.
	_, err = tx.Exec(ctx, `INSERT INTO browser_observations(
 owner,inspect_run_id,host_id,profile_id,origin,normalized_url,dom_hash,policy_version,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,now()+$9*interval '1 second')
 ON CONFLICT (owner, inspect_run_id) DO NOTHING`,
		r.Owner, r.ID, hostID, strings.ToLower(strings.TrimSpace(hostProfile)), origin, cleanURL, domHash, policyVersion, int(browserObservationTTL/time.Second))
	return err
}

func (a *app) finishBrowserInspectReceipt(ctx context.Context, j job, r runRecord, b []byte) error {
	var receipt struct {
		Status string         `json:"status"`
		Result map[string]any `json:"result"`
	}
	if jsonErr := json.Unmarshal(b, &receipt); jsonErr != nil {
		return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{
			"error":     "Browser runner returned an unreadable receipt",
			"retryable": false,
		}})
	}
	redacted := execengine.RedactBrowserInspectReceipt(receipt.Result)
	state := strings.TrimSpace(receipt.Status)
	if takeover, _ := redacted["takeoverRequired"].(bool); takeover || state == "owner_takeover_required" {
		state = "waiting"
		redacted["takeoverRequired"] = true
		redacted["text"] = ""
		if tr, _ := redacted["takeoverReason"].(string); strings.TrimSpace(tr) == "" {
			redacted["takeoverReason"] = "authentication_required"
		} else {
			redacted["takeoverReason"] = execengine.RedactComputerUseText(tr)
		}
	} else {
		switch state {
		case "observed":
			if rawOrigin, _ := redacted["origin"].(string); strings.TrimSpace(rawOrigin) != "" {
				if pOrigin, _, ok := execengine.NormalizeComputerUseDestinationURL(r.Payload.URL); ok {
					if rOrigin, rOK := execengine.NormalizeComputerUseOrigin(rawOrigin); !rOK || rOrigin != pOrigin {
						state = "failed"
						redacted["error"] = "Browser inspection receipt origin did not match the requested destination"
						redacted["retryable"] = false
						delete(redacted, "domHash")
					}
				}
			}
		case "stale_observation":
			state = "failed"
			redacted["retryable"] = false
			redacted["failureCode"] = "stale_observation"
			if _, hasErr := redacted["error"]; !hasErr {
				redacted["error"] = "Page changed during inspection. Inspect the page again."
			}
			redacted["nextStep"] = "Inspect the page again before submitting."
		case "ambiguous_target":
			state = "failed"
			redacted["retryable"] = false
			redacted["failureCode"] = "ambiguous_target"
			if _, hasErr := redacted["error"]; !hasErr {
				redacted["error"] = "Target form or control is ambiguous. Inspect the page again and choose a unique target."
			}
			redacted["nextStep"] = "Inspect the page again and select a unique target."
		case "failed", "cancelled", "uncertain":
		default:
			state = "failed"
			if _, hasErr := redacted["error"]; !hasErr {
				redacted["error"] = "Invalid browser runner receipt status"
			}
			redacted["retryable"] = false
		}
	}
	return a.actions().FinishRun(ctx, j.toCore(), r, state, actions.Effect{
		Ref:    "browser:" + r.ID,
		Result: redacted,
		AfterState: func(ctx context.Context, tx pgx.Tx, finalState string) error {
			if finalState == "observed" {
				if err := persistBrowserObservationTx(ctx, tx, r, redacted); err != nil {
					return err
				}
			}
			var parentID string
			if err := tx.QueryRow(ctx, `SELECT coalesce(parent_run::text,'') FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&parentID); err == nil && core.UUIDRE.MatchString(parentID) {
				if err := reconcileParentUncertainSubmitTx(ctx, tx, r.Owner, parentID, r.ID, r.Payload, redacted, finalState); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

func (a *app) reconcileBrowserInspect(ctx context.Context, j job, r runRecord) error {
	spool := codingSpool()
	if spool == "" {
		return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
			"error": "Browser inspection receipt spool is unavailable after worker recovery",
		}})
	}
	dir := filepath.Join(spool, r.ID)
	if b, err := os.ReadFile(filepath.Join(dir, "result.json")); err == nil {
		return a.finishBrowserInspectReceipt(ctx, j, r, b)
	}
	_, reqErr := os.Stat(filepath.Join(dir, "request.json"))
	_, startedErr := os.Stat(filepath.Join(dir, "started"))
	if errors.Is(reqErr, os.ErrNotExist) && errors.Is(startedErr, os.ErrNotExist) {
		if r.State == "cancelled" {
			return nil
		}
		return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{
			"error":     "Browser inspection did not start before worker recovery",
			"retryable": false,
		}})
	}
	return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
		"error": "Browser inspection outcome is unavailable after worker recovery",
	}})
}

func (a *app) executeBrowserInspect(ctx context.Context, j job, r runRecord) error {
	fail := func(reason string, audit bool) error {
		clean := execengine.RedactComputerUseText(reason)
		if audit {
			a.auditSecurityFailure(ctx, r.Owner, "Blocked browser.inspect dispatch: "+clean)
		}
		return a.finishRun(ctx, j, r, "failed", effect{result: map[string]any{
			"error":     clean,
			"retryable": false,
		}})
	}

	rawURL := strings.TrimSpace(r.Payload.URL)
	hostID := strings.TrimSpace(r.Payload.HostID)
	profileID := strings.ToLower(strings.TrimSpace(r.Payload.ProfileID))
	if execengine.HasCredentialBearingURL(rawURL) {
		return fail("Credential-bearing URLs and sensitive query parameters are blocked", true)
	}
	origin, cleanURL, ok := execengine.NormalizeComputerUseDestinationURL(rawURL)
	if !ok {
		return fail("Destination URL uses an unsafe scheme, private network, or invalid origin", true)
	}
	cleanURL = execengine.PreserveSafeURLFragment(rawURL, cleanURL)
	parsed, _ := url.Parse(origin)
	if parsed == nil || !execengine.IsLoopbackHostname(parsed.Hostname()) {
		return fail("Slice 1 browser inspection supports loopback fixture origins only", true)
	}
	if !core.UUIDRE.MatchString(hostID) {
		return fail("Pair and select a trusted host before browser inspection", true)
	}

	policy, err := a.loadComputerUsePolicyTx(ctx, a.db, r.Owner)
	if err != nil {
		return err
	}
	var host core.ComputerUseHost
	err = a.db.QueryRow(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 AND id=$2`, r.Owner, hostID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if err != nil || host.Status != "paired" {
		return fail("Trusted host is unpaired or revoked", true)
	}
	if profileID == "" {
		profileID = host.ProfileID
	}
	if !execengine.IsIsolatedBrowserProfile(profileID) || !strings.EqualFold(profileID, host.ProfileID) {
		return fail("Personal or unpinned browser profiles are blocked", true)
	}

	sealedPolicyVersion := 0
	if strings.TrimSpace(r.Payload.Expected) != "" {
		if v, convErr := strconv.Atoi(strings.TrimSpace(r.Payload.Expected)); convErr == nil {
			sealedPolicyVersion = v
		}
	}
	status, gate, err := a.evaluateComputerUseGateTx(ctx, a.db, r.Owner, computerUseActionRequest{
		Tool:                "browser.inspect",
		Mode:                "browser",
		ActionKind:          "read",
		Operation:           "inspect",
		Destination:         cleanURL,
		HostID:              hostID,
		ProfileID:           profileID,
		SealedPolicyVersion: sealedPolicyVersion,
	})
	if err != nil {
		return err
	}
	if !policy.BrowserEnabled || !host.BrowserAllowed || policy.EmergencyStop || !policy.RuntimeAvailable || status != 200 || !gate.Allowed {
		reason := gate.Reason
		if reason == "" {
			reason = "Browser inspection is disabled or runtime is unavailable"
		}
		return fail(reason, true)
	}
	if sealedPolicyVersion > 0 && policy.PolicyVersion != sealedPolicyVersion {
		return fail("Browser policy changed before inspection dispatch", true)
	}
	if ready, reason := execengine.BrowserInspectRuntimeReady(host.ProfileID, host.Fingerprint); !ready {
		return fail(reason, true)
	}

	spool := codingSpool()
	if spool == "" {
		return fail("Isolated runner spool is not configured", true)
	}
	dir := filepath.Join(spool, r.ID)
	reqPath := filepath.Join(dir, "request.json")
	resPath := filepath.Join(dir, "result.json")
	cancelPath := filepath.Join(dir, "cancel")
	deadline := r.Expires
	if max := time.Now().Add(25 * time.Second); deadline.IsZero() || deadline.After(max) {
		deadline = max
	}

	if !r.Expires.IsZero() && !r.Expires.After(time.Now()) {
		return fail("Browser inspection execution window expired before dispatch", false)
	}
	if _, statErr := os.Stat(reqPath); errors.Is(statErr, os.ErrNotExist) {
		envelope := map[string]any{
			"id":       r.ID,
			"kind":     "browser-inspect",
			"deadline": deadline.UTC().Format(time.RFC3339),
			"action": map[string]any{
				"tool":        "browser.inspect",
				"mode":        "browser",
				"actionKind":  "read",
				"operation":   "inspect",
				"destination": cleanURL,
				"url":         cleanURL,
				"hostId":      host.ID,
				"profileId":   host.ProfileID,
			},
			"policy": map[string]any{
				"browserEnabled":  policy.BrowserEnabled,
				"desktopEnabled":  false,
				"allowWrites":     false,
				"allowDownloads":  false,
				"allowUploads":    false,
				"isolatedProfile": policy.IsolatedProfile,
				"credentialMode":  policy.CredentialMode,
				"allowedOrigins":  policy.AllowedOrigins,
				"emergencyStop":   policy.EmergencyStop,
				"policyVersion":   policy.PolicyVersion,
				"host": map[string]any{
					"id":             host.ID,
					"fingerprint":    host.Fingerprint,
					"profileId":      host.ProfileID,
					"browserAllowed": host.BrowserAllowed,
					"status":         host.Status,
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

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	lastPolicyCheck := time.Now()
	for {
		if b, readErr := os.ReadFile(resPath); readErr == nil {
			return a.finishBrowserInspectReceipt(ctx, j, r, b)
		}
		if time.Now().After(deadline) {
			_ = execengine.AtomicFile(cancelPath, nil)
			if _, startedErr := os.Stat(filepath.Join(dir, "started")); startedErr == nil {
				return a.finishRun(ctx, j, r, "uncertain", effect{result: map[string]any{
					"error": "Browser inspection timed out after runner start",
				}})
			}
			return fail("Browser runner did not pick up the inspection before timeout", false)
		}
		if time.Since(lastPolicyCheck) >= 250*time.Millisecond {
			lastPolicyCheck = time.Now()
			var runState string
			if qErr := a.db.QueryRow(ctx, `SELECT state FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&runState); qErr == nil && runState == "cancelled" {
				_ = execengine.AtomicFile(cancelPath, nil)
				return nil
			}
			curPolicy, pErr := a.loadComputerUsePolicyTx(ctx, a.db, r.Owner)
			if pErr == nil && (curPolicy.EmergencyStop || !curPolicy.BrowserEnabled || curPolicy.PolicyVersion != policy.PolicyVersion) {
				_ = execengine.AtomicFile(cancelPath, nil)
				return a.finishRun(ctx, j, r, "cancelled", effect{result: map[string]any{
					"error": "Cancelled because browser access was stopped or changed",
				}})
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
