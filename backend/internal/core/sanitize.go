package core

import (
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

var memorySourceURLRE = regexp.MustCompile(`^/\?view=memory&(?:source|conversation)=[0-9a-f-]{36}$`)
var markdownLinkTargetRE = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
var unsafeURISchemeRE = regexp.MustCompile(`(?i)(?:^|[\s(<"'])((?:javascript|vbscript|data|blob|file|about|chrome|view-source)\s*:)`)

var allowedExternalLinkHosts = map[string]bool{
	"github.com":          true,
	"mail.google.com":     true,
	"www.google.com":      true,
	"calendar.google.com": true,
}

var dangerousRefSchemes = map[string]bool{
	"javascript": true, "vbscript": true, "data": true, "file": true, "blob": true,
	"about": true, "chrome": true, "view-source": true, "jar": true, "php": true,
	"phar": true, "ftp": true, "ldap": true, "ldaps": true, "smb": true,
	"ssh": true, "telnet": true, "gopher": true, "ms-msdt": true, "intent": true,
}

var allowedRefPrefixes = map[string]bool{
	"commit": true, "run": true, "base": true, "model": true, "artifact": true,
	"issue": true, "pr": true, "pull": true, "branch": true, "tag": true,
	"task": true, "source": true, "workflow": true, "tests_provenance": true, "sha256": true,
}

// IsBidiControl reports whether r is a Unicode directional formatting rune.
func IsBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// IsUnsafeControlRune reports whether r is a disallowed control or bidi rune.
func IsUnsafeControlRune(r rune, allowNewlineTab bool) bool {
	if IsBidiControl(r) {
		return true
	}
	if allowNewlineTab && (r == '\n' || r == '\r' || r == '\t') {
		return false
	}
	return unicode.IsControl(r)
}

// HasControlOrBidi reports whether any of values contains disallowed control or bidi runes.
func HasControlOrBidi(allowNewlineTab bool, values ...string) bool {
	for _, v := range values {
		if strings.ContainsFunc(v, func(r rune) bool { return IsUnsafeControlRune(r, allowNewlineTab) }) {
			return true
		}
	}
	return false
}

// SanitizeUntrustedText strips disallowed control and bidi runes from untrusted text.
func SanitizeUntrustedText(s string, allowNewlineTab bool) string {
	if !HasControlOrBidi(allowNewlineTab, s) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if IsUnsafeControlRune(r, allowNewlineTab) {
			return -1
		}
		return r
	}, s)
}

// SanitizeDisplayURL restricts clickable external URLs to known provider HTTPS origins and internal Memory routes.
func SanitizeDisplayURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 || HasControlOrBidi(false, trimmed) {
		return ""
	}
	if memorySourceURLRE.MatchString(trimmed) {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if !allowedExternalLinkHosts[host] {
		return ""
	}
	return u.String()
}

// ContainsUnsafeURI reports whether text contains dangerous URI schemes in prose or markdown links.
func ContainsUnsafeURI(text string) bool {
	if unsafeURISchemeRE.MatchString(text) {
		return true
	}
	for _, match := range markdownLinkTargetRE.FindAllStringSubmatch(text, -1) {
		target := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return -1
			}
			return r
		}, match[1])
		lower := strings.ToLower(target)
		if prefix, _, ok := strings.Cut(lower, ":"); ok && dangerousRefSchemes[prefix] {
			return true
		}
	}
	return false
}

// ValidArtifactPath validates relative artifact paths without traversal, Windows slashes, or control characters.
func ValidArtifactPath(item string) bool {
	if item == "" || item == "." || len(item) > 512 || HasControlOrBidi(false, item) {
		return false
	}
	if strings.HasPrefix(item, "~") || strings.ContainsAny(item, `\:`) || !fs.ValidPath(item) {
		return false
	}
	return true
}

// ValidAgentRef validates untrusted coding agent references (HTTP(S) URLs, relative paths, or safe typed prefixes).
func ValidAgentRef(item string) bool {
	if item == "" || len(item) > 512 || HasControlOrBidi(false, item) {
		return false
	}
	if strings.HasPrefix(item, "/") || strings.HasPrefix(item, "~") || strings.ContainsRune(item, '\\') {
		return false
	}
	if strings.Contains(item, "://") {
		u, err := url.Parse(item)
		if err != nil || u.User != nil || u.Host == "" || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
			return false
		}
		return true
	}
	for _, seg := range strings.Split(item, "/") {
		if seg == ".." {
			return false
		}
	}
	if prefix, rest, ok := strings.Cut(item, ":"); ok {
		normalized := strings.ToLower(strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.IsControl(r) {
				return -1
			}
			return r
		}, prefix))
		if dangerousRefSchemes[normalized] || strings.TrimSpace(rest) == "" {
			return false
		}
		if allowedRefPrefixes[normalized] {
			return !strings.Contains(rest, "..")
		}
		return ValidArtifactPath(prefix)
	}
	return true
}
