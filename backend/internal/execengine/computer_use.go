package execengine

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

	"continuum/internal/core"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// ComputerUseCredentialMode enforces that owners must take over interactive authentication steps directly.
	ComputerUseCredentialMode     = "owner_takeover_only"
	computerUseDefaultMaxDownload = 5 << 20
	computerUseMaxDownloadLimit   = 50 << 20
)

var (
	computerUseProfileIDRE  = regexp.MustCompile(`^continuum-[a-z0-9][a-z0-9_-]{1,62}$`)
	computerUseAppIDRE      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	computerUseDownloadFile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	sensitiveURLParamRE     = regexp.MustCompile(`(?i)^(?:token|access_token|refresh_token|id_token|auth_token|code|key|api_key|apikey|secret|client_secret|password|passwd|auth|authorization|session|session_id|sessionid|cookie|otp|mfa|passcode|credential|creds|sig|signature|bearer)$`)
	sensitiveFormFieldRE    = regexp.MustCompile(`(?i)(password|passwd|secret|token|cookie|otp|mfa|passcode|cvv|cvc|ssn|card|private[\s_-]*key|api[\s_-]*key|credential|authorization|screenshot)`)
	urlInTextRE             = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
)

var blockedComputerUseApps = map[string]bool{
	"terminal":                    true,
	"iterm":                       true,
	"iterm2":                      true,
	"com.apple.terminal":          true,
	"com.googlecode.iterm2":       true,
	"sudo":                        true,
	"su":                          true,
	"osascript":                   true,
	"bash":                        true,
	"zsh":                         true,
	"sh":                          true,
	"powershell":                  true,
	"pwsh":                        true,
	"cmd":                         true,
	"cmd.exe":                     true,
	"regedit":                     true,
	"taskmgr":                     true,
	"keychain":                    true,
	"keychain access":             true,
	"com.apple.keychainaccess":    true,
	"system settings":             true,
	"system preferences":          true,
	"com.apple.systempreferences": true,
	"1password":                   true,
	"com.1password.1password":     true,
	"bitwarden":                   true,
	"lastpass":                    true,
	"keepass":                     true,
	"keepassxc":                   true,
	"dashlane":                    true,
	"gnome-terminal":              true,
	"konsole":                     true,
	"xdg-open":                    true,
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

// DefaultComputerUsePolicy returns the fail-closed baseline computer-use policy.
func DefaultComputerUsePolicy() core.ComputerUsePolicy {
	return core.ComputerUsePolicy{
		BrowserEnabled:   false,
		DesktopEnabled:   false,
		AllowWrites:      false,
		AllowDownloads:   false,
		AllowUploads:     false,
		IsolatedProfile:  true,
		CredentialMode:   ComputerUseCredentialMode,
		AllowedOrigins:   []string{},
		AllowedApps:      []string{},
		MaxDownloadBytes: computerUseDefaultMaxDownload,
		EmergencyStop:    false,
		PolicyVersion:    1,
		RuntimeAvailable: false,
	}
}

// RedactComputerUseText masks secrets, emails, and tokens inside computer-use diagnostic strings.
func RedactComputerUseText(raw string) string {
	return core.RedactDiagnosticsText(raw)
}

// RedactComputerUseTextBounded masks secrets, cookies, tokens, emails, and base64 images while preserving bounded page text.
func RedactComputerUseTextBounded(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = core.SanitizeUntrustedText(s, true)
	s = ScrubSensitiveURLsInText(s)
	return core.RedactDiagnosticsTextBounded(s, maxLen)
}

// RuntimeReadyForHost verifies that a fresh runner registry advertises an isolated loopback browser runtime matching profileID and fingerprint.
func RuntimeReadyForHost(reg core.CodingRegistry, profileID, fingerprint string) (bool, string) {
	if reg.UpdatedAt.IsZero() {
		return false, "Start the isolated runner to enable browser inspection"
	}
	if !reg.Browser.Available || !reg.Browser.LoopbackOnly {
		if msg := strings.TrimSpace(reg.Browser.Error); msg != "" {
			return false, RedactComputerUseText(msg)
		}
		return false, "Browser inspection runtime is not ready on the runner"
	}
	wantProfile := strings.TrimSpace(profileID)
	wantFP := strings.TrimSpace(fingerprint)
	for _, host := range reg.Browser.Hosts {
		if host.LoopbackOnly &&
			strings.EqualFold(host.ProfileID, wantProfile) &&
			strings.EqualFold(host.Fingerprint, wantFP) {
			return true, ""
		}
	}
	return false, "No verified isolated browser runtime matches the paired host and profile"
}

// BrowserInspectRuntimeReady verifies that a fresh runner registry advertises an isolated loopback browser runtime matching profileID and fingerprint.
func BrowserInspectRuntimeReady(profileID, fingerprint string) (bool, string) {
	return RuntimeReadyForHost(LoadCodingRegistry(), profileID, fingerprint)
}

func hasSensitiveQueryString(rawQuery string) bool {
	if rawQuery == "" {
		return false
	}
	vals, err := url.ParseQuery(rawQuery)
	for k := range vals {
		if sensitiveURLParamRE.MatchString(strings.TrimSpace(k)) {
			return true
		}
	}
	if err != nil {
		// Split across '&' and ';' so an invalid sibling parameter cannot mask a credential key.
		for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
			k, _, _ := strings.Cut(part, "=")
			if dk, uErr := url.QueryUnescape(k); uErr == nil {
				k = dk
			}
			if sensitiveURLParamRE.MatchString(strings.TrimSpace(k)) {
				return true
			}
		}
	}
	return false
}

func fragmentHasSensitiveParam(rawFrag string) bool {
	if rawFrag == "" {
		return false
	}
	if _, fragQuery, hasQ := strings.Cut(rawFrag, "?"); hasQ {
		if hasSensitiveQueryString(fragQuery) {
			return true
		}
	}
	return hasSensitiveQueryString(rawFrag)
}

// HasCredentialBearingURL reports whether raw carries URL userinfo credentials or sensitive query/fragment parameters.
func HasCredentialBearingURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if u.User != nil {
		return true
	}
	if hasSensitiveQueryString(u.RawQuery) {
		return true
	}
	return fragmentHasSensitiveParam(u.Fragment)
}

// ScrubSensitiveURLsInText masks URL userinfo credentials and sensitive query/fragment parameters inside free text while preserving ordinary URLs.
func ScrubSensitiveURLsInText(raw string) string {
	if raw == "" {
		return ""
	}
	return urlInTextRE.ReplaceAllStringFunc(raw, func(match string) string {
		trimmed := match
		suffix := ""
		for len(trimmed) > 0 && strings.ContainsRune(".,);!?", rune(trimmed[len(trimmed)-1])) {
			suffix = trimmed[len(trimmed)-1:] + suffix
			trimmed = trimmed[:len(trimmed)-1]
		}
		u, err := url.Parse(trimmed)
		if err != nil {
			return match
		}
		changed := false
		if u.User != nil {
			u.User = url.User("[REDACTED]")
			changed = true
		}
		if u.RawQuery != "" {
			parts := strings.Split(u.RawQuery, "&")
			for i, part := range parts {
				k, _, hasEq := strings.Cut(part, "=")
				decodedKey, err := url.QueryUnescape(k)
				if err != nil {
					decodedKey = k
				}
				if hasEq && sensitiveURLParamRE.MatchString(strings.TrimSpace(decodedKey)) {
					parts[i] = k + "=[REDACTED]"
					changed = true
				}
			}
			if changed {
				u.RawQuery = strings.Join(parts, "&")
			}
		}
		if u.Fragment != "" && fragmentHasSensitiveParam(u.Fragment) {
			u.Fragment = "[REDACTED]"
			changed = true
		}
		if !changed {
			return match
		}
		return u.String() + suffix
	})
}

// PreserveSafeURLFragment appends raw's escaped fragment to clean when non-empty and free of credential parameters.
func PreserveSafeURLFragment(raw, clean string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Fragment == "" {
		return clean
	}
	if fragmentHasSensitiveParam(u.Fragment) {
		return clean
	}
	return clean + "#" + u.EscapedFragment()
}

// RedactComputerUseURL masks sensitive query parameter values and sensitive fragments on a normalized URL.
func RedactComputerUseURL(raw string) string {
	_, clean, ok := NormalizeComputerUseDestinationURL(raw)
	if !ok {
		return ""
	}
	u, err := url.Parse(clean)
	if err != nil {
		return ""
	}
	q := u.Query()
	changed := false
	for qk := range q {
		if sensitiveURLParamRE.MatchString(qk) {
			q.Set(qk, "[REDACTED]")
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	}
	u.Fragment = ""
	out := PreserveSafeURLFragment(raw, u.String())
	return core.Truncate(out, 512)
}

// IsSensitiveFormField reports whether a form field name/key may carry credentials or PII secrets.
func IsSensitiveFormField(name string) bool {
	return sensitiveFormFieldRE.MatchString(strings.TrimSpace(name))
}

// RedactBrowserInspectReceipt returns a bounded, redacted receipt map for browser.inspect outcomes.
func RedactBrowserInspectReceipt(raw map[string]any) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	copyStr := func(key string, limit int) {
		if v, ok := raw[key].(string); ok && strings.TrimSpace(v) != "" {
			if key == "url" || key == "resultUrl" {
				if safe := RedactComputerUseURL(v); safe != "" {
					out[key] = core.Truncate(safe, limit)
				}
				return
			}
			out[key] = RedactComputerUseTextBounded(v, limit)
		}
	}
	copyStr("origin", 240)
	copyStr("url", 512)
	copyStr("title", 160)
	if v, ok := raw["domHash"].(string); ok {
		h := strings.ToLower(strings.TrimSpace(v))
		if tools.SHA256RE.MatchString(h) {
			out["domHash"] = h
		}
	}
	copyStr("profileId", 80)
	copyStr("runtime", 80)
	copyStr("takeoverReason", 80)
	copyStr("summary", 400)
	copyStr("verification", 400)
	copyStr("error", 400)
	if v, ok := raw["takeoverRequired"].(bool); ok {
		out["takeoverRequired"] = v
	}
	if v, ok := raw["httpStatus"].(float64); ok && v >= 0 && v < 1000 {
		out["httpStatus"] = int(v)
	}
	if v, ok := raw["blockedRequests"].(float64); ok && v >= 0 && v < 100000 {
		out["blockedRequests"] = int(v)
	}
	if reasons, ok := raw["blockedReasons"].([]any); ok {
		cleanReasons := make([]string, 0, min(len(reasons), 6))
		for _, item := range reasons {
			if s, ok := item.(string); ok && len(cleanReasons) < 6 {
				cleanReasons = append(cleanReasons, RedactComputerUseText(s))
			}
		}
		if len(cleanReasons) > 0 {
			out["blockedReasons"] = cleanReasons
		}
	}
	if takeover, _ := out["takeoverRequired"].(bool); !takeover {
		copyStr("confirmationText", 320)
		copyStr("alertText", 320)
		copyStr("statusText", 320)
		copyStr("text", 4000)
		copyNonNegInt := func(src map[string]any, dst map[string]any, key string, limit int) {
			switch v := src[key].(type) {
			case float64:
				if v >= 0 && v < float64(limit) {
					dst[key] = int(v)
				}
			case int:
				if v >= 0 && v < limit {
					dst[key] = v
				}
			case int64:
				if v >= 0 && v < int64(limit) {
					dst[key] = int(v)
				}
			}
		}
		copyNonNegInt(raw, out, "formCount", 100000)
		if v, ok := raw["formsComplete"].(bool); ok {
			out["formsComplete"] = v
		}
		if fieldsRaw, ok := raw["fields"].([]any); ok {
			fields := make([]map[string]string, 0, min(len(fieldsRaw), 20))
			for _, item := range fieldsRaw {
				if len(fields) >= 20 {
					break
				}
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				name, _ := m["name"].(string)
				value, _ := m["value"].(string)
				name = RedactComputerUseText(name)
				if name == "" {
					continue
				}
				if IsSensitiveFormField(name) {
					value = "[REDACTED]"
				} else {
					value = RedactComputerUseText(value)
				}
				fields = append(fields, map[string]string{"name": name, "value": value})
			}
			if len(fields) > 0 {
				out["fields"] = fields
			}
		}
		if formsRaw, ok := raw["forms"].([]any); ok {
			forms := make([]map[string]any, 0, min(len(formsRaw), 6))
			for _, item := range formsRaw {
				if len(forms) >= 6 {
					break
				}
				fm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				selector, _ := fm["selector"].(string)
				if strings.TrimSpace(selector) == "" {
					continue
				}
				method, _ := fm["method"].(string)
				action, _ := fm["action"].(string)
				submitSel, _ := fm["submitSelector"].(string)
				cleanForm := map[string]any{
					"selector": RedactComputerUseText(selector),
					"method":   strings.ToUpper(core.Truncate(strings.TrimSpace(method), 12)),
				}
				if strings.TrimSpace(action) != "" {
					cleanForm["action"] = RedactComputerUseURL(action)
				}
				if strings.TrimSpace(submitSel) != "" {
					cleanForm["submitSelector"] = RedactComputerUseText(submitSel)
				}
				copyNonNegInt(fm, cleanForm, "submitterCount", 100000)
				if submittersRaw, ok := fm["submitters"].([]any); ok {
					submitters := make([]map[string]string, 0, min(len(submittersRaw), 8))
					for _, subItem := range submittersRaw {
						if len(submitters) >= 8 {
							break
						}
						sm, ok := subItem.(map[string]any)
						if !ok {
							continue
						}
						subSel, _ := sm["selector"].(string)
						if strings.TrimSpace(subSel) == "" {
							continue
						}
						subMethod, _ := sm["method"].(string)
						subAction, _ := sm["action"].(string)
						cleanSub := map[string]string{
							"selector": RedactComputerUseText(subSel),
						}
						if strings.TrimSpace(subMethod) != "" {
							cleanSub["method"] = strings.ToUpper(core.Truncate(strings.TrimSpace(subMethod), 12))
						}
						if strings.TrimSpace(subAction) != "" {
							cleanSub["action"] = RedactComputerUseURL(subAction)
						}
						submitters = append(submitters, cleanSub)
					}
					if len(submitters) > 0 {
						cleanForm["submitters"] = submitters
					}
				}
				if inputsRaw, ok := fm["inputs"].([]any); ok {
					inputs := make([]map[string]string, 0, min(len(inputsRaw), 16))
					for _, inpItem := range inputsRaw {
						if len(inputs) >= 16 {
							break
						}
						im, ok := inpItem.(map[string]any)
						if !ok {
							continue
						}
						name, _ := im["name"].(string)
						typ, _ := im["type"].(string)
						sel, _ := im["selector"].(string)
						label, _ := im["label"].(string)
						if strings.TrimSpace(name) == "" && strings.TrimSpace(sel) == "" {
							continue
						}
						if strings.EqualFold(strings.TrimSpace(typ), "password") {
							continue
						}
						inputs = append(inputs, map[string]string{
							"name":     RedactComputerUseText(name),
							"type":     core.Truncate(strings.ToLower(strings.TrimSpace(typ)), 32),
							"selector": RedactComputerUseText(sel),
							"label":    RedactComputerUseText(label),
						})
					}
					if len(inputs) > 0 {
						cleanForm["inputs"] = inputs
					}
				}
				forms = append(forms, cleanForm)
			}
			if len(forms) > 0 {
				out["forms"] = forms
			}
		}
	} else {
		out["text"] = ""
	}
	return out
}

// RedactBrowserSubmitReceipt returns a bounded, redacted receipt map for browser.submit outcomes.
func RedactBrowserSubmitReceipt(raw map[string]any) map[string]any {
	out := RedactBrowserInspectReceipt(raw)
	if len(raw) == 0 {
		return out
	}
	if v, ok := raw["resultUrl"].(string); ok && strings.TrimSpace(v) != "" {
		if safe := RedactComputerUseURL(v); safe != "" {
			out["resultUrl"] = core.Truncate(safe, 512)
		}
	}
	for _, hKey := range []string{"preDomHash", "postDomHash"} {
		if v, ok := raw[hKey].(string); ok {
			h := strings.ToLower(strings.TrimSpace(v))
			if tools.SHA256RE.MatchString(h) {
				out[hKey] = h
			}
		}
	}
	for _, idKey := range []string{"observationRunId", "reconciliationRunId", "reconciledByRunId"} {
		if v, ok := raw[idKey].(string); ok {
			id := strings.ToLower(strings.TrimSpace(v))
			if core.UUIDRE.MatchString(id) {
				out[idKey] = id
			}
		}
	}
	for _, strKey := range []string{"failureCode", "lastReconciliationState"} {
		if v, ok := raw[strKey].(string); ok && strings.TrimSpace(v) != "" {
			out[strKey] = core.Truncate(RedactComputerUseText(v), 80)
		}
	}
	if v, ok := raw["nextStep"].(string); ok && strings.TrimSpace(v) != "" {
		out["nextStep"] = RedactComputerUseTextBounded(v, 300)
	}
	if v, ok := raw["targetSelector"].(string); ok && strings.TrimSpace(v) != "" {
		out["targetSelector"] = core.Truncate(RedactComputerUseText(v), 240)
	}
	if v, ok := raw["statusText"].(string); ok && strings.TrimSpace(v) != "" {
		out["statusText"] = RedactComputerUseTextBounded(v, 400)
	}
	if v, ok := raw["confirmation"].(string); ok && strings.TrimSpace(v) != "" {
		out["confirmation"] = RedactComputerUseTextBounded(v, 400)
	}
	if v, ok := raw["submitted"].(bool); ok {
		out["submitted"] = v
	}
	if v, ok := raw["readBackVerified"].(bool); ok {
		out["readBackVerified"] = v
	}
	if takeover, _ := out["takeoverRequired"].(bool); takeover {
		out["readBackVerified"] = false
		delete(out, "statusText")
		delete(out, "confirmation")
		delete(out, "fields")
		delete(out, "forms")
		delete(out, "submittedFields")
	} else if submittedRaw, ok := raw["submittedFields"].(map[string]any); ok && len(submittedRaw) > 0 {
		strMap := make(map[string]string, min(len(submittedRaw), 20))
		for k, val := range submittedRaw {
			if len(strMap) >= 20 {
				break
			}
			s, ok := val.(string)
			if !ok {
				continue
			}
			strMap[core.Truncate(RedactComputerUseText(k), 120)] = s
		}
		if len(strMap) > 0 {
			out["submittedFields"] = RedactComputerUseMap(strMap)
		}
	}
	return out
}

// RedactComputerUseMap redacts credential-bearing keys and values from a computer-use parameter map.
func RedactComputerUseMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if IsSensitiveFormField(k) {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = RedactComputerUseText(v)
	}
	return out
}

// IsLoopbackHostname reports whether host names localhost/loopback.
func IsLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

// IsBlockedNetworkHost rejects wildcards, internal metadata suffixes, and private network IPs.
func IsBlockedNetworkHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || strings.Contains(h, "*") || h == "0.0.0.0" || h == "::" {
		return true
	}
	if IsLoopbackHostname(h) {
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

// NormalizeComputerUseOrigin validates and canonicalizes an allowed origin string.
func NormalizeComputerUseOrigin(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 || core.HasControlOrBidi(false, trimmed) || strings.Contains(trimmed, "*") {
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
	if host == "" || IsBlockedNetworkHost(host) {
		return "", false
	}
	switch scheme {
	case "https":
	case "http":
		if !IsLoopbackHostname(host) {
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

// NormalizeComputerUseDestinationURL validates a full destination URL against scheme, SSRF, and origin safety rules.
func NormalizeComputerUseDestinationURL(raw string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 || core.HasControlOrBidi(false, trimmed) || core.ContainsUnsafeURI(trimmed) {
		return "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.Host == "" {
		return "", "", false
	}
	originStr := u.Scheme + "://" + u.Host
	normOrigin, ok := NormalizeComputerUseOrigin(originStr)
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

// ValidateComputerUseApp validates an allowlisted desktop application identifier and blocks privileged apps.
func ValidateComputerUseApp(appID string) (string, bool) {
	trimmed := strings.TrimSpace(appID)
	if trimmed == "" || core.HasControlOrBidi(false, trimmed) || strings.ContainsAny(trimmed, `*/\`) {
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

// IsIsolatedBrowserProfile verifies that profileID is an isolated continuum-* profile rather than a personal browser profile.
func IsIsolatedBrowserProfile(profileID string) bool {
	trimmed := strings.TrimSpace(profileID)
	if trimmed == "" || core.HasControlOrBidi(false, trimmed) {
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

// ValidComputerUseTransferName checks upload/download filenames for traversal or executable extensions.
func ValidComputerUseTransferName(name string, allowSubdir bool) bool {
	if name == "" || len(name) > 256 || core.HasControlOrBidi(false, name) {
		return false
	}
	if allowSubdir {
		if !core.ValidArtifactPath(name) {
			return false
		}
	} else if !computerUseDownloadFile.MatchString(name) {
		return false
	}
	ext := strings.ToLower(path.Ext(name))
	return !blockedComputerUseTransferExts[ext]
}

// IsComputerUseWriteOp reports whether actionKind or op performs a consequential mutation or transfer.
func IsComputerUseWriteOp(actionKind, op string) bool {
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

// SealComputerUseAction returns the canonical SHA-256 approval hash for a computer-use request.
func SealComputerUseAction(req core.ComputerUseActionRequest, normalizedDest, resolvedProfile string, policyVersion int) string {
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
		HostID           string   `json:"hostId"`
		ProfileID        string   `json:"profileId"`
		ObservationRunID string   `json:"observationRunId,omitempty"`
		DOMHash          string   `json:"domHash,omitempty"`
		UploadPath       string   `json:"uploadPath,omitempty"`
		DownloadName     string   `json:"downloadName,omitempty"`
		DownloadBytes    int64    `json:"downloadBytes,omitempty"`
		PolicyVersion    int      `json:"policyVersion"`
	}{
		Tool:             strings.ToLower(strings.TrimSpace(req.Tool)),
		Mode:             strings.ToLower(strings.TrimSpace(req.Mode)),
		ActionKind:       strings.ToLower(strings.TrimSpace(req.ActionKind)),
		Operation:        strings.ToLower(strings.TrimSpace(req.Operation)),
		Destination:      normalizedDest,
		Target:           strings.TrimSpace(req.Target),
		Payload:          pairs,
		HostID:           strings.ToLower(strings.TrimSpace(req.HostID)),
		ProfileID:        resolvedProfile,
		ObservationRunID: strings.ToLower(strings.TrimSpace(req.ObservationRunID)),
		DOMHash:          strings.ToLower(strings.TrimSpace(req.DOMHash)),
		UploadPath:       strings.TrimSpace(req.UploadPath),
		DownloadName:     strings.TrimSpace(req.DownloadName),
		DownloadBytes:    req.DownloadBytes,
		PolicyVersion:    policyVersion,
	}
	raw, _ := json.Marshal(canonical)
	return core.Digest(raw)
}

// LoadComputerUsePolicyTx loads the owner's computer-use policy or returns fail-closed defaults.
func (s *Service) LoadComputerUsePolicyTx(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, owner string) (core.ComputerUsePolicy, error) {
	p := DefaultComputerUsePolicy()
	reg := LoadCodingRegistry()
	if !reg.UpdatedAt.IsZero() {
		p.RuntimeHosts = reg.Browser.Hosts
		p.RuntimeError = RedactComputerUseText(reg.Browser.Error)
	}
	checkRuntime := func() {
		if reg.UpdatedAt.IsZero() || !reg.Browser.Available || !reg.Browser.LoopbackOnly || len(reg.Browser.Hosts) == 0 {
			return
		}
		var profileID, fingerprint string
		for _, host := range reg.Browser.Hosts {
			if !host.LoopbackOnly {
				continue
			}
			err := q.QueryRow(ctx, `SELECT profile_id,fingerprint FROM computer_use_hosts
 WHERE owner=$1 AND status='paired' AND browser_allowed=true
 AND lower(profile_id)=lower($2) AND lower(fingerprint)=lower($3) LIMIT 1`,
				owner, host.ProfileID, host.Fingerprint).Scan(&profileID, &fingerprint)
			if err == nil && profileID != "" {
				if ready, _ := RuntimeReadyForHost(reg, profileID, fingerprint); ready {
					p.RuntimeAvailable = true
					return
				}
			}
		}
	}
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
		checkRuntime()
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
	checkRuntime()
	return p, nil
}

// ComputerUsePolicyHandler serves GET/PUT /api/computer-use/policy.
func (s *Service) ComputerUsePolicyHandler(w http.ResponseWriter, r *http.Request, owner string) {
	ctx := r.Context()
	if r.Method == "GET" {
		p, err := s.LoadComputerUsePolicyTx(ctx, s.deps.DB, owner)
		if err != nil {
			core.Internal(w, err)
			return
		}
		core.Encode(w, 200, p)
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
	if !core.Decode(w, r, &input) {
		return
	}
	if input.IsolatedProfile != nil && !*input.IsolatedProfile {
		core.Fail(w, 400, "Browser automation requires an isolated profile")
		return
	}
	if input.CredentialMode != "" && input.CredentialMode != ComputerUseCredentialMode {
		core.Fail(w, 400, "Credential handling must remain owner_takeover_only")
		return
	}
	maxDownload := computerUseDefaultMaxDownload
	if input.MaxDownloadBytes != nil {
		maxDownload = *input.MaxDownloadBytes
	}
	if maxDownload < 0 || maxDownload > computerUseMaxDownloadLimit {
		core.Fail(w, 400, "Download size limit must be between 0 and 50 MiB")
		return
	}
	origins := make([]string, 0, len(input.AllowedOrigins))
	for _, raw := range input.AllowedOrigins {
		norm, ok := NormalizeComputerUseOrigin(raw)
		if !ok {
			core.Fail(w, 400, "Invalid or unsafe origin in allowedOrigins")
			return
		}
		if !slices.Contains(origins, norm) {
			origins = append(origins, norm)
		}
	}
	apps := make([]string, 0, len(input.AllowedApps))
	for _, raw := range input.AllowedApps {
		norm, ok := ValidateComputerUseApp(raw)
		if !ok {
			core.Fail(w, 400, "Invalid or blocked application in allowedApps")
			return
		}
		if !slices.Contains(apps, norm) {
			apps = append(apps, norm)
		}
	}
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
	prev, err := s.LoadComputerUsePolicyTx(ctx, tx, owner)
	if err != nil {
		core.Internal(w, err)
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
		stopReason = RedactComputerUseText(input.StopReason)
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
		ComputerUseCredentialMode, originsJSON, appsJSON, maxDownload, stopActive, stopReason); err != nil {
		core.Internal(w, err)
		return
	}
	if stopActive {
		if err = CancelComputerUseRunsTx(ctx, tx, owner, "", "emergency_stop"); err != nil {
			core.Internal(w, err)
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
		core.Internal(w, err)
		return
	}
	updated, err := s.LoadComputerUsePolicyTx(ctx, s.deps.DB, owner)
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, updated)
}

// CancelComputerUseRunsTx cancels in-flight computer-use runs and their active jobs when emergency stop or host revocation occurs.
// Executing spool-backed write runs (e.g. browser.submit) keep their active job lease and empty outcome so the worker can collect the runner receipt or mark them uncertain.
func CancelComputerUseRunsTx(ctx context.Context, tx pgx.Tx, owner, hostID, reason string) error {
	cleanReason := RedactComputerUseText(reason)
	if cleanReason == "" {
		cleanReason = "computer_use_cancelled"
	}
	_, err := tx.Exec(ctx, `WITH target_runs AS (
 SELECT id, (tool = ANY($4) AND state='executing') AS await_receipt
 FROM runs
 WHERE owner=$1 AND (tool LIKE 'browser.%' OR tool LIKE 'desktop.%' OR tool LIKE 'computer.%')
   AND state IN('approval','queued','executing','waiting','owner_takeover_required')
   AND ($2='' OR payload->>'hostId'=$2)
 FOR UPDATE
),
cancelled_runs AS (
 UPDATE runs r SET state='cancelled',
   outcome=CASE WHEN t.await_receipt THEN r.outcome ELSE jsonb_build_object('error',$3::text) END
 FROM target_runs t
 WHERE r.owner=$1 AND r.id=t.id
 RETURNING r.id, t.await_receipt
),
stopped_jobs AS (
 UPDATE jobs SET active=false,lease_token=NULL,lease_until=NULL
 WHERE owner=$1 AND kind='run' AND target IN (SELECT id FROM cancelled_runs WHERE NOT await_receipt)
)
INSERT INTO run_events(owner,run,stage,data)
SELECT $1,id,CASE WHEN await_receipt THEN 'cancelling' ELSE 'cancelled' END,jsonb_build_object('reason',$3::text)
FROM cancelled_runs`,
		owner, hostID, cleanReason, core.AwaitsReceiptOnCancelTools())
	return err
}

// ComputerUseStop engages the computer-use emergency kill switch for owner.
func (s *Service) ComputerUseStop(w http.ResponseWriter, r *http.Request, owner string) {
	var input struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength > 0 && !core.Decode(w, r, &input) {
		return
	}
	ctx := r.Context()
	reason := RedactComputerUseText(input.Reason)
	if reason == "" {
		reason = "Owner emergency stop engaged"
	}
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
	if _, err = tx.Exec(ctx, `INSERT INTO computer_use_policies(owner,emergency_stop,stopped_at,stop_reason,policy_version,updated_at)
 VALUES($1,true,now(),$2,2,now())
 ON CONFLICT (owner) DO UPDATE SET
 emergency_stop=true,
 stopped_at=now(),
 stop_reason=EXCLUDED.stop_reason,
 policy_version=computer_use_policies.policy_version+1,
 updated_at=now()`, owner, reason); err != nil {
		core.Internal(w, err)
		return
	}
	if err = CancelComputerUseRunsTx(ctx, tx, owner, "", "emergency_stop"); err != nil {
		core.Internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Computer-use emergency stop engaged"); err != nil {
		core.Internal(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		core.Internal(w, err)
		return
	}
	updated, err := s.LoadComputerUsePolicyTx(ctx, s.deps.DB, owner)
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, updated)
}

// ComputerUseHosts lists paired/revoked computer-use hosts or pairs a new host.
func (s *Service) ComputerUseHosts(w http.ResponseWriter, r *http.Request, owner string) {
	ctx := r.Context()
	if r.Method == "GET" {
		rows, err := s.deps.DB.Query(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 ORDER BY paired_at DESC`, owner)
		if err != nil {
			core.Internal(w, err)
			return
		}
		defer rows.Close()
		items := []core.ComputerUseHost{}
		for rows.Next() {
			var h core.ComputerUseHost
			if err := rows.Scan(&h.ID, &h.Label, &h.Fingerprint, &h.BrowserAllowed, &h.DesktopAllowed, &h.ProfileID, &h.Status, &h.PairedAt, &h.RevokedAt); err != nil {
				core.Internal(w, err)
				return
			}
			items = append(items, h)
		}
		if rows.Err() != nil {
			core.Internal(w, rows.Err())
			return
		}
		core.Encode(w, 200, items)
		return
	}
	var input struct {
		Label          string `json:"label"`
		Fingerprint    string `json:"fingerprint"`
		ProfileID      string `json:"profileId"`
		BrowserAllowed bool   `json:"browserAllowed"`
		DesktopAllowed bool   `json:"desktopAllowed"`
	}
	if !core.Decode(w, r, &input) {
		return
	}
	label := strings.TrimSpace(input.Label)
	fingerprint := strings.ToLower(strings.TrimSpace(input.Fingerprint))
	profileID := strings.ToLower(strings.TrimSpace(input.ProfileID))
	if label == "" || len(label) > 120 || core.HasControlOrBidi(false, label) ||
		!tools.SHA256RE.MatchString(fingerprint) || !IsIsolatedBrowserProfile(profileID) {
		core.Fail(w, 400, "Provide a valid host label, SHA-256 fingerprint, and isolated continuum-* profileId")
		return
	}
	rawToken := make([]byte, 32)
	if _, err := rand.Read(rawToken); err != nil {
		core.Internal(w, err)
		return
	}
	pairingToken := "cu_" + hex.EncodeToString(rawToken)
	tokenHash := core.Digest([]byte(pairingToken))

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
	policy, err := s.LoadComputerUsePolicyTx(ctx, tx, owner)
	if err != nil {
		core.Internal(w, err)
		return
	}
	if policy.EmergencyStop {
		core.Fail(w, 403, "Clear computer-use emergency stop before pairing a host")
		return
	}
	var host core.ComputerUseHost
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
		core.Internal(w, err)
		return
	}
	core.Encode(w, 201, map[string]any{
		"host":         host,
		"pairingToken": pairingToken,
	})
}

// ComputerUseRevokeHost revokes an active paired computer-use host and bumps policy_version.
func (s *Service) ComputerUseRevokeHost(w http.ResponseWriter, r *http.Request, owner, id string) {
	ctx := r.Context()
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Host not found")
		return
	}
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
	var host core.ComputerUseHost
	err = tx.QueryRow(ctx, `UPDATE computer_use_hosts SET status='revoked',revoked_at=now()
 WHERE owner=$1 AND id=$2 AND status='paired'
 RETURNING id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at`, owner, id).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 404, "Active paired host not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO computer_use_policies(owner,policy_version,updated_at)
 VALUES($1,2,now()) ON CONFLICT (owner) DO UPDATE SET
 policy_version=computer_use_policies.policy_version+1,updated_at=now()`, owner); err != nil {
		core.Internal(w, err)
		return
	}
	if err = CancelComputerUseRunsTx(ctx, tx, owner, id, "host_revoked"); err != nil {
		core.Internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, owner, "Revoked computer-use host "+id); err != nil {
		core.Internal(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, host)
}

// EvaluateComputerUseGate runs the fail-closed computer-use gate checks for req.
func (s *Service) EvaluateComputerUseGate(ctx context.Context, owner string, req core.ComputerUseActionRequest) (int, core.ComputerUseGateResult, error) {
	return s.EvaluateComputerUseGateTx(ctx, s.deps.DB, owner, req)
}

// EvaluateComputerUseGateTx runs the fail-closed computer-use gate checks using the supplied queryer/transaction.
func (s *Service) EvaluateComputerUseGateTx(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, owner string, req core.ComputerUseActionRequest) (int, core.ComputerUseGateResult, error) {
	policy, err := s.LoadComputerUsePolicyTx(ctx, q, owner)
	if err != nil {
		return 500, core.ComputerUseGateResult{}, err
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
	isWrite := IsComputerUseWriteOp(req.ActionKind, req.Operation)
	kindLabel := "read"
	if isWrite {
		kindLabel = "write"
	}
	baseResult := core.ComputerUseGateResult{
		Mode:            mode,
		ActionKind:      kindLabel,
		PolicyVersion:   policy.PolicyVersion,
		ManualRequired:  isWrite,
		AutoApproved:    false,
		IsolatedProfile: policy.IsolatedProfile,
		CredentialMode:  policy.CredentialMode,
	}
	deny := func(statusCode int, statusName, reason string, audit bool) (int, core.ComputerUseGateResult, error) {
		cleanReason := RedactComputerUseText(reason)
		res := baseResult
		res.Allowed = false
		res.Status = statusName
		res.Reason = cleanReason
		if audit {
			// Only write directly to the pool when not running inside a transaction that may hold LockOwner.
			if pool, ok := q.(*pgxpool.Pool); ok {
				core.AuditSecurityFailure(ctx, pool, owner, "Blocked computer-use "+mode+" "+kindLabel+": "+cleanReason)
			}
		}
		return statusCode, res, nil
	}

	if core.HasControlOrBidi(false, req.Tool, req.Mode, req.ActionKind, req.Operation, req.Destination, req.Target, req.HostID, req.ProfileID, req.UploadPath, req.DownloadName) {
		return deny(400, "invalid", "Control or bidirectional override characters are not allowed", true)
	}
	for k, v := range req.Payload {
		if core.HasControlOrBidi(true, k, v) || core.ContainsUnsafeURI(v) {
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
	if policy.CredentialMode != ComputerUseCredentialMode {
		return deny(403, "credential_policy_blocked", "Credential handling policy blocks automated access", true)
	}
	if mode != "browser" && mode != "desktop" {
		return deny(400, "invalid_mode", "Specify browser or desktop computer-use mode", false)
	}
	if !core.UUIDRE.MatchString(req.HostID) {
		return deny(403, "host_unpaired", "Pair and select a trusted host before computer use", true)
	}
	var host core.ComputerUseHost
	err = q.QueryRow(ctx, `SELECT id,label,fingerprint,browser_allowed,desktop_allowed,profile_id,status,paired_at,revoked_at
 FROM computer_use_hosts WHERE owner=$1 AND id=$2`, owner, req.HostID).
		Scan(&host.ID, &host.Label, &host.Fingerprint, &host.BrowserAllowed, &host.DesktopAllowed, &host.ProfileID, &host.Status, &host.PairedAt, &host.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && host.Status != "paired") {
		return deny(403, "host_revoked", "Trusted host is unpaired or revoked", true)
	}
	if err != nil {
		return 500, core.ComputerUseGateResult{}, err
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
			profile = strings.ToLower(strings.TrimSpace(host.ProfileID))
		}
		if !IsIsolatedBrowserProfile(profile) || !strings.EqualFold(profile, host.ProfileID) {
			return deny(403, "profile_violation", "Personal or unpinned browser profiles are blocked", true)
		}
		baseResult.ProfileID = strings.ToLower(strings.TrimSpace(host.ProfileID))
		origin, cleanURL, ok := NormalizeComputerUseDestinationURL(req.Destination)
		if !ok {
			return deny(403, "origin_blocked", "Destination URL uses an unsafe scheme, private network, or invalid origin", true)
		}
		if !slices.Contains(policy.AllowedOrigins, origin) {
			return deny(403, "origin_out_of_scope", "Origin "+origin+" is outside the approved site allowlist", true)
		}
		cleanURL = PreserveSafeURLFragment(req.Destination, cleanURL)
		if ready, reason := BrowserInspectRuntimeReady(host.ProfileID, host.Fingerprint); !ready || !policy.RuntimeAvailable {
			if reason == "" {
				reason = "Browser inspection runtime is not ready for the selected host"
			}
			return deny(409, "runtime_unavailable", reason, true)
		}
		normalizedDest = cleanURL
	} else {
		if !policy.DesktopEnabled || !host.DesktopAllowed {
			return deny(403, "disabled", "Desktop computer use is disabled by policy or host pairing", true)
		}
		appID, ok := ValidateComputerUseApp(req.Destination)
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
		if !policy.AllowUploads || !ValidComputerUseTransferName(req.UploadPath, true) {
			return deny(403, "upload_blocked", "Upload is disabled or path violates staging rules", true)
		}
	}
	if strings.EqualFold(req.Operation, "download") || req.DownloadName != "" {
		if !policy.AllowDownloads || !ValidComputerUseTransferName(req.DownloadName, false) ||
			req.DownloadBytes < 0 || req.DownloadBytes > int64(policy.MaxDownloadBytes) {
			return deny(403, "download_blocked", "Download is disabled, unsafe file type, or exceeds size limit", true)
		}
	}

	seal := SealComputerUseAction(req, normalizedDest, baseResult.ProfileID, policy.PolicyVersion)
	baseResult.ApprovalHash = seal
	if req.SealedPolicyVersion > 0 && req.SealedPolicyVersion != policy.PolicyVersion {
		return deny(409, "approval_invalidated", "Destination, payload, host, or policy changed since approval", true)
	}
	if req.ApprovalHash != "" {
		if req.SealedPolicyVersion != policy.PolicyVersion || !strings.EqualFold(strings.TrimSpace(req.ApprovalHash), seal) {
			return deny(409, "approval_invalidated", "Destination, payload, host, or policy changed since approval", true)
		}
	}
	baseResult.Allowed = true
	baseResult.Status = "gated_ready"
	return 200, baseResult, nil
}

// ComputerUseEvaluate serves POST /api/computer-use/evaluate.
func (s *Service) ComputerUseEvaluate(w http.ResponseWriter, r *http.Request, owner string) {
	var req core.ComputerUseActionRequest
	if !core.Decode(w, r, &req) {
		return
	}
	status, res, err := s.EvaluateComputerUseGate(r.Context(), owner, req)
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, status, res)
}
