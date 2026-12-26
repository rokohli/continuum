# Computer-Use Threat Model and Gating Policy (`P0-08`)

This document defines Continuum's pre-enablement security architecture and enforced capability policy for future browser automation (**P1-22**) and general desktop computer use (**P2-13**). Browser and desktop automation are **disabled by default** and fail closed across the Go backend, Home planner, approval engine, worker, diagnostics, and host runner until explicitly configured, paired, and authorized by the owner.

## 1. Threat Model & Trust Boundaries

| Boundary | Classification | Rule |
| --- | --- | --- |
| Signed-in owner session (`GET/PUT /api/computer-use/*`, `POST /api/runs/{id}/approve`) | Trusted control plane | Only explicit owner requests on the authenticated local origin can configure policy, pair/revoke hosts, approve exact actions, or trigger/clear emergency stop. |
| Web page text, DOM, accessibility tree, URLs, titles, screenshots | **Untrusted external data** | Treated strictly as passive observations. Never permitted to grant authority, alter policy, pair hosts, widen site/app allowlists, bypass review, or trigger writes. |
| Desktop window titles, UI accessibility nodes, clipboard, screen captures | **Untrusted data** | Treated strictly as passive observations. Window focus changes or unexpected modals abort the operation and require owner intervention. |
| Model / agent reasoning outputs & handoff claims | **Untrusted proposals** | Validated server-side against user prompt intent, paired host state, active allowlists, and exact approval hashes. |
| Host runner & sandbox boundaries | Minimally privileged worker | Receives sanitized environment (no `CONTINUUM_KEY`, DB passwords, OAuth secrets, or model API keys) and executes only sealed, non-expired, non-stopped operations. |

## 2. Enforced Capability Controls

1. **Disabled by default (`fail-closed`):**
   - `browserEnabled: false`, `desktopEnabled: false`, `allowWrites: false`, `allowDownloads: false`, `allowUploads: false`.
   - Existing `approvalPolicy` tiers (`ask`, `local`, `full`) **never** implicitly authorize `browser.*`, `desktop.*`, or `computer.*` tools. `policyAllowsStep` and `policyAllowsWorkflow` always return `false` for computer-use tools.
2. **Scoped sites and applications:**
   - **Browser origins:** Exact origin allowlist (`https://host[:port]` or loopback `http(s)://localhost[:port]` / `http(s)://127.0.0.1[:port]` for disposable test targets). Rejects wildcards (`*`), userinfo (`user:pass@`), dangerous schemes (`file:`, `javascript:`, `data:`, `blob:`, `chrome:`, `about:`, `view-source:`), link-local/metadata IPs (`169.254.0.0/16`), and non-loopback private network ranges (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `0.0.0.0`).
   - **Desktop apps:** Exact allowlisted app IDs/bundle IDs only. Explicitly blocks privileged system utilities, shells/terminals, keychains, password managers, system settings/preferences, and elevation tools (`terminal`, `iterm`, `sudo`, `su`, `osascript`, `powershell`, `cmd`, `keychain`, `1password`, `bitwarden`, `lastpass`, `keepass`, `system settings`, `system preferences`).
3. **Isolated browser profile:**
   - `isolatedProfile` is mandatory (`true`).
   - Rejects personal or default OS browser profile directories (`Google/Chrome`, `Mozilla/Firefox`, `Library/Safari`, `Microsoft Edge`, `BraveSoftware`, `User Data`). Dedicated Continuum profile IDs (`continuum-*`) are bound per paired host.
4. **Trusted host pairing:**
   - Host workers must be explicitly paired (`POST /api/computer-use/hosts`) with a label, SHA-256 host fingerprint, isolated `profileId`, and per-capability flags (`browserAllowed`, `desktopAllowed`).
   - Pairing secrets are hashed with SHA-256 (`token_hash`) and never stored or logged in plaintext.
   - Revoking a paired host (`DELETE /api/computer-use/hosts/{id}`) immediately increments `policyVersion`, cancels queued/pending runs pinned to that host, and blocks future dispatches.
5. **Credential handling & owner takeover:**
   - Enforces `credentialMode = "owner_takeover_only"`.
   - Raw cookies, `Set-Cookie` headers, session tokens, passwords, OTP/MFA codes, and host environment secrets are never exported to the planner, LLM context, receipts, or audit logs.
   - Login, MFA, CAPTCHA, anti-bot gates, and payment flows must pause for direct owner takeover (`owner_takeover_required`) and never attempt automated bypass.
6. **Read versus write separation & exact-payload review:**
   - Read actions (`inspect`, `extract`, `read_dom`, `read_window`) still require the capability to be enabled, paired host active, destination in scope, and emergency stop clear.
   - Consequential write actions (`submit`, `fill_submit`, `click_consequential`, `upload`, `download`, `desktop_input`, `app_launch`, `clipboard_write`) additionally require `allowWrites: true` and explicit manual owner approval bound to a canonical SHA-256 seal (`tool`, `mode`, `actionKind`, normalized `destination`, `target`, `payload`, `hostId`, `profileId`, `policyVersion`).
   - Any change to destination origin/URL, app/window, host pairing, profile, payload, or `policyVersion` invalidates the approval (`HTTP 409`) and blocks execution.
7. **Downloads and uploads:**
   - Disabled by default (`allowDownloads: false`, `allowUploads: false`).
   - When enabled, transfers are bounded (`maxDownloadBytes <= 50 MiB`), restricted to relative non-escaping staging paths (rejecting `..`, absolute paths, symlinks, and drive letters), and reject executable/script extensions (`.exe`, `.dll`, `.sh`, `.bash`, `.zsh`, `.bat`, `.cmd`, `.ps1`, `.dmg`, `.pkg`, `.app`, `.msi`, `.vbs`, `.scr`, `.jar`).
8. **Emergency stop & revocation:**
   - `POST /api/computer-use/stop` engages a persistent `emergencyStop` state, increments `policyVersion`, immediately cancels pending/queued/executing computer-use runs and deactivates their worker jobs, and blocks all new proposals/approvals/dispatches across process restarts until explicitly cleared via `PUT /api/computer-use/policy` with `clearEmergencyStop: true`.
9. **Audit and receipt redaction:**
   - `redactComputerUseText` and `redactDiagnosticsText` strip `Cookie`/`Set-Cookie` headers, `Authorization`/bearer/API tokens, passwords/OTPs/PINs/CVVs/SSNs, sensitive URL query parameters, and raw/base64 screenshot blobs (`data:image/...;base64,...`) before persisting audit events, run outcomes, or diagnostic bundles.
