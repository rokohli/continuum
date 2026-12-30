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

	"continuum/internal/core"
	"continuum/internal/execengine"
)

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
	state := receipt.Status
	switch state {
	case "observed", "owner_takeover_required", "failed", "cancelled", "uncertain":
	default:
		state = "failed"
		if _, hasErr := redacted["error"]; !hasErr {
			redacted["error"] = "Invalid browser runner receipt status"
		}
	}
	return a.finishRun(ctx, j, r, state, effect{
		ref:    "browser:" + r.ID,
		result: redacted,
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
	status, gate, err := a.evaluateComputerUseGate(ctx, r.Owner, computerUseActionRequest{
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
	if status != 200 || !gate.Allowed {
		reason := gate.Reason
		if reason == "" {
			reason = "Browser inspection is disabled by policy"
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
			if pErr == nil && (curPolicy.EmergencyStop || !curPolicy.BrowserEnabled) {
				_ = execengine.AtomicFile(cancelPath, nil)
				return a.finishRun(ctx, j, r, "cancelled", effect{result: map[string]any{
					"error": "Cancelled because browser access was stopped or disabled",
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
