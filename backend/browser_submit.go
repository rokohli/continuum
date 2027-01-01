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

	"continuum/internal/actions"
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

func (a *app) validateBrowserSubmit(ctx context.Context, q browserQueryer, owner string, p tools.Action, requireSeal bool, isPrepared bool) (browserSubmitValidated, int, string) {
	var out browserSubmitValidated
	denyStatus := func(code int) int {
		if isPrepared && (code == 403 || code == 409) {
			return 409
		}
		return code
	}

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
		return out, 403, "Slice 3 browser submission supports loopback fixture origins only"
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

	sealedPolicyVersion := 0
	if strings.TrimSpace(p.Expected) != "" {
		if v, convErr := strconv.Atoi(strings.TrimSpace(p.Expected)); convErr == nil {
			sealedPolicyVersion = v
		}
	}
	if requireSeal && sealedPolicyVersion <= 0 {
		return out, 403, "Browser submission requires a sealed policyVersion"
	}
	if requireSeal && strings.TrimSpace(p.ActionHash) == "" {
		return out, 403, "Browser submission requires an action approval seal"
	}

	policy, err := a.loadComputerUsePolicyTx(ctx, q, owner)
	if err != nil {
		return out, 500, "Could not load computer-use policy"
	}
	var host core.ComputerUseHost
	err = q.QueryRow(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 AND id=$2`, owner, hostID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if err != nil || host.Status != "paired" || !host.BrowserAllowed {
		return out, denyStatus(403), "Trusted host is unpaired, revoked, or not authorized for browser access"
	}
	profileID := strings.ToLower(strings.TrimSpace(p.ProfileID))
	if profileID == "" {
		profileID = strings.ToLower(strings.TrimSpace(host.ProfileID))
	}
	if !execengine.IsIsolatedBrowserProfile(profileID) || !strings.EqualFold(profileID, host.ProfileID) {
		return out, 409, "Browser profile does not match the paired isolated host"
	}

	gateStatus, gate, gateErr := a.evaluateComputerUseGateTx(ctx, q, owner, core.ComputerUseActionRequest{
		Tool:                "browser.submit",
		Mode:                "browser",
		ActionKind:          "write",
		Operation:           "submit",
		Destination:         cleanURL,
		Target:              targetSel,
		Payload:             p.FormValues,
		HostID:              host.ID,
		ProfileID:           profileID,
		ObservationRunID:    obsID,
		DOMHash:             domHash,
		ApprovalHash:        strings.TrimSpace(p.ActionHash),
		SealedPolicyVersion: sealedPolicyVersion,
	})
	if gateErr != nil {
		return out, 500, "Could not evaluate computer-use gate"
	}
	if !policy.BrowserEnabled || !host.BrowserAllowed || policy.EmergencyStop || !policy.RuntimeAvailable || gateStatus != 200 || !gate.Allowed {
		reason := gate.Reason
		if reason == "" {
			reason = "Browser submission is blocked by policy or runtime availability"
		}
		if gateStatus == 409 {
			return out, 409, execengine.RedactComputerUseText(reason)
		}
		return out, denyStatus(gateStatus), execengine.RedactComputerUseText(reason)
	}
	if sealedPolicyVersion > 0 && policy.PolicyVersion != sealedPolicyVersion {
		return out, 409, "Browser policy version changed since the proposal was sealed"
	}

	var obsHostID, obsProfileID, obsOrigin, obsCleanURL, obsDOMHash, obsRunState string
	var obsPolicyVersion int
	var obsExpiresAt time.Time
	var obsOutcomeRaw []byte
	err = q.QueryRow(ctx, `SELECT bo.host_id::text, bo.profile_id, bo.origin, bo.normalized_url, bo.dom_hash, bo.policy_version, bo.expires_at,
 r.state, r.outcome
 FROM browser_observations bo
 JOIN runs r ON (r.owner, r.id) = (bo.owner, bo.inspect_run_id)
 WHERE bo.owner=$1 AND bo.inspect_run_id=$2 AND r.tool='browser.inspect'`, owner, obsID).
		Scan(&obsHostID, &obsProfileID, &obsOrigin, &obsCleanURL, &obsDOMHash, &obsPolicyVersion, &obsExpiresAt, &obsRunState, &obsOutcomeRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, 409, "Bound browser.inspect observation is missing or legacy; inspect the page again before submitting"
	}
	if err != nil {
		return out, 500, "Could not load bound browser.inspect observation"
	}
	if obsRunState != "observed" {
		return out, 409, "Bound browser.inspect observation is not in observed state"
	}
	if !obsExpiresAt.After(time.Now()) {
		return out, 409, "Bound browser.inspect observation expired; inspect the page again before submitting"
	}
	var obsOutcome map[string]any
	if err := json.Unmarshal(obsOutcomeRaw, &obsOutcome); err != nil {
		return out, 409, "Bound browser.inspect receipt is unreadable"
	}
	if takeover, _ := obsOutcome["takeoverRequired"].(bool); takeover {
		return out, 409, "Cannot submit from an observation that stopped at an owner takeover gate"
	}
	if obsOrigin != origin || obsCleanURL != cleanURL {
		return out, 409, "Destination URL or origin does not match the bound browser.inspect observation"
	}
	if !strings.EqualFold(strings.TrimSpace(obsHostID), host.ID) || !strings.EqualFold(strings.TrimSpace(obsProfileID), host.ProfileID) {
		return out, 409, "Host or profile does not match the bound browser.inspect observation"
	}
	if obsPolicyVersion != policy.PolicyVersion {
		return out, 409, "Policy version changed since the bound browser.inspect observation"
	}
	if !tools.SHA256RE.MatchString(strings.ToLower(strings.TrimSpace(obsDOMHash))) || !strings.EqualFold(strings.TrimSpace(obsDOMHash), domHash) {
		return out, 409, "DOM hash does not match the bound browser.inspect observation"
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
		ProfileID:           strings.ToLower(strings.TrimSpace(host.ProfileID)),
		ObservationRunID:    obsID,
		DOMHash:             domHash,
		SealedPolicyVersion: policy.PolicyVersion,
	}, cleanURL, strings.ToLower(strings.TrimSpace(host.ProfileID)), policy.PolicyVersion)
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
	v, status, reason := a.validateBrowserSubmit(ctx, a.db, owner, *p, true, false)
	if status != 200 {
		return status, execengine.RedactComputerUseText(reason)
	}
	p.URL = v.cleanURL
	p.HostID = v.host.ID
	p.ProfileID = strings.ToLower(strings.TrimSpace(v.host.ProfileID))
	p.Expected = strconv.Itoa(v.policy.PolicyVersion)
	p.ObservationRunID = strings.ToLower(strings.TrimSpace(p.ObservationRunID))
	p.DOMHash = strings.ToLower(strings.TrimSpace(p.DOMHash))
	p.TargetSelector = strings.TrimSpace(p.TargetSelector)
	p.ActionHash = v.seal
	return 200, ""
}

func (a *app) validateBrowserSubmitApproval(ctx context.Context, tx pgx.Tx, owner, _ string, p tools.Action) (int, string) {
	// Verify the existing seal strictly without refreshing or mutating p.
	_, status, reason := a.validateBrowserSubmit(ctx, tx, owner, p, true, true)
	if status != 200 {
		return status, execengine.RedactComputerUseText(reason)
	}
	return 200, ""
}

func (a *app) resumeBrowserTakeover(ctx context.Context, tx pgx.Tx, owner, id, tool string, p tools.Action, until time.Time) (string, string, int, string) {
	if !until.After(time.Now()) {
		_, _ = tx.Exec(ctx, `UPDATE runs SET state='expired' WHERE owner=$1 AND id=$2 AND state IN('waiting','owner_takeover_required')`, owner, id)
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
	gateStatus, gate, gateErr := a.evaluateComputerUseGateTx(ctx, tx, owner, core.ComputerUseActionRequest{
		Tool:                "browser.inspect",
		Mode:                "browser",
		ActionKind:          "read",
		Operation:           "inspect",
		Destination:         cleanURL,
		HostID:              host.ID,
		ProfileID:           host.ProfileID,
		SealedPolicyVersion: sealedVersion,
	})
	if gateErr != nil {
		return "", "", 500, "Could not evaluate computer-use gate"
	}
	if !policy.RuntimeAvailable || gateStatus != 200 || !gate.Allowed {
		reason := gate.Reason
		if reason == "" {
			reason = "Browser inspection runtime is not ready on the runner"
		}
		if gateStatus == 403 {
			return "", "", 403, execengine.RedactComputerUseText(reason)
		}
		return "", "", 409, execengine.RedactComputerUseText(reason)
	}

	// Never blindly replay a stale browser.submit after takeover: trigger a fresh read-only observation instead.
	freshPayload := tools.Action{
		URL:       cleanURL,
		HostID:    host.ID,
		ProfileID: strings.ToLower(strings.TrimSpace(host.ProfileID)),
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
		"origin":    execengine.RedactComputerUseText(origin),
		"profileId": strings.ToLower(strings.TrimSpace(host.ProfileID)),
	}); err != nil {
		return "", "", 500, "Could not record fresh observation event"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, freshRunID); err != nil {
		return "", "", 500, "Could not enqueue fresh browser observation job"
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET state='cancelled',outcome=jsonb_set(jsonb_set(coalesce(outcome,'{}'::jsonb),
 '{summary}', to_jsonb('Resumed by running a fresh read-only observation. Review the new receipt before submitting again.'::text), true),
 '{freshObservationRunId}', to_jsonb($3::text), true) WHERE owner=$1 AND id=$2`, owner, id, freshRunID); err != nil {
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

func browserReceiptHasReadBackEvidence(redacted map[string]any) bool {
	if verified, _ := redacted["readBackVerified"].(bool); !verified {
		return false
	}
	if postHash, _ := redacted["postDomHash"].(string); tools.SHA256RE.MatchString(strings.ToLower(strings.TrimSpace(postHash))) {
		return true
	}
	if statusText, _ := redacted["statusText"].(string); strings.TrimSpace(statusText) != "" {
		return true
	}
	if confirmation, _ := redacted["confirmation"].(string); strings.TrimSpace(confirmation) != "" {
		return true
	}
	return false
}

func (a *app) reconcileBrowserRun(ctx context.Context, tx pgx.Tx, owner, id, tool string, p tools.Action) (string, string, int, string) {
	spool := codingSpool()
	if spool == "" {
		return "", "", 409, "The browser receipt spool is unavailable"
	}
	// First check whether a conclusive runner receipt is already waiting in the spool.
	if b, err := os.ReadFile(filepath.Join(spool, id, "result.json")); err == nil {
		var receipt struct {
			Status string         `json:"status"`
			Result map[string]any `json:"result"`
		}
		if json.Unmarshal(b, &receipt) == nil {
			status := strings.TrimSpace(receipt.Status)
			if tool == "browser.inspect" && (status == "observed" || status == "owner_takeover_required" || status == "failed" || status == "cancelled" || status == "stale_observation" || status == "ambiguous_target") {
				reserved, rErr := actions.ReserveRunRecovery(ctx, tx, owner, id)
				if rErr != nil {
					return "", "", 500, "Could not reserve reconciliation attempt"
				}
				if !reserved {
					return "", "", 409, "This action reached its check limit or is still running"
				}
				return "executing", "", 200, ""
			}
			if tool == "browser.submit" {
				redacted := execengine.RedactBrowserSubmitReceipt(receipt.Result)
				submitted, hasSubmitted := redacted["submitted"].(bool)
				conclusive := (status == "verified" && browserReceiptHasReadBackEvidence(redacted)) ||
					((status == "failed" || status == "cancelled") && hasSubmitted && !submitted) ||
					status == "stale_observation" || status == "ambiguous_target"
				if conclusive {
					reserved, rErr := actions.ReserveRunRecovery(ctx, tx, owner, id)
					if rErr != nil {
						return "", "", 500, "Could not reserve reconciliation attempt"
					}
					if !reserved {
						return "", "", 409, "This action reached its check limit or is still running"
					}
					return "executing", "", 200, ""
				}
			}
		}
	}

	// Missing or inconclusive receipt: perform bounded read-only reconciliation via a fresh browser.inspect.
	// NEVER re-dispatch or POST browser.submit again.
	origRawURL := strings.TrimSpace(p.URL)
	if execengine.HasCredentialBearingURL(origRawURL) {
		return "", "", 409, "Credential-bearing destination URL cannot be reconciled automatically"
	}
	origOrigin, origCleanURL, ok := execengine.NormalizeComputerUseDestinationURL(origRawURL)
	if !ok {
		return "", "", 409, "Destination URL cannot be reconciled under current origin rules"
	}
	origCleanURL = execengine.PreserveSafeURLFragment(origRawURL, origCleanURL)
	origin, cleanURL := origOrigin, origCleanURL
	if tool == "browser.submit" {
		var outcomeRaw []byte
		if err := tx.QueryRow(ctx, `SELECT coalesce(outcome,'{}'::jsonb) FROM runs WHERE owner=$1 AND id=$2`, owner, id).Scan(&outcomeRaw); err == nil {
			var outcome map[string]any
			if json.Unmarshal(outcomeRaw, &outcome) == nil {
				for _, key := range []string{"resultUrl", "url"} {
					cand, _ := outcome[key].(string)
					cand = strings.TrimSpace(cand)
					if cand == "" || execengine.HasCredentialBearingURL(cand) {
						continue
					}
					candOrigin, candClean, cOK := execengine.NormalizeComputerUseDestinationURL(cand)
					if !cOK || candOrigin != origOrigin {
						continue
					}
					candParsed, pErr := url.Parse(candOrigin)
					if pErr != nil || !execengine.IsLoopbackHostname(candParsed.Hostname()) {
						continue
					}
					origin = candOrigin
					cleanURL = execengine.PreserveSafeURLFragment(cand, candClean)
					break
				}
			}
		}
	}
	parsed, err := url.Parse(origin)
	if err != nil || !execengine.IsLoopbackHostname(parsed.Hostname()) {
		return "", "", 409, "Only loopback fixture origins can be reconciled"
	}
	hostID := strings.ToLower(strings.TrimSpace(p.HostID))
	var host core.ComputerUseHost
	err = tx.QueryRow(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 AND id=$2`, owner, hostID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if err != nil || host.Status != "paired" || !host.BrowserAllowed {
		return "", "", 409, "Trusted host is unpaired, revoked, or unavailable for read-only reconciliation"
	}
	policy, err := a.loadComputerUsePolicyTx(ctx, tx, owner)
	if err != nil {
		return "", "", 500, "Could not load computer-use policy"
	}
	gateStatus, gate, gateErr := a.evaluateComputerUseGateTx(ctx, tx, owner, core.ComputerUseActionRequest{
		Tool:        "browser.inspect",
		Mode:        "browser",
		ActionKind:  "read",
		Operation:   "inspect",
		Destination: cleanURL,
		HostID:      host.ID,
		ProfileID:   host.ProfileID,
	})
	if gateErr != nil {
		return "", "", 500, "Could not evaluate computer-use gate"
	}
	if !policy.BrowserEnabled || !host.BrowserAllowed || policy.EmergencyStop || !policy.RuntimeAvailable || gateStatus != 200 || !gate.Allowed {
		reason := gate.Reason
		if reason == "" {
			reason = "Browser inspection is unavailable under the current gate"
		}
		return "", "", 409, execengine.RedactComputerUseText(reason)
	}
	reserved, rErr := actions.ReserveRunRecovery(ctx, tx, owner, id)
	if rErr != nil {
		return "", "", 500, "Could not reserve reconciliation attempt"
	}
	if !reserved {
		return "", "", 409, "This action reached its check limit or is still running"
	}

	freshPayload := tools.Action{
		URL:       cleanURL,
		HostID:    host.ID,
		ProfileID: strings.ToLower(strings.TrimSpace(host.ProfileID)),
		Expected:  strconv.Itoa(policy.PolicyVersion),
	}
	canonical, _ := json.Marshal(freshPayload)
	freshHash := core.Digest(canonical)
	var freshRunID string
	if err := tx.QueryRow(ctx, `INSERT INTO runs(owner,tool,payload,payload_hash,state,parent_run,execute_until)
 VALUES($1,'browser.inspect',$2::jsonb,$3,'queued',$4,now()+interval '60 seconds') RETURNING id`,
		owner, canonical, freshHash, id).Scan(&freshRunID); err != nil {
		return "", "", 500, "Could not schedule read-only reconciliation inspection"
	}
	if err := core.RecordRunEvent(ctx, tx, owner, freshRunID, "queued", map[string]string{
		"actor":           "user",
		"mode":            "reconcile_uncertain",
		"reconcilesRunId": id,
		"origin":          execengine.RedactComputerUseText(origin),
		"profileId":       strings.ToLower(strings.TrimSpace(host.ProfileID)),
	}); err != nil {
		return "", "", 500, "Could not record reconciliation inspection event"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, owner, freshRunID); err != nil {
		return "", "", 500, "Could not enqueue reconciliation inspection job"
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET outcome=jsonb_set(coalesce(outcome,'{}'::jsonb),'{reconciliationRunId}',to_jsonb($3::text),true)
 WHERE owner=$1 AND id=$2 AND state='uncertain'`, owner, id, freshRunID); err != nil {
		return "", "", 500, "Could not link reconciliation inspection to uncertain run"
	}
	if err := core.RecordRunEvent(ctx, tx, owner, id, "reconciliation_requested", map[string]string{
		"actor":               "user",
		"mode":                "read_only_inspect",
		"reconciliationRunId": freshRunID,
	}); err != nil {
		return "", "", 500, "Could not record reconciliation event"
	}
	return "uncertain", freshRunID, 200, ""
}

func inspectOutcomeContainsTarget(inspectOutcome map[string]any, targetSel string) bool {
	if targetSel == "" {
		return false
	}
	matchesTarget := func(fm map[string]any) bool {
		if sel, _ := fm["selector"].(string); strings.EqualFold(strings.TrimSpace(sel), targetSel) {
			return true
		}
		if subSel, _ := fm["submitSelector"].(string); strings.EqualFold(strings.TrimSpace(subSel), targetSel) {
			return true
		}
		switch subs := fm["submitters"].(type) {
		case []map[string]string:
			for _, sm := range subs {
				if strings.EqualFold(strings.TrimSpace(sm["selector"]), targetSel) {
					return true
				}
			}
		case []map[string]any:
			for _, sm := range subs {
				if sel, _ := sm["selector"].(string); strings.EqualFold(strings.TrimSpace(sel), targetSel) {
					return true
				}
			}
		case []any:
			for _, subItem := range subs {
				if sm, ok := subItem.(map[string]any); ok {
					if sel, _ := sm["selector"].(string); strings.EqualFold(strings.TrimSpace(sel), targetSel) {
						return true
					}
				}
			}
		}
		return false
	}
	switch forms := inspectOutcome["forms"].(type) {
	case []map[string]any:
		for _, fm := range forms {
			if matchesTarget(fm) {
				return true
			}
		}
	case []any:
		for _, item := range forms {
			if fm, ok := item.(map[string]any); ok && matchesTarget(fm) {
				return true
			}
		}
	}
	return false
}

func receiptNonNegInt(m map[string]any, key string) (int, bool) {
	switch v := m[key].(type) {
	case int:
		if v >= 0 {
			return v, true
		}
	case int64:
		if v >= 0 {
			return int(v), true
		}
	case float64:
		if v >= 0 {
			return int(v), true
		}
	}
	return 0, false
}

func inspectOutcomeProvesTargetAbsent(inspectOutcome map[string]any, targetSel string) bool {
	if targetSel == "" {
		return true
	}
	if inspectOutcomeContainsTarget(inspectOutcome, targetSel) {
		return false
	}
	formLen := 0
	var formMaps []map[string]any
	switch forms := inspectOutcome["forms"].(type) {
	case []map[string]any:
		formMaps = forms
		formLen = len(forms)
	case []any:
		formLen = len(forms)
		for _, item := range forms {
			if fm, ok := item.(map[string]any); ok {
				formMaps = append(formMaps, fm)
			}
		}
	}
	if formCount, hasCount := receiptNonNegInt(inspectOutcome, "formCount"); hasCount {
		if formCount > formLen {
			return false
		}
		if formCount == 0 && formLen == 0 {
			return true
		}
	} else if _, hasComplete := inspectOutcome["formsComplete"].(bool); !hasComplete {
		// Fail closed when the receipt does not establish completeness across the full DOM.
		return false
	}
	formsComplete, hasComplete := inspectOutcome["formsComplete"].(bool)
	if !hasComplete || !formsComplete {
		return false
	}
	for _, fm := range formMaps {
		if sel, _ := fm["selector"].(string); strings.TrimSpace(sel) == "" {
			return false
		}
		subLen := 0
		switch subs := fm["submitters"].(type) {
		case []map[string]string:
			subLen = len(subs)
			for _, sm := range subs {
				if strings.TrimSpace(sm["selector"]) == "" {
					return false
				}
			}
		case []map[string]any:
			subLen = len(subs)
			for _, sm := range subs {
				if sel, _ := sm["selector"].(string); strings.TrimSpace(sel) == "" {
					return false
				}
			}
		case []any:
			subLen = len(subs)
			for _, subItem := range subs {
				sm, ok := subItem.(map[string]any)
				if !ok {
					return false
				}
				if sel, _ := sm["selector"].(string); strings.TrimSpace(sel) == "" {
					return false
				}
			}
		}
		if subCount, hasSubCount := receiptNonNegInt(fm, "submitterCount"); hasSubCount && subCount > subLen {
			return false
		}
	}
	return true
}

func isNegativeOutcomeText(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if lower == "" {
		return false
	}
	for _, neg := range []string{
		"not saved", "not submitted", "not received", "not confirmed",
		"failed", "failure", "error", "invalid", "rejected",
		"unable to", "could not", "couldn't", "cannot ", "can't ",
	} {
		if strings.Contains(lower, neg) {
			return true
		}
	}
	return false
}

func isAffirmativeConfirmationText(s string) bool {
	cleaned := strings.ReplaceAll(strings.ToLower(s), "[redacted]", " ")
	hasWord := false
	for _, r := range cleaned {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			hasWord = true
			break
		}
	}
	return hasWord && !isNegativeOutcomeText(s)
}

func reconcileParentUncertainSubmitTx(ctx context.Context, tx pgx.Tx, owner, parentID, inspectRunID string, inspectPayload tools.Action, inspectOutcome map[string]any, inspectState string) error {
	var parentTool, parentState string
	var parentPayloadRaw, parentOutcomeRaw []byte
	err := tx.QueryRow(ctx, `SELECT tool,state,payload,outcome FROM runs WHERE owner=$1 AND id=$2 FOR UPDATE`, owner, parentID).
		Scan(&parentTool, &parentState, &parentPayloadRaw, &parentOutcomeRaw)
	if errors.Is(err, pgx.ErrNoRows) || parentTool != "browser.submit" || parentState != "uncertain" {
		return nil
	}
	if err != nil {
		return err
	}
	var parentPayload tools.Action
	if err := json.Unmarshal(parentPayloadRaw, &parentPayload); err != nil {
		return nil
	}
	var parentOutcome map[string]any
	if err := json.Unmarshal(parentOutcomeRaw, &parentOutcome); err != nil || parentOutcome == nil {
		parentOutcome = map[string]any{}
	}

	verified := false
	inspectDOMHash, _ := inspectOutcome["domHash"].(string)
	inspectDOMHash = strings.ToLower(strings.TrimSpace(inspectDOMHash))
	if inspectState == "observed" && tools.SHA256RE.MatchString(inspectDOMHash) {
		takeover, _ := inspectOutcome["takeoverRequired"].(bool)
		parentOrigin, _, pOK := execengine.NormalizeComputerUseDestinationURL(parentPayload.URL)
		inspectOrigin, _, iOK := execengine.NormalizeComputerUseDestinationURL(inspectPayload.URL)
		preDOM := strings.ToLower(strings.TrimSpace(parentPayload.DOMHash))
		httpStatus := 0
		switch v := inspectOutcome["httpStatus"].(type) {
		case int:
			httpStatus = v
		case int64:
			httpStatus = int(v)
		case float64:
			httpStatus = int(v)
		}
		httpOK := httpStatus == 0 || (httpStatus >= 200 && httpStatus < 400)
		inspectAlert, _ := inspectOutcome["alertText"].(string)
		hasAlert := strings.TrimSpace(inspectAlert) != ""
		if !takeover && httpOK && !hasAlert && pOK && iOK && parentOrigin == inspectOrigin && inspectDOMHash != preDOM {
			// Require affirmative outcome evidence independently of any prior uncertain postDomHash:
			// HTTP OK, no page alert, original target form/submit control absent, explicit confirmation
			// signal present, and every non-sensitive submitted value reflected.
			targetAbsent := true
			targetSel := strings.TrimSpace(parentPayload.TargetSelector)
			if targetSel != "" {
				targetAbsent = inspectOutcomeProvesTargetAbsent(inspectOutcome, targetSel)
			}
			inspectText, _ := inspectOutcome["text"].(string)
			textLower := strings.ToLower(inspectText)
			priorAlert := ""
			if v, ok := parentOutcome["statusText"].(string); ok {
				if verifiedPrior, _ := parentOutcome["readBackVerified"].(bool); !verifiedPrior {
					priorAlert = strings.ToLower(strings.TrimSpace(v))
				}
			}
			inspectStatus, _ := inspectOutcome["statusText"].(string)
			inspectStatusLower := strings.ToLower(strings.TrimSpace(inspectStatus))
			matchesPriorAlert := len(priorAlert) >= 4 && (strings.Contains(textLower, priorAlert) || (inspectStatusLower != "" && strings.Contains(inspectStatusLower, priorAlert)))
			inspectConfirm, _ := inspectOutcome["confirmationText"].(string)
			inspectConfirmLower := strings.ToLower(strings.TrimSpace(inspectConfirm))
			confirmMatchesPriorAlert := len(priorAlert) >= 4 && inspectConfirmLower != "" && strings.Contains(inspectConfirmLower, priorAlert)
			hasConfirm := inspectConfirmLower != "" && !confirmMatchesPriorAlert && isAffirmativeConfirmationText(inspectConfirmLower)
			if !hasConfirm {
				if hint, _ := parentOutcome["confirmation"].(string); len(strings.TrimSpace(hint)) >= 4 {
					hintLower := strings.ToLower(strings.TrimSpace(hint))
					hintMatchesPriorAlert := len(priorAlert) >= 4 && strings.Contains(hintLower, priorAlert)
					if !hintMatchesPriorAlert && isAffirmativeConfirmationText(hintLower) && strings.Contains(textLower, hintLower) {
						hasConfirm = true
					}
				}
			}
			if !hasConfirm && !matchesPriorAlert && !isNegativeOutcomeText(textLower) {
				for _, marker := range []string{"confirmation", "confirmed", "saved", "received", "submitted"} {
					if strings.Contains(textLower, marker) {
						hasConfirm = true
						break
					}
				}
			}
			allValuesPresent := len(parentPayload.FormValues) > 0
			for k, v := range parentPayload.FormValues {
				if execengine.IsSensitiveFormField(k) {
					continue
				}
				val := strings.ToLower(strings.TrimSpace(v))
				if val == "" {
					continue
				}
				found := strings.Contains(textLower, val)
				if !found {
					switch fields := inspectOutcome["fields"].(type) {
					case []map[string]string:
						for _, f := range fields {
							if strings.Contains(strings.ToLower(f["value"]), val) {
								found = true
								break
							}
						}
					case []any:
						for _, item := range fields {
							if fm, ok := item.(map[string]any); ok {
								if fv, _ := fm["value"].(string); strings.Contains(strings.ToLower(fv), val) {
									found = true
									break
								}
							}
						}
					}
				}
				if !found {
					allValuesPresent = false
					break
				}
			}
			if targetAbsent && hasConfirm && allValuesPresent {
				verified = true
			}
		}
	}

	if verified {
		parentOutcome["readBackVerified"] = true
		parentOutcome["postDomHash"] = inspectDOMHash
		parentOutcome["reconciliationRunId"] = inspectRunID
		parentOutcome["reconciledByRunId"] = inspectRunID
		parentOutcome["lastReconciliationState"] = "verified"
		parentOutcome["verification"] = "Outcome verified via linked read-only inspection."
		delete(parentOutcome, "error")
		redactedOutcome := execengine.RedactBrowserSubmitReceipt(parentOutcome)
		rawOut, _ := json.Marshal(redactedOutcome)
		if _, err := tx.Exec(ctx, `UPDATE runs SET state='verified',outcome=$3 WHERE owner=$1 AND id=$2 AND state='uncertain'`, owner, parentID, rawOut); err != nil {
			return err
		}
		if err := core.RecordRunEvent(ctx, tx, owner, parentID, "verified", map[string]string{
			"mode":                "read_only_reconciliation",
			"reconciliationRunId": inspectRunID,
		}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "browser.submit • verified (read-only reconciliation)")
		return err
	}

	parentOutcome["reconciliationRunId"] = inspectRunID
	parentOutcome["lastReconciliationState"] = execengine.RedactComputerUseText(inspectState)
	redactedOutcome := execengine.RedactBrowserSubmitReceipt(parentOutcome)
	rawOut, _ := json.Marshal(redactedOutcome)
	if _, err := tx.Exec(ctx, `UPDATE runs SET outcome=$3 WHERE owner=$1 AND id=$2 AND state='uncertain'`, owner, parentID, rawOut); err != nil {
		return err
	}
	return core.RecordRunEvent(ctx, tx, owner, parentID, "reconciliation_inconclusive", map[string]string{
		"reconciliationRunId": inspectRunID,
		"inspectState":        execengine.RedactComputerUseText(inspectState),
		"reason":              "Read-only inspection did not conclusively establish submission completion",
	})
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
	state := strings.TrimSpace(receipt.Status)
	if takeover, _ := redacted["takeoverRequired"].(bool); takeover || state == "owner_takeover_required" {
		state = "waiting"
		redacted["takeoverRequired"] = true
		redacted["readBackVerified"] = false
		redacted["text"] = ""
		delete(redacted, "statusText")
		delete(redacted, "confirmation")
		delete(redacted, "fields")
		delete(redacted, "forms")
		delete(redacted, "submittedFields")
		if tr, _ := redacted["takeoverReason"].(string); strings.TrimSpace(tr) == "" {
			redacted["takeoverReason"] = "authentication_required"
		} else {
			redacted["takeoverReason"] = execengine.RedactComputerUseText(tr)
		}
	} else {
		switch state {
		case "verified":
			if !browserReceiptHasReadBackEvidence(redacted) {
				state = "uncertain"
				redacted["readBackVerified"] = false
				redacted["error"] = "Submission returned without verified post-submit read-back evidence"
			}
		case "stale_observation":
			state = "failed"
			redacted["submitted"] = false
			redacted["readBackVerified"] = false
			redacted["retryable"] = false
			redacted["failureCode"] = "stale_observation"
			if _, hasErr := redacted["error"]; !hasErr {
				redacted["error"] = "Page changed since the bound observation. Inspect the page again before preparing a new submission."
			}
			redacted["nextStep"] = "Inspect the page again before submitting."
		case "ambiguous_target":
			state = "failed"
			redacted["submitted"] = false
			redacted["readBackVerified"] = false
			redacted["retryable"] = false
			redacted["failureCode"] = "ambiguous_target"
			if _, hasErr := redacted["error"]; !hasErr {
				redacted["error"] = "Target form or submit control is missing or ambiguous. Inspect the page again and select a unique target."
			}
			redacted["nextStep"] = "Inspect the page again and select a unique target."
		case "failed", "cancelled", "uncertain":
		default:
			state = "uncertain"
			if _, hasErr := redacted["error"]; !hasErr {
				redacted["error"] = "Invalid browser submission receipt status"
			}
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
	settleBlocked := func(targetState, reason string, audit bool) error {
		clean := execengine.RedactComputerUseText(reason)
		if audit {
			a.auditSecurityFailure(ctx, r.Owner, "Blocked browser.submit dispatch: "+clean)
		}
		return a.finishRun(ctx, j, r, targetState, effect{result: map[string]any{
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

	validated, status, reason := a.validateBrowserSubmit(ctx, a.db, r.Owner, r.Payload, true, true)
	if status != 200 {
		if status == 409 {
			return settleBlocked("cancelled", reason, true)
		}
		return settleBlocked("failed", reason, status == 403)
	}

	spool := codingSpool()
	if spool == "" {
		return settleBlocked("failed", "Isolated runner spool is not configured", true)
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
				"profileId":           strings.ToLower(strings.TrimSpace(validated.host.ProfileID)),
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
			return settleBlocked("failed", "Browser runner did not pick up the submission before timeout", false)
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
