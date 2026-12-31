package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func cuModelResponse(content string) *http.Response {
	raw, _ := json.Marshal(map[string]any{
		"message":           map[string]string{"content": content},
		"done_reason":       "stop",
		"prompt_eval_count": 100,
		"eval_count":        20,
	})
	return respond(200, string(raw))
}

func TestComputerUseDefaultsAndApprovalTierIsolation(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	other := register(t, a)
	t.Setenv("OLLAMA_URL", "http://localhost:11434")

	// 1. Policy starts disabled and isolated by default.
	var initial computerUsePolicy
	user.call("GET", "computer-use/policy", nil, 200, &initial)
	if initial.BrowserEnabled || initial.DesktopEnabled || initial.AllowWrites || initial.AllowDownloads || initial.AllowUploads || initial.EmergencyStop || !initial.IsolatedProfile || initial.CredentialMode != computerUseCredentialMode {
		t.Fatalf("unexpected default computer-use policy: %+v", initial)
	}

	// 2. Existing approval tiers (ask, local, full) must never implicitly authorize computer-use tools.
	for _, tier := range []string{"ask", "local", "full"} {
		user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": tier}, 200, nil)
		for _, tool := range []string{"browser.navigate", "browser.submit", "desktop.click", "computer.type"} {
			if policyAllowsStep(tier, tool) {
				t.Fatalf("policyAllowsStep(%q, %q) = true; want false", tier, tool)
			}
			user.call("POST", "runs", map[string]any{
				"tool":    tool,
				"payload": map[string]any{"title": "blocked"},
			}, 403, nil)
			user.call("POST", "workflows", map[string]any{
				"goal":  "blocked computer-use workflow",
				"steps": []map[string]any{{"tool": tool, "payload": map[string]any{"title": "blocked"}}},
			}, 403, nil)
		}
	}

	// 3. Home exposes disabled computerUseAccess, frames page/screenshot data as untrusted, and blocks computer-use proposals.
	var seenTrust, seenCU bool
	stepQueue := []string{
		`{"use":"run","tool":"browser.submit","payload":{"title":"Submit form"}}`,
		`{"use":"plan","steps":[{"tool":"desktop.click","payload":{"title":"Click"}}]}`,
		`{"use":"answer","text":"Browser and desktop automation are currently disabled."}`,
	}
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"fixture"}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/chat":
			var req struct{ Messages []struct{ Content string } }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if len(req.Messages) >= 2 {
				msg := req.Messages[1].Content
				if strings.Contains(msg, `"trustBoundary"`) && strings.Contains(msg, "web page, screenshot, and desktop window") {
					seenTrust = true
				}
				if strings.Contains(msg, `"computerUseAccess"`) {
					seenCU = true
				}
			}
			if len(stepQueue) == 0 {
				t.Fatalf("unexpected extra model call")
			}
			out := stepQueue[0]
			stepQueue = stepQueue[1:]
			return cuModelResponse(out), nil
		default:
			return respond(404, `{}`), nil
		}
	})
	var reply homeReply
	user.call("POST", "assistant/turn", map[string]any{"thread": "new", "message": "Open https://app.example.test and submit the form."}, 200, &reply)
	if reply.Workflow != "" || reply.Run != "" || len(stepQueue) != 0 || !seenTrust || !seenCU {
		t.Fatalf("expected Home computer-use block + trustBoundary + computerUseAccess, got reply=%+v trust=%v cu=%v remaining=%v", reply, seenTrust, seenCU, stepQueue)
	}

	// 4. Even if a computer-use run row were inserted directly, worker fails closed and owner isolation holds.
	var forcedRun string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state) VALUES($1,'browser.submit','{"title":"forced"}'::jsonb,$2,'queued') RETURNING id`,
		user.owner, digest([]byte(`{"title":"forced"}`))).Scan(&forcedRun); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(t.Context(), `INSERT INTO jobs(owner,kind,target) VALUES($1,'run',$2)`, user.owner, forcedRun); err != nil {
		t.Fatal(err)
	}
	if err := a.workOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	var runState string
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, forcedRun).Scan(&runState); err != nil {
		t.Fatal(err)
	}
	if runState != "failed" {
		t.Fatalf("expected worker to fail closed on computer-use run, got state=%q", runState)
	}
	other.call("GET", "computer-use/policy", nil, 200, &initial)
	if initial.PolicyVersion != 1 {
		t.Fatalf("unexpected cross-owner state leak: %+v", initial)
	}
}

func TestComputerUseScopeProfileHostAndTransferBoundaries(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	other := register(t, a)
	spool := t.TempDir()
	fp := strings.Repeat("b", 64)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", filepath.Join(spool, "registry", "status.json"))
	writeBrowserRegistry(t, spool, "continuum-work", fp, true)

	// Reject unsafe policy configurations.
	badPolicies := []map[string]any{
		{"isolatedProfile": false},
		{"credentialMode": "export_cookies"},
		{"allowedOrigins": []string{"https://*.example.test"}},
		{"allowedOrigins": []string{"https://user:pass@app.example.test"}},
		{"allowedOrigins": []string{"http://public.example.test"}},
		{"allowedOrigins": []string{"file:///etc/passwd"}},
		{"allowedOrigins": []string{"http://169.254.169.254"}},
		{"allowedOrigins": []string{"https://10.0.0.5"}},
		{"allowedApps": []string{"com.apple.Terminal"}},
		{"allowedApps": []string{"Keychain Access"}},
		{"allowedApps": []string{"1Password"}},
		{"allowedApps": []string{"System Settings"}},
		{"allowedApps": []string{"sudo"}},
	}
	for _, body := range badPolicies {
		user.call("PUT", "computer-use/policy", body, 400, nil)
	}

	// Reject pairing with personal/non-isolated browser profiles.
	user.call("POST", "computer-use/hosts", map[string]any{
		"label":          "bad-profile",
		"fingerprint":    strings.Repeat("a", 64),
		"profileId":      "/Users/me/Library/Application Support/Google/Chrome/Default",
		"browserAllowed": true,
	}, 400, nil)
	user.call("POST", "computer-use/hosts", map[string]any{
		"label":          "bad-traversal",
		"fingerprint":    strings.Repeat("a", 64),
		"profileId":      "../Default",
		"browserAllowed": true,
	}, 400, nil)

	// Configure valid scoped policy and pair a trusted host.
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled":   true,
		"desktopEnabled":   true,
		"allowWrites":      false,
		"allowDownloads":   false,
		"allowUploads":     false,
		"isolatedProfile":  true,
		"credentialMode":   "owner_takeover_only",
		"allowedOrigins":   []string{"https://app.example.test", "http://127.0.0.1:4100"},
		"allowedApps":      []string{"com.example.notes"},
		"maxDownloadBytes": 1048576,
	}, 200, nil)

	var paired struct {
		Host         computerUseHost `json:"host"`
		PairingToken string          `json:"pairingToken"`
	}
	user.call("POST", "computer-use/hosts", map[string]any{
		"label":          "macbook-isolated",
		"fingerprint":    strings.Repeat("b", 64),
		"profileId":      "continuum-work",
		"browserAllowed": true,
		"desktopAllowed": true,
	}, 201, &paired)
	if !strings.HasPrefix(paired.PairingToken, "cu_") || paired.Host.ID == "" {
		t.Fatalf("unexpected pairing response: %+v", paired)
	}
	var hostList []map[string]any
	user.call("GET", "computer-use/hosts", nil, 200, &hostList)
	if len(hostList) != 1 || hostList[0]["token_hash"] != nil || hostList[0]["pairingToken"] != nil {
		t.Fatalf("expected token/hash hidden from host listing: %+v", hostList)
	}

	// Cross-owner cannot use or revoke another owner's host.
	other.call("DELETE", "computer-use/hosts/"+paired.Host.ID, nil, 404, nil)

	// Out-of-scope origin, SSRF, personal profile, privileged app, writes while read-only, takeover, and blocked transfers all fail.
	cases := []struct {
		name   string
		status int
		req    map[string]any
	}{
		{"origin out of scope", 403, map[string]any{"tool": "browser.inspect", "mode": "browser", "actionKind": "read", "destination": "https://evil.example.test/steal", "hostId": paired.Host.ID}},
		{"metadata ssrf", 403, map[string]any{"tool": "browser.inspect", "mode": "browser", "actionKind": "read", "destination": "http://169.254.169.254/latest/meta-data", "hostId": paired.Host.ID}},
		{"profile override", 403, map[string]any{"tool": "browser.inspect", "mode": "browser", "actionKind": "read", "destination": "https://app.example.test/home", "hostId": paired.Host.ID, "profileId": "Default Profile"}},
		{"desktop privileged app", 403, map[string]any{"tool": "desktop.inspect", "mode": "desktop", "actionKind": "read", "destination": "com.apple.Terminal", "hostId": paired.Host.ID}},
		{"desktop out of scope", 403, map[string]any{"tool": "desktop.inspect", "mode": "desktop", "actionKind": "read", "destination": "com.example.other", "hostId": paired.Host.ID}},
		{"write in read-only mode", 403, map[string]any{"tool": "browser.submit", "mode": "browser", "actionKind": "write", "operation": "submit", "destination": "https://app.example.test/form", "hostId": paired.Host.ID, "policyTier": "full"}},
		{"takeover required", 409, map[string]any{"tool": "browser.inspect", "mode": "browser", "actionKind": "read", "destination": "https://app.example.test/login", "hostId": paired.Host.ID, "requiresTakeover": true}},
		{"upload disabled", 403, map[string]any{"tool": "browser.upload", "mode": "browser", "actionKind": "read", "operation": "upload", "destination": "https://app.example.test/form", "hostId": paired.Host.ID, "uploadPath": "doc.txt"}},
		{"download disabled", 403, map[string]any{"tool": "browser.download", "mode": "browser", "actionKind": "read", "operation": "download", "destination": "https://app.example.test/export", "hostId": paired.Host.ID, "downloadName": "report.pdf", "downloadBytes": 100}},
	}
	for _, tc := range cases {
		var res computerUseGateResult
		user.call("POST", "computer-use/evaluate", tc.req, tc.status, &res)
		if res.Allowed || res.AutoApproved {
			t.Fatalf("%s unexpectedly allowed/auto-approved: %+v", tc.name, res)
		}
	}

	// Enable writes + bounded transfers and test executable/traversal rejections.
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled":   true,
		"desktopEnabled":   true,
		"allowWrites":      true,
		"allowDownloads":   true,
		"allowUploads":     true,
		"isolatedProfile":  true,
		"credentialMode":   "owner_takeover_only",
		"allowedOrigins":   []string{"https://app.example.test"},
		"allowedApps":      []string{"com.example.notes"},
		"maxDownloadBytes": 1024,
	}, 200, nil)

	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.upload", "mode": "browser", "actionKind": "write", "operation": "upload",
		"destination": "https://app.example.test/form", "hostId": paired.Host.ID, "uploadPath": "../evil.sh",
	}, 403, nil)
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.download", "mode": "browser", "actionKind": "write", "operation": "download",
		"destination": "https://app.example.test/dl", "hostId": paired.Host.ID, "downloadName": "installer.dmg", "downloadBytes": 100,
	}, 403, nil)
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.download", "mode": "browser", "actionKind": "write", "operation": "download",
		"destination": "https://app.example.test/dl", "hostId": paired.Host.ID, "downloadName": "report.pdf", "downloadBytes": 2048,
	}, 403, nil)
}

func TestComputerUseUntrustedAuthorityAndApprovalDriftInvalidation(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	spool := t.TempDir()
	fp := strings.Repeat("c", 64)
	t.Setenv("CODING_SPOOL", spool)
	t.Setenv("CODING_REGISTRY", filepath.Join(spool, "registry", "status.json"))
	writeBrowserRegistry(t, spool, "continuum-browser", fp, true)
	user.call("PUT", "settings/approval", map[string]string{"approvalPolicy": "full"}, 200, nil)
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled":  true,
		"allowWrites":     true,
		"isolatedProfile": true,
		"credentialMode":  "owner_takeover_only",
		"allowedOrigins":  []string{"https://app.example.test"},
	}, 200, nil)

	var paired struct {
		Host computerUseHost `json:"host"`
	}
	user.call("POST", "computer-use/hosts", map[string]any{
		"label":          "trusted-mac",
		"fingerprint":    fp,
		"profileId":      "continuum-browser",
		"browserAllowed": true,
	}, 201, &paired)

	// Untrusted page/screenshot/agent output cannot authorize an action.
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.submit", "mode": "browser", "actionKind": "write", "operation": "submit",
		"destination": "https://app.example.test/form", "hostId": paired.Host.ID,
		"untrustedSource": true,
	}, 403, nil)

	// Obtain exact approval seal for specific destination + payload.
	var sealed computerUseGateResult
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.submit", "mode": "browser", "actionKind": "write", "operation": "submit",
		"destination": "https://app.example.test/form", "target": "#submit-order",
		"payload": map[string]string{"item": "notebook", "qty": "1"},
		"hostId": paired.Host.ID, "policyTier": "full",
	}, 200, &sealed)
	if !sealed.Allowed || !sealed.ManualRequired || sealed.AutoApproved || sealed.ApprovalHash == "" {
		t.Fatalf("expected manual-required gated seal, got %+v", sealed)
	}

	// Exact match passes verification.
	var verified computerUseGateResult
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.submit", "mode": "browser", "actionKind": "write", "operation": "submit",
		"destination": "https://app.example.test/form", "target": "#submit-order",
		"payload": map[string]string{"item": "notebook", "qty": "1"},
		"hostId": paired.Host.ID, "approvalHash": sealed.ApprovalHash, "sealedPolicyVersion": sealed.PolicyVersion,
	}, 200, &verified)
	if !verified.Allowed {
		t.Fatalf("expected exact seal verification to succeed, got %+v", verified)
	}

	// Destination drift invalidates approval.
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.submit", "mode": "browser", "actionKind": "write", "operation": "submit",
		"destination": "https://app.example.test/transfer", "target": "#submit-order",
		"payload": map[string]string{"item": "notebook", "qty": "1"},
		"hostId": paired.Host.ID, "approvalHash": sealed.ApprovalHash, "sealedPolicyVersion": sealed.PolicyVersion,
	}, 409, nil)

	// Payload drift invalidates approval.
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.submit", "mode": "browser", "actionKind": "write", "operation": "submit",
		"destination": "https://app.example.test/form", "target": "#submit-order",
		"payload": map[string]string{"item": "notebook", "qty": "99"},
		"hostId": paired.Host.ID, "approvalHash": sealed.ApprovalHash, "sealedPolicyVersion": sealed.PolicyVersion,
	}, 409, nil)

	// Policy update bumps policyVersion and invalidates prior seal.
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled":  true,
		"allowWrites":     true,
		"isolatedProfile": true,
		"credentialMode":  "owner_takeover_only",
		"allowedOrigins":  []string{"https://app.example.test"},
	}, 200, nil)
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.submit", "mode": "browser", "actionKind": "write", "operation": "submit",
		"destination": "https://app.example.test/form", "target": "#submit-order",
		"payload": map[string]string{"item": "notebook", "qty": "1"},
		"hostId": paired.Host.ID, "approvalHash": sealed.ApprovalHash, "sealedPolicyVersion": sealed.PolicyVersion,
	}, 409, nil)
}

func TestComputerUseEmergencyStopRevocationAndRedaction(t *testing.T) {
	a := fixtureApp(t)
	user := register(t, a)
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled":  true,
		"allowWrites":     true,
		"isolatedProfile": true,
		"credentialMode":  "owner_takeover_only",
		"allowedOrigins":  []string{"https://app.example.test"},
	}, 200, nil)

	var paired, secondPaired struct {
		Host         computerUseHost `json:"host"`
		PairingToken string          `json:"pairingToken"`
	}
	user.call("POST", "computer-use/hosts", map[string]any{
		"label":          "host-one",
		"fingerprint":    strings.Repeat("d", 64),
		"profileId":      "continuum-one",
		"browserAllowed": true,
	}, 201, &paired)
	user.call("POST", "computer-use/hosts", map[string]any{
		"label":          "host-two",
		"fingerprint":    strings.Repeat("f", 64),
		"profileId":      "continuum-two",
		"browserAllowed": true,
	}, 201, &secondPaired)

	// Seed a queued run pinned to host-one to verify revocation cancels it immediately.
	var pinnedRun string
	if err := a.db.QueryRow(t.Context(), `INSERT INTO runs(owner,tool,payload,payload_hash,state) VALUES($1,'browser.inspect',$2::jsonb,'h1','queued') RETURNING id`,
		user.owner, `{"hostId":"`+paired.Host.ID+`"}`).Scan(&pinnedRun); err != nil {
		t.Fatal(err)
	}
	user.call("DELETE", "computer-use/hosts/"+paired.Host.ID, nil, 200, nil)
	var pinnedState string
	if err := a.db.QueryRow(t.Context(), `SELECT state FROM runs WHERE owner=$1 AND id=$2`, user.owner, pinnedRun).Scan(&pinnedState); err != nil {
		t.Fatal(err)
	}
	if pinnedState != "cancelled" {
		t.Fatalf("expected host revocation to cancel pinned run, got %q", pinnedState)
	}
	user.call("POST", "computer-use/evaluate", map[string]any{
		"tool": "browser.inspect", "mode": "browser", "actionKind": "read",
		"destination": "https://app.example.test/page", "hostId": paired.Host.ID,
	}, 403, nil)

	// Engage emergency stop with sensitive secrets in reason and verify redaction across policy, audit, and diagnostics bundle.
	secretReason := "Stop due to Cookie: session=supersecret123; otp=998877; data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABAAAAAQCAYAAAAf8/9h"
	var stopped computerUsePolicy
	user.call("POST", "computer-use/stop", map[string]string{"reason": secretReason}, 200, &stopped)
	if !stopped.EmergencyStop || strings.Contains(stopped.StopReason, "supersecret123") || strings.Contains(stopped.StopReason, "998877") || strings.Contains(stopped.StopReason, "iVBORw0KGgo") {
		t.Fatalf("expected redacted emergency stop reason, got %+v", stopped)
	}

	// Policy save without clearEmergencyStop preserves stop; pairing during stop is blocked,
	// while revoking an existing paired host during emergency stop remains allowed.
	var stillStopped computerUsePolicy
	user.call("PUT", "computer-use/policy", map[string]any{
		"browserEnabled": true, "isolatedProfile": true, "credentialMode": "owner_takeover_only", "allowedOrigins": []string{"https://app.example.test"},
	}, 200, &stillStopped)
	if !stillStopped.EmergencyStop {
		t.Fatalf("expected emergency stop to persist without explicit clearEmergencyStop")
	}
	user.call("POST", "computer-use/hosts", map[string]any{
		"label": "blocked-host", "fingerprint": strings.Repeat("e", 64), "profileId": "continuum-two", "browserAllowed": true,
	}, 403, nil)
	var revokedDuringStop computerUseHost
	user.call("DELETE", "computer-use/hosts/"+secondPaired.Host.ID, nil, 200, &revokedDuringStop)
	if revokedDuringStop.Status != "revoked" {
		t.Fatalf("expected host revocation to succeed during emergency stop, got %+v", revokedDuringStop)
	}

	// Diagnostics bundle exposes computer_use gate and redacts secrets/cookies/screenshots.
	var bundle map[string]any
	user.call("GET", "diagnostics/bundle", nil, 200, &bundle)
	rawBundle, _ := json.Marshal(bundle)
	textBundle := string(rawBundle)
	if !strings.Contains(textBundle, `"computer_use"`) || strings.Contains(textBundle, paired.PairingToken) || strings.Contains(textBundle, "supersecret123") {
		t.Fatalf("diagnostics bundle missing computer_use or leaked secret: %s", textBundle)
	}
}
