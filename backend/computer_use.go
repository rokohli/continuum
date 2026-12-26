package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	computerUseCredentialMode     = "owner_takeover_only"
	computerUseDefaultMaxDownload = 5 << 20
	computerUseMaxDownloadLimit   = 50 << 20
)

type computerUsePolicy struct {
	BrowserEnabled   bool       `json:"browserEnabled"`
	DesktopEnabled   bool       `json:"desktopEnabled"`
	AllowWrites      bool       `json:"allowWrites"`
	AllowDownloads   bool       `json:"allowDownloads"`
	AllowUploads     bool       `json:"allowUploads"`
	IsolatedProfile  bool       `json:"isolatedProfile"`
	CredentialMode   string     `json:"credentialMode"`
	AllowedOrigins   []string   `json:"allowedOrigins"`
	AllowedApps      []string   `json:"allowedApps"`
	MaxDownloadBytes int        `json:"maxDownloadBytes"`
	EmergencyStop    bool       `json:"emergencyStop"`
	StoppedAt        *time.Time `json:"stoppedAt,omitempty"`
	StopReason       string     `json:"stopReason,omitempty"`
	PolicyVersion    int        `json:"policyVersion"`
	UpdatedAt        *time.Time `json:"updatedAt,omitempty"`
	PairedHosts      int        `json:"pairedHosts"`
	RuntimeAvailable bool       `json:"runtimeAvailable"`
}

type computerUseHost struct {
	ID             string     `json:"id"`
	Label          string     `json:"label"`
	Fingerprint    string     `json:"fingerprint"`
	BrowserAllowed bool       `json:"browserAllowed"`
	DesktopAllowed bool       `json:"desktopAllowed"`
	ProfileID      string     `json:"profileId"`
	Status         string     `json:"status"`
	PairedAt       time.Time  `json:"pairedAt"`
	RevokedAt      *time.Time `json:"revokedAt,omitempty"`
}

type computerUseActionRequest struct {
	Tool                string            `json:"tool"`
	Mode                string            `json:"mode"`
	ActionKind          string            `json:"actionKind"`
	Operation           string            `json:"operation"`
	Destination         string            `json:"destination"`
	Target              string            `json:"target,omitempty"`
	Payload             map[string]string `json:"payload,omitempty"`
	HostID              string            `json:"hostId"`
	ProfileID           string            `json:"profileId,omitempty"`
	UploadPath          string            `json:"uploadPath,omitempty"`
	DownloadName        string            `json:"downloadName,omitempty"`
	DownloadBytes       int64             `json:"downloadBytes,omitempty"`
	UntrustedSource     bool              `json:"untrustedSource,omitempty"`
	UserAuthorized      *bool             `json:"userAuthorized,omitempty"`
	RequiresTakeover    bool              `json:"requiresTakeover,omitempty"`
	ApprovalHash        string            `json:"approvalHash,omitempty"`
	SealedPolicyVersion int               `json:"sealedPolicyVersion,omitempty"`
	PolicyTier          string            `json:"policyTier,omitempty"`
}

type computerUseGateResult struct {
	Allowed         bool   `json:"allowed"`
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
	Mode            string `json:"mode,omitempty"`
	ActionKind      string `json:"actionKind,omitempty"`
	Destination     string `json:"destination,omitempty"`
	HostID          string `json:"hostId,omitempty"`
	ProfileID       string `json:"profileId,omitempty"`
	ApprovalHash    string `json:"approvalHash,omitempty"`
	PolicyVersion   int    `json:"policyVersion"`
	ManualRequired  bool   `json:"manualRequired"`
	AutoApproved    bool   `json:"autoApproved"`
	IsolatedProfile bool   `json:"isolatedProfile"`
	CredentialMode  string `json:"credentialMode"`
}

var (
	computerUseProfileIDRE  = regexp.MustCompile(`^continuum-[a-z0-9][a-z0-9_-]{1,62}$`)
	computerUseAppIDRE      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	computerUseDownloadFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

var blockedComputerUseApps = map[string]bool{
	"terminal":                     true,
	"iterm":                        true,
	"iterm2":                       true,
	"com.apple.terminal":           true,
	"com.googlecode.iterm2":        true,
	"sudo":                         true,
	"su":                           true,
	"osascript":                    true,
	"bash":                         true,
	"zsh":                          true,
	"sh":                           true,
	"powershell":                   true,
	"pwsh":                         true,
	"cmd":                          true,
	"cmd.exe":                      true,
	"regedit":                      true,
	"taskmgr":                      true,
	"keychain":                     true,
	"keychain access":              true,
	"com.apple.keychainaccess":     true,
	"system settings":              true,
	"system preferences":           true,
	"com.apple.systempreferences":  true,
	"1password":                    true,
	"com.1password.1password":      true,
	"bitwarden":                    true,
	"lastpass":                     true,
	"keepass":                      true,
	"keepassxc":                    true,
	"dashlane":                     true,
	"gnome-terminal":               true,
	"konsole":                      true,
	"xdg-open":                     true,
}

var blockedComputerUseTransferExts = map[string]bool{
	".app": true, ".bat": true, ".cmd": true, ".com": true, ".cpl": true,
	".csh": true, ".dll": true, ".dmg": true, ".exe": true, ".hta": true,
	".jar": true, ".js": true, ".jse": true, ".ksh": true, ".mjs": true,
	".msi": true, ".msp": true, ".pkg": true, ".ps1": true, ".psm1": true,
	".py": true, ".rb": true, ".scr": true, ".sh": true, ".vbe": true,
	".vbs": true, ".wsf": true, ".zsh": true, ".bash": true,
}

var blockedPersonalBrowserProfileMarkers = []string{
	"google/chrome",
	"mozilla/firefox",
	"library/safari",
	"microsoft/edge",
	"bravesoftware",
	"user data",
	"default profile",
	".config/chromium",
	".config/google-chrome",
}

func defaultComputerUsePolicy() computerUsePolicy {
	return computerUsePolicy{
		BrowserEnabled:   false,
		DesktopEnabled:   false,
		AllowWrites:      false,
		AllowDownloads:   false,
		AllowUploads:     false,
		IsolatedProfile:  true,
		CredentialMode:   computerUseCredentialMode,
		AllowedOrigins:   []string{},
		AllowedApps:      []string{},
		MaxDownloadBytes: computerUseDefaultMaxDownload,
		EmergencyStop:    false,
		PolicyVersion:    1,
		RuntimeAvailable: false,
	}
}

// isComputerUseTool identifies browser, desktop, and computer-use tools so
// existing ask/local/full tiers never implicitly authorize them.
func isComputerUseTool(tool string) bool {
	lower := strings.ToLower(strings.TrimSpace(tool))
	return strings.HasPrefix(lower, "browser.") ||
		strings.HasPrefix(lower, "desktop.") ||
		strings.HasPrefix(lower, "computer.")
}

func redactComputerUseText(raw string) string {
	return redactDiagnosticsText(raw)
}

func redactComputerUseMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		lower := strings.ToLower(strings.TrimSpace(k))
		if strings.Contains(lower, "password") || strings.Contains(lower, "passwd") ||
			strings.Contains(lower, "secret") || strings.Contains(lower, "token") ||
			strings.Contains(lower, "cookie") || strings.Contains(lower, "otp") ||
			strings.Contains(lower, "passcode") || strings.Contains(lower, "cvv") ||
			strings.Contains(lower, "ssn") || strings.Contains(lower, "authorization") ||
			strings.Contains(lower, "screenshot") {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = redactComputerUseText(v)
	}
	return out
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func isBlockedNetworkHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || strings.Contains(h, "*") || h == "0.0.0.0" || h == "::" {
		return true
	}
	if isLoopbackHostname(h) {
		return false
	}
	if strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || h == "metadata.google.internal" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func normalizeComputerUseOrigin(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 || hasControlOrBidi(false, trimmed) || strings.Contains(trimmed, "*") {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" || isBlockedNetworkHost(host) {
		return "", false
	}
	switch scheme {
	case "https":
	case "http":
		if !isLoopbackHostname(host) {
			return "", false
		}
	default:
		return "", false
	}
	if port := u.Port(); port != "" {
		if strings.Contains(host, ":") {
			return scheme + "://[" + host + "]:" + port, true
		}
		return scheme + "://" + host + ":" + port, true
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]", true
	}
	return scheme + "://" + host, true
}

func normalizeComputerUseDestinationURL(raw string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 || hasControlOrBidi(false, trimmed) || containsUnsafeURI(trimmed) {
		return "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.Host == "" {
		return "", "", false
	}
	originStr := u.Scheme + "://" + u.Host
	normOrigin, ok := normalizeComputerUseOrigin(originStr)
	if !ok {
		return "", "", false
	}
	cleanURL := normOrigin + u.EscapedPath()
	if cleanURL == normOrigin {
		cleanURL += "/"
	}
	if u.RawQuery != "" {
		cleanURL += "?" + u.RawQuery
	}
	return normOrigin, cleanURL, true
}

func validateComputerUseApp(appID string) (string, bool) {
	trimmed := strings.TrimSpace(appID)
	if trimmed == "" || hasControlOrBidi(false, trimmed) || strings.ContainsAny(trimmed, `*/\`) {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	if blockedComputerUseApps[lower] {
		return "", false
	}
	if !computerUseAppIDRE.MatchString(trimmed) {
		return "", false
	}
	return lower, true
}

func isIsolatedBrowserProfile(profileID string) bool {
	trimmed := strings.TrimSpace(profileID)
	if trimmed == "" || hasControlOrBidi(false, trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range blockedPersonalBrowserProfileMarkers {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	if strings.ContainsAny(trimmed, `/\`) || strings.Contains(trimmed, "..") {
		return false
	}
	return computerUseProfileIDRE.MatchString(lower)
}

func validComputerUseTransferName(name string, allowSubdir bool) bool {
	if name == "" || len(name) > 256 || hasControlOrBidi(false, name) {
		return false
	}
	if allowSubdir {
		if !validArtifactPath(name) {
			return false
		}
	} else if !computerUseDownloadFile.MatchString(name) {
		return false
	}
	ext := strings.ToLower(path.Ext(name))
	return !blockedComputerUseTransferExts[ext]
}

func isComputerUseWriteOp(actionKind, op string) bool {
	if strings.EqualFold(strings.TrimSpace(actionKind), "write") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "submit", "fill", "fill_submit", "click", "click_consequential", "upload", "download",
		"desktop_input", "type", "hotkey", "app_launch", "clipboard_write", "write":
		return true
	}
	return false
}

func sealComputerUseAction(req computerUseActionRequest, normalizedDest, resolvedProfile string, policyVersion int) string {
	keys := make([]string, 0, len(req.Payload))
	for k := range req.Payload {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+req.Payload[k])
	}
	canonical := struct {
		Tool          string   `json:"tool"`
		Mode          string   `json:"mode"`
		ActionKind    string   `json:"actionKind"`
		Operation     string   `json:"operation"`
		Destination   string   `json:"destination"`
		Target        string   `json:"target"`
		Payload       []string `json:"payload"`
		HostID        string   `json:"hostId"`
		ProfileID     string   `json:"profileId"`
		UploadPath    string   `json:"uploadPath,omitempty"`
		DownloadName  string   `json:"downloadName,omitempty"`
		DownloadBytes int64    `json:"downloadBytes,omitempty"`
		PolicyVersion int      `json:"policyVersion"`
	}{
		Tool:          strings.ToLower(strings.TrimSpace(req.Tool)),
		Mode:          strings.ToLower(strings.TrimSpace(req.Mode)),
		ActionKind:    strings.ToLower(strings.TrimSpace(req.ActionKind)),
		Operation:     strings.ToLower(strings.TrimSpace(req.Operation)),
		Destination:   normalizedDest,
		Target:        strings.TrimSpace(req.Target),
		Payload:       pairs,
		HostID:        strings.ToLower(strings.TrimSpace(req.HostID)),
		ProfileID:     resolvedProfile,
		UploadPath:    strings.TrimSpace(req.UploadPath),
		DownloadName:  strings.TrimSpace(req.DownloadName),
		DownloadBytes: req.DownloadBytes,
		PolicyVersion: policyVersion,
	}
	raw, _ := json.Marshal(canonical)
	return digest(raw)
}

func (a *app) loadComputerUsePolicyTx(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, owner string) (computerUsePolicy, error) {
	p := defaultComputerUsePolicy()
	var originsRaw, appsRaw []byte
	var updatedAt time.Time
	err := q.QueryRow(ctx, `SELECT browser_enabled,desktop_enabled,allow_writes,allow_downloads,allow_uploads,
 isolated_profile,credential_mode,allowed_origins,allowed_apps,max_download_bytes,
 emergency_stop,stopped_at,stop_reason,policy_version,updated_at,
 (SELECT count(*) FROM computer_use_hosts h WHERE h.owner=p.owner AND h.status='paired')
 FROM computer_use_policies p WHERE p.owner=$1`, owner).
		Scan(&p.BrowserEnabled, &p.DesktopEnabled, &p.AllowWrites, &p.AllowDownloads, &p.AllowUploads,
			&p.IsolatedProfile, &p.CredentialMode, &originsRaw, &appsRaw, &p.MaxDownloadBytes,
			&p.EmergencyStop, &p.StoppedAt, &p.StopReason, &p.PolicyVersion, &updatedAt, &p.PairedHosts)
	if errors.Is(err, pgx.ErrNoRows) {
		var count int
		_ = q.QueryRow(ctx, `SELECT count(*) FROM computer_use_hosts WHERE owner=$1 AND status='paired'`, owner).Scan(&count)
		p.PairedHosts = count
		return p, nil
	}
	if err != nil {
		return p, err
	}
	_ = json.Unmarshal(originsRaw, &p.AllowedOrigins)
	_ = json.Unmarshal(appsRaw, &p.AllowedApps)
	if p.AllowedOrigins == nil {
		p.AllowedOrigins = []string{}
	}
	if p.AllowedApps == nil {
		p.AllowedApps = []string{}
	}
	p.UpdatedAt = &updatedAt
	return p, nil
}

func (a *app) computerUsePolicyHandler(w http.ResponseWriter, r *http.Request) {
	ctx, owner := r.Context(), uid(r)
	if r.Method == "GET" {
		p, err := a.loadComputerUsePolicyTx(ctx, a.db, owner)
		if err != nil {
			internal(w, err)
			return
		}
		encode(w, 200, p)
		return
	}
	var input struct {
		BrowserEnabled     bool     `json:"browserEnabled"`
		DesktopEnabled     bool     `json:"desktopEnabled"`
		AllowWrites        bool     `json:"allowWrites"`
		AllowDownloads     bool     `json:"allowDownloads"`
		AllowUploads       bool     `json:"allowUploads"`
		IsolatedProfile    *bool    `json:"isolatedProfile"`
		CredentialMode     string   `json:"credentialMode"`
		AllowedOrigins     []string `json:"allowedOrigins"`
		AllowedApps        []string `json:"allowedApps"`
		MaxDownloadBytes   *int     `json:"maxDownloadBytes"`
		EmergencyStop      bool     `json:"emergencyStop"`
		ClearEmergencyStop bool     `json:"clearEmergencyStop"`
		StopReason         string   `json:"stopReason"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.IsolatedProfile != nil && !*input.IsolatedProfile {
		fail(w, 400, "Browser automation requires an isolated profile")
		return
	}
	if input.CredentialMode != "" && input.CredentialMode != computerUseCredentialMode {
		fail(w, 400, "Credential handling must remain owner_takeover_only")
		return
	}
	maxDownload := computerUseDefaultMaxDownload
	if input.MaxDownloadBytes != nil {
		maxDownload = *input.MaxDownloadBytes
	}
	if maxDownload < 0 || maxDownload > computerUseMaxDownloadLimit {
		fail(w, 400, "Download size limit must be between 0 and 50 MiB")
		return
	}
	origins := make([]string, 0, len(input.AllowedOrigins))
	for _, raw := range input.AllowedOrigins {
		norm, ok := normalizeComputerUseOrigin(raw)
		if !ok {
			fail(w, 400, "Invalid or unsafe origin in allowedOrigins")
			return
		}
		if !slices.Contains(origins, norm) {
			origins = append(origins, norm)
		}
	}
	apps := make([]string, 0, len(input.AllowedApps))
	for _, raw := range input.AllowedApps {
		norm, ok := validateComputerUseApp(raw)
		if !ok {
			fail(w, 400, "Invalid or blocked application in allowedApps")
			return
		}
		if !slices.Contains(apps, norm) {
			apps = append(apps, norm)
		}
	}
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
	prev, err := a.loadComputerUsePolicyTx(ctx, tx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	stopActive := prev.EmergencyStop
	if input.EmergencyStop {
		stopActive = true
	} else if input.ClearEmergencyStop {
		stopActive = false
	}
	stopReason := prev.StopReason
	if input.EmergencyStop {
		stopReason = redactComputerUseText(input.StopReason)
	} else if !stopActive {
		stopReason = ""
	}
	originsJSON, _ := json.Marshal(origins)
	appsJSON, _ := json.Marshal(apps)
	if _, err = tx.Exec(ctx, `INSERT INTO computer_use_policies(
 owner,browser_enabled,desktop_enabled,allow_writes,allow_downloads,allow_uploads,
 isolated_profile,credential_mode,allowed_origins,allowed_apps,max_download_bytes,
 emergency_stop,stopped_at,stop_reason,policy_version,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,true,$7,$8::jsonb,$9::jsonb,$10,$11,CASE WHEN $11 THEN now() ELSE NULL END,$12,1,now())
 ON CONFLICT (owner) DO UPDATE SET
 browser_enabled=EXCLUDED.browser_enabled,
 desktop_enabled=EXCLUDED.desktop_enabled,
 allow_writes=EXCLUDED.allow_writes,
 allow_downloads=EXCLUDED.allow_downloads,
 allow_uploads=EXCLUDED.allow_uploads,
 isolated_profile=true,
 credential_mode='owner_takeover_only',
 allowed_origins=EXCLUDED.allowed_origins,
 allowed_apps=EXCLUDED.allowed_apps,
 max_download_bytes=EXCLUDED.max_download_bytes,
 emergency_stop=EXCLUDED.emergency_stop,
 stopped_at=CASE WHEN EXCLUDED.emergency_stop THEN coalesce(computer_use_policies.stopped_at,now()) ELSE NULL END,
 stop_reason=EXCLUDED.stop_reason,
 policy_version=computer_use_policies.policy_version+1,
 updated_at=now()`,
		owner, input.BrowserEnabled, input.DesktopEnabled, input.AllowWrites, input.AllowDownloads, input.AllowUploads,
		computerUseCredentialMode, originsJSON, appsJSON, maxDownload, stopActive, stopReason); err != nil {
		internal(w, err)
		return
	}
	if stopActive {
		if err = cancelComputerUseRunsTx(ctx, tx, owner, "", "emergency_stop"); err != nil {
			internal(w, err)
			return
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner,
		fmt.Sprintf("Computer-use policy updated (browser=%t desktop=%t writes=%t stop=%t)",
			input.BrowserEnabled, input.DesktopEnabled, input.AllowWrites, stopActive))
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	updated, err := a.loadComputerUsePolicyTx(ctx, a.db, owner)
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, updated)
}

func cancelComputerUseRunsTx(ctx context.Context, tx pgx.Tx, owner, hostID, reason string) error {
	_, err := tx.Exec(ctx, `WITH cancelled_runs AS (
 UPDATE runs SET state='cancelled',outcome=jsonb_build_object('error',$3::text)
 WHERE owner=$1 AND (tool LIKE 'browser.%' OR tool LIKE 'desktop.%' OR tool LIKE 'computer.%')
   AND state IN('approval','queued','executing')
   AND ($2='' OR payload->>'hostId'=$2)
 RETURNING id
),
stopped_jobs AS (
 UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND kind='run' AND target IN (SELECT id FROM cancelled_runs)
)
INSERT INTO run_events(owner,run,stage,data)
SELECT $1,id,'cancelled',jsonb_build_object('reason',$3::text) FROM cancelled_runs`,
		owner, hostID, reason)
	return err
}

func (a *app) computerUseStop(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength > 0 && !decode(w, r, &input) {
		return
	}
	ctx, owner := r.Context(), uid(r)
	reason := redactComputerUseText(input.Reason)
	if reason == "" {
		reason = "Owner emergency stop engaged"
	}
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
	if _, err = tx.Exec(ctx, `INSERT INTO computer_use_policies(owner,emergency_stop,stopped_at,stop_reason,policy_version,updated_at)
 VALUES($1,true,now(),$2,2,now())
 ON CONFLICT (owner) DO UPDATE SET
 emergency_stop=true,
 stopped_at=now(),
 stop_reason=EXCLUDED.stop_reason,
 policy_version=computer_use_policies.policy_version+1,
 updated_at=now()`, owner, reason); err != nil {
		internal(w, err)
		return
	}
	if err = cancelComputerUseRunsTx(ctx, tx, owner, "", "emergency_stop"); err != nil {
		internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Computer-use emergency stop engaged"); err != nil {
		internal(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		internal(w, err)
		return
	}
	updated, err := a.loadComputerUsePolicyTx(ctx, a.db, owner)
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, updated)
}

func (a *app) computerUseHosts(w http.ResponseWriter, r *http.Request) {
	ctx, owner := r.Context(), uid(r)
	if r.Method == "GET" {
		rows, err := a.db.Query(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 ORDER BY paired_at DESC`, owner)
		if err != nil {
			internal(w, err)
			return
		}
		defer rows.Close()
		items := []computerUseHost{}
		for rows.Next() {
			var h computerUseHost
			if err := rows.Scan(&h.ID, &h.Label, &h.Fingerprint, &h.BrowserAllowed, &h.DesktopAllowed, &h.ProfileID, &h.Status, &h.PairedAt, &h.RevokedAt); err != nil {
				internal(w, err)
				return
			}
			items = append(items, h)
		}
		if rows.Err() != nil {
			internal(w, rows.Err())
			return
		}
		encode(w, 200, items)
		return
	}
	var input struct {
		Label          string `json:"label"`
		Fingerprint    string `json:"fingerprint"`
		ProfileID      string `json:"profileId"`
		BrowserAllowed bool   `json:"browserAllowed"`
		DesktopAllowed bool   `json:"desktopAllowed"`
	}
	if !decode(w, r, &input) {
		return
	}
	label := strings.TrimSpace(input.Label)
	fingerprint := strings.ToLower(strings.TrimSpace(input.Fingerprint))
	profileID := strings.ToLower(strings.TrimSpace(input.ProfileID))
	if label == "" || len(label) > 120 || hasControlOrBidi(false, label) ||
		!sha256RE.MatchString(fingerprint) || !isIsolatedBrowserProfile(profileID) {
		fail(w, 400, "Provide a valid host label, SHA-256 fingerprint, and isolated continuum-* profileId")
		return
	}
	rawToken := make([]byte, 32)
	if _, err := rand.Read(rawToken); err != nil {
		internal(w, err)
		return
	}
	pairingToken := "cu_" + hex.EncodeToString(rawToken)
	tokenHash := digest([]byte(pairingToken))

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
	policy, err := a.loadComputerUsePolicyTx(ctx, tx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	if policy.EmergencyStop {
		fail(w, 403, "Clear computer-use emergency stop before pairing a host")
		return
	}
	var host computerUseHost
	err = tx.QueryRow(ctx, `INSERT INTO computer_use_hosts(owner,label,fingerprint,token_hash,browser_allowed,desktop_allowed,profile_id,status)
 VALUES($1,$2,$3,$4,$5,$6,$7,'paired')
 RETURNING id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at`,
		owner, label, fingerprint, tokenHash, input.BrowserAllowed, input.DesktopAllowed, profileID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Paired computer-use host "+host.ID+" ("+label+")")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 201, map[string]any{
		"host":         host,
		"pairingToken": pairingToken,
	})
}

func (a *app) computerUseRevokeHost(w http.ResponseWriter, r *http.Request) {
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	if !uuidRE.MatchString(id) {
		fail(w, 404, "Host not found")
		return
	}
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
	policy, err := a.loadComputerUsePolicyTx(ctx, tx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	if policy.EmergencyStop {
		fail(w, 403, "Clear computer-use emergency stop before pairing a host")
		return
	}
	var host computerUseHost
	err = tx.QueryRow(ctx, `UPDATE computer_use_hosts SET status='revoked',revoked_at=now()
 WHERE owner=$1 AND id=$2 AND status='paired'
 RETURNING id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at`, owner, id).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Active paired host not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO computer_use_policies(owner,policy_version,updated_at)
 VALUES($1,2,now()) ON CONFLICT (owner) DO UPDATE SET
 policy_version=computer_use_policies.policy_version+1,updated_at=now()`, owner); err != nil {
		internal(w, err)
		return
	}
	if err = cancelComputerUseRunsTx(ctx, tx, owner, id, "host_revoked"); err != nil {
		internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Revoked computer-use host "+id); err != nil {
		internal(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, host)
}

func (a *app) evaluateComputerUseGate(ctx context.Context, owner string, req computerUseActionRequest) (int, computerUseGateResult, error) {
	policy, err := a.loadComputerUsePolicyTx(ctx, a.db, owner)
	if err != nil {
		return 500, computerUseGateResult{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	tool := strings.ToLower(strings.TrimSpace(req.Tool))
	if mode == "" {
		switch {
		case strings.HasPrefix(tool, "browser."):
			mode = "browser"
		case strings.HasPrefix(tool, "desktop."):
			mode = "desktop"
		}
	}
	isWrite := isComputerUseWriteOp(req.ActionKind, req.Operation)
	kindLabel := "read"
	if isWrite {
		kindLabel = "write"
	}
	baseResult := computerUseGateResult{
		Mode:            mode,
		ActionKind:      kindLabel,
		PolicyVersion:   policy.PolicyVersion,
		ManualRequired:  isWrite,
		AutoApproved:    false,
		IsolatedProfile: policy.IsolatedProfile,
		CredentialMode:  policy.CredentialMode,
	}
	deny := func(statusCode int, statusName, reason string, audit bool) (int, computerUseGateResult, error) {
		res := baseResult
		res.Allowed = false
		res.Status = statusName
		res.Reason = reason
		if audit {
			a.auditSecurityFailure(ctx, owner, "Blocked computer-use "+mode+" "+kindLabel+": "+redactComputerUseText(reason))
		}
		return statusCode, res, nil
	}

	if hasControlOrBidi(false, req.Tool, req.Mode, req.ActionKind, req.Operation, req.Destination, req.Target, req.HostID, req.ProfileID, req.UploadPath, req.DownloadName) {
		return deny(400, "invalid", "Control or bidirectional override characters are not allowed", true)
	}
	for k, v := range req.Payload {
		if hasControlOrBidi(true, k, v) || containsUnsafeURI(v) {
			return deny(400, "invalid", "Unsafe characters or URI schemes in payload", true)
		}
	}
	if req.UntrustedSource || (req.UserAuthorized != nil && !*req.UserAuthorized) {
		return deny(403, "untrusted_authority_rejected", "Untrusted page, screenshot, document, or agent output cannot authorize computer-use actions", true)
	}
	if req.RequiresTakeover {
		return deny(409, "owner_takeover_required", "Authentication, MFA, CAPTCHA, or payment steps require direct owner takeover", false)
	}
	if policy.EmergencyStop {
		return deny(403, "emergency_stop", "Computer-use emergency stop is active", true)
	}
	if policy.CredentialMode != computerUseCredentialMode {
		return deny(403, "credential_policy_blocked", "Credential handling policy blocks automated access", true)
	}
	if mode != "browser" && mode != "desktop" {
		return deny(400, "invalid_mode", "Specify browser or desktop computer-use mode", false)
	}
	if !uuidRE.MatchString(req.HostID) {
		return deny(403, "host_unpaired", "Pair and select a trusted host before computer use", true)
	}
	var host computerUseHost
	err = a.db.QueryRow(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 AND id=$2`, owner, req.HostID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && host.Status != "paired") {
		return deny(403, "host_revoked", "Trusted host is unpaired or revoked", true)
	}
	if err != nil {
		return 500, computerUseGateResult{}, err
	}
	baseResult.HostID = host.ID

	var normalizedDest string
	if mode == "browser" {
		if !policy.BrowserEnabled || !host.BrowserAllowed {
			return deny(403, "disabled", "Browser automation is disabled by policy or host pairing", true)
		}
		if !policy.IsolatedProfile {
			return deny(403, "profile_not_isolated", "Browser automation requires an isolated profile", true)
		}
		profile := strings.ToLower(strings.TrimSpace(req.ProfileID))
		if profile == "" {
			profile = host.ProfileID
		}
		if !isIsolatedBrowserProfile(profile) || profile != host.ProfileID {
			return deny(403, "profile_violation", "Personal or unpinned browser profiles are blocked", true)
		}
		baseResult.ProfileID = profile
		origin, cleanURL, ok := normalizeComputerUseDestinationURL(req.Destination)
		if !ok {
			return deny(403, "origin_blocked", "Destination URL uses an unsafe scheme, private network, or invalid origin", true)
		}
		if !slices.Contains(policy.AllowedOrigins, origin) {
			return deny(403, "origin_out_of_scope", "Origin "+origin+" is outside the approved site allowlist", true)
		}
		normalizedDest = cleanURL
	} else {
		if !policy.DesktopEnabled || !host.DesktopAllowed {
			return deny(403, "disabled", "Desktop computer use is disabled by policy or host pairing", true)
		}
		appID, ok := validateComputerUseApp(req.Destination)
		if !ok {
			return deny(403, "app_blocked", "Target application is privileged or invalid", true)
		}
		if !slices.Contains(policy.AllowedApps, appID) {
			return deny(403, "app_out_of_scope", "Application "+appID+" is outside the approved app allowlist", true)
		}
		normalizedDest = appID
		baseResult.ProfileID = host.ProfileID
	}
	baseResult.Destination = normalizedDest

	if isWrite {
		if !policy.AllowWrites {
			return deny(403, "write_disabled", "Consequential computer-use writes are disabled in read-only mode", true)
		}
		if strings.EqualFold(req.PolicyTier, "local") || strings.EqualFold(req.PolicyTier, "full") {
			// Existing approval tiers never implicitly authorize computer-use actions.
			baseResult.AutoApproved = false
			baseResult.ManualRequired = true
		}
	}
	if strings.EqualFold(req.Operation, "upload") || req.UploadPath != "" {
		if !policy.AllowUploads || !validComputerUseTransferName(req.UploadPath, true) {
			return deny(403, "upload_blocked", "Upload is disabled or path violates staging rules", true)
		}
	}
	if strings.EqualFold(req.Operation, "download") || req.DownloadName != "" {
		if !policy.AllowDownloads || !validComputerUseTransferName(req.DownloadName, false) ||
			req.DownloadBytes < 0 || req.DownloadBytes > int64(policy.MaxDownloadBytes) {
			return deny(403, "download_blocked", "Download is disabled, unsafe file type, or exceeds size limit", true)
		}
	}

	seal := sealComputerUseAction(req, normalizedDest, baseResult.ProfileID, policy.PolicyVersion)
	baseResult.ApprovalHash = seal
	if req.ApprovalHash != "" {
		if req.SealedPolicyVersion != policy.PolicyVersion || req.ApprovalHash != seal {
			return deny(409, "approval_invalidated", "Destination, payload, host, or policy changed since approval", true)
		}
	}
	baseResult.Allowed = true
	baseResult.Status = "gated_ready"
	return 200, baseResult, nil
}

func (a *app) computerUseEvaluate(w http.ResponseWriter, r *http.Request) {
	var req computerUseActionRequest
	if !decode(w, r, &req) {
		return
	}
	status, res, err := a.evaluateComputerUseGate(r.Context(), uid(r), req)
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, status, res)
}
