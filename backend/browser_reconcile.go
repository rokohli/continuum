package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"continuum/internal/actions"
	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

// Keep in sync with NEGATIVE_OUTCOME_RE / AFFIRMATIVE_CONFIRMATION_RE in runner/browser.mjs.
var (
	browserNegativeOutcomeRE = regexp.MustCompile(`(?i)\b(?:not|no|never|none|unable|cannot|can't|couldn't|could\s+not|didn't|did\s+not|wasn't|was\s+not|weren't|were\s+not|won't|will\s+not|failed|fail|failure|error|errors|invalid|rejected|reject|denied|deny|declined|decline|pending|unconfirmed|unsaved|unreceived|unsubmitted|retry|try\s+again|problem|issue|warning|incomplete|blocked|cancelled|canceled|timeout|timed\s+out|please\s+review|please\s+fix|please\s+enter|please\s+correct)\b`)
	browserAffirmativeConfRE = regexp.MustCompile(`(?i)\b(?:confirmation|confirmed|saved|received|submitted|accepted|completed|success|successful|successfully|thank\s+you|thanks)\b`)
	browserSimpleIDSelRE     = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9_-]*)?(#[a-zA-Z0-9_\-]+)$`)
)

func selectorsEquivalent(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	am := browserSimpleIDSelRE.FindStringSubmatch(na)
	bm := browserSimpleIDSelRE.FindStringSubmatch(nb)
	return am != nil && bm != nil && am[1] == bm[1]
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
		if sel, _ := fm["selector"].(string); selectorsEquivalent(sel, targetSel) {
			return true
		}
		if subSel, _ := fm["submitSelector"].(string); selectorsEquivalent(subSel, targetSel) {
			return true
		}
		switch subs := fm["submitters"].(type) {
		case []map[string]string:
			for _, sm := range subs {
				if selectorsEquivalent(sm["selector"], targetSel) {
					return true
				}
			}
		case []map[string]any:
			for _, sm := range subs {
				if sel, _ := sm["selector"].(string); selectorsEquivalent(sel, targetSel) {
					return true
				}
			}
		case []any:
			for _, subItem := range subs {
				if sm, ok := subItem.(map[string]any); ok {
					if sel, _ := sm["selector"].(string); selectorsEquivalent(sel, targetSel) {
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

func inspectOutcomeProvesTargetAbsent(inspectOutcome map[string]any, targetSel string, obsOutcome map[string]any) bool {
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
	// When other forms remain on the page, only conclude targetSel is absent if it maps
	// to a canonical selector recorded in the bound browser.inspect observation.
	// Arbitrary CSS aliases (e.g. form[action="/submit"]) cannot be compared by string equality.
	if len(obsOutcome) == 0 || !inspectOutcomeContainsTarget(obsOutcome, targetSel) {
		return false
	}
	return true
}

func isAffirmativeConfirmationText(s string) bool {
	cleaned := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "[redacted]", " ")
	cleaned = strings.ReplaceAll(cleaned, "\u2019", "'")
	if cleaned == "" {
		return false
	}
	if browserNegativeOutcomeRE.MatchString(cleaned) {
		return false
	}
	return browserAffirmativeConfRE.MatchString(cleaned)
}

func inspectOutcomeReflectsFormValues(inspectOutcome map[string]any, formValues map[string]string) bool {
	if len(formValues) == 0 {
		return false
	}
	inspectText, _ := inspectOutcome["text"].(string)
	textLower := strings.ToLower(inspectText)
	for k, v := range formValues {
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
			return false
		}
	}
	return true
}

// reconciliationEvidenceSatisfied enforces a strict fail-closed positive gate:
// an uncertain browser.submit may only be promoted to verified when a fresh
// same-origin read-only inspection returns an explicit HTTP 2xx/3xx status,
// a changed valid DOM hash, zero takeover/alert signals, complete DOM proof
// that the submitted target is absent, a structured affirmative confirmationText
// element (never free-form body text scanning) that does not echo a prior
// unverified alert, and every non-sensitive submitted value reflected.
func reconciliationEvidenceSatisfied(parentPayload tools.Action, parentOutcome map[string]any, obsOutcome map[string]any, inspectPayload tools.Action, inspectOutcome map[string]any, inspectState string) bool {
	if inspectState != "observed" {
		return false
	}
	inspectDOMHash := strings.ToLower(strings.TrimSpace(stringField(inspectOutcome, "domHash")))
	preDOM := strings.ToLower(strings.TrimSpace(parentPayload.DOMHash))
	if !tools.SHA256RE.MatchString(inspectDOMHash) || inspectDOMHash == preDOM {
		return false
	}
	if takeover, _ := inspectOutcome["takeoverRequired"].(bool); takeover {
		return false
	}
	parentOrigin, _, pOK := execengine.NormalizeComputerUseDestinationURL(parentPayload.URL)
	inspectOrigin, _, iOK := execengine.NormalizeComputerUseDestinationURL(inspectPayload.URL)
	if !pOK || !iOK || parentOrigin != inspectOrigin {
		return false
	}
	httpStatus, hasHTTP := receiptNonNegInt(inspectOutcome, "httpStatus")
	if !hasHTTP || httpStatus < 200 || httpStatus >= 400 {
		return false
	}
	if strings.TrimSpace(stringField(inspectOutcome, "alertText")) != "" {
		return false
	}
	if targetSel := strings.TrimSpace(parentPayload.TargetSelector); targetSel != "" {
		if !inspectOutcomeProvesTargetAbsent(inspectOutcome, targetSel, obsOutcome) {
			return false
		}
	}
	inspectConfirm := strings.TrimSpace(stringField(inspectOutcome, "confirmationText"))
	if inspectConfirm == "" {
		return false
	}
	priorAlert := ""
	if verifiedPrior, _ := parentOutcome["readBackVerified"].(bool); !verifiedPrior {
		priorAlert = strings.ToLower(strings.TrimSpace(stringField(parentOutcome, "statusText")))
	}
	if len(priorAlert) >= 4 && strings.Contains(strings.ToLower(inspectConfirm), priorAlert) {
		return false
	}
	if !isAffirmativeConfirmationText(inspectConfirm) {
		return false
	}
	return inspectOutcomeReflectsFormValues(inspectOutcome, parentPayload.FormValues)
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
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

	var obsOutcome map[string]any
	if obsID := strings.TrimSpace(parentPayload.ObservationRunID); core.UUIDRE.MatchString(obsID) {
		var obsRaw []byte
		if qErr := tx.QueryRow(ctx, `SELECT coalesce(outcome,'{}'::jsonb) FROM runs WHERE owner=$1 AND id=$2 AND tool='browser.inspect'`, owner, obsID).Scan(&obsRaw); qErr == nil {
			_ = json.Unmarshal(obsRaw, &obsOutcome)
		}
	}

	if reconciliationEvidenceSatisfied(parentPayload, parentOutcome, obsOutcome, inspectPayload, inspectOutcome, inspectState) {
		inspectDOMHash := strings.ToLower(strings.TrimSpace(stringField(inspectOutcome, "domHash")))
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
