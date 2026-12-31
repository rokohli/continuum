package tools

import (
	"encoding/json"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"continuum/internal/core"
)

var (
	IssueNumberRE = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	MessageIDRE   = regexp.MustCompile(`^<[a-zA-Z0-9._%+=/-]+@[a-zA-Z0-9.-]+>$`)
	SHARE         = regexp.MustCompile(`^[0-9a-f]{40}$`)
	SHA256RE      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// SafeMailbox validates a single RFC 5322 mailbox without display name or control chars.
func SafeMailbox(addr string) bool {
	parsed, err := mail.ParseAddress(addr)
	return err == nil && len(addr) <= 254 && parsed.Address == addr && !strings.ContainsAny(addr, "\r\n\x00")
}

// CalendarTimesUsable reports whether p specifies a valid future start/end/timezone tuple.
func CalendarTimesUsable(p Action) bool {
	start, err := time.Parse(time.RFC3339, p.Start)
	if err != nil || !start.After(time.Now()) {
		return false
	}
	end, err := time.Parse(time.RFC3339, p.End)
	if err != nil || !end.After(start) || end.Sub(start) > 24*time.Hour {
		return false
	}
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil || loc == time.Local {
		return false
	}
	_, startOffset := start.Zone()
	_, expectedStart := start.In(loc).Zone()
	_, endOffset := end.Zone()
	_, expectedEnd := end.In(loc).Zone()
	return startOffset == expectedStart && endOffset == expectedEnd
}

// ValidateCalendarFields checks calendar start/end/timezone/attendee constraints.
func ValidateCalendarFields(p Action, requireFutureStart bool) bool {
	start, e1 := time.Parse(time.RFC3339, p.Start)
	end, e2 := time.Parse(time.RFC3339, p.End)
	loc, e3 := time.LoadLocation(p.Timezone)
	if e1 != nil || e2 != nil || e3 != nil || loc == time.Local || !end.After(start) || end.Sub(start) > 24*time.Hour ||
		(requireFutureStart && !start.After(time.Now())) || (!requireFutureStart && !end.After(time.Now())) ||
		p.Title == "" || len(p.Attendees) > 20 || len(p.Calendar) > 240 || core.HasControlOrBidi(false, p.Title, p.Calendar) {
		return false
	}
	_, startOffset := start.Zone()
	_, expectedStart := start.In(loc).Zone()
	_, endOffset := end.Zone()
	_, expectedEnd := end.In(loc).Zone()
	if startOffset != expectedStart || endOffset != expectedEnd {
		return false
	}
	for _, email := range p.Attendees {
		if !SafeMailbox(email) {
			return false
		}
	}
	return true
}

// ValidateAction validates the sealed payload fields for tool.
func ValidateAction(tool string, p Action) bool {
	if len(p.Body) > 16000 || len(p.Title) > 240 || len(p.Subject) > 240 ||
		core.HasControlOrBidi(false, p.Title, p.Subject, p.To, p.Repository, p.Calendar, p.EventID, p.Thread) ||
		core.HasControlOrBidi(true, p.Body, p.Prompt) {
		return false
	}
	for _, af := range p.ArtifactFiles {
		if !core.ValidArtifactPath(af) {
			return false
		}
	}
	switch tool {
	case "task.update":
		return core.ValidTaskStatus(p.Status) && p.Status != "suggested" && len(strings.TrimSpace(p.Body)) > 0
	case "email.draft", "email.send":
		return SafeMailbox(p.To) && strings.TrimSpace(p.Subject) != "" && strings.TrimSpace(p.Body) != "" && (p.ReplyTo == "" || MessageIDRE.MatchString(p.ReplyTo)) && len(p.Thread) <= 100
	case "github.issue":
		return core.ValidRepo(p.Repository) && p.Title != "" && p.Body != ""
	case "github.issue.update":
		return core.ValidRepo(p.Repository) && IssueNumberRE.MatchString(p.Number) &&
			(p.Status == "" || p.Status == "open" || p.Status == "closed") &&
			(p.Status != "" || strings.TrimSpace(p.Title) != "" || strings.TrimSpace(p.Body) != "")
	case "github.comment":
		return core.ValidRepo(p.Repository) && IssueNumberRE.MatchString(p.Number) && p.Body != ""
	case "calendar.create":
		return ValidateCalendarFields(p, true)
	case "calendar.update":
		return len(p.Calendar) > 0 && len(p.EventID) > 0 && len(p.EventID) <= 240 &&
			!strings.ContainsAny(p.EventID, "/?# \t\r\n\x00") && ValidateCalendarFields(p, false)
	case "calendar.delete":
		return strings.TrimSpace(p.Title) != "" && len(p.Calendar) > 0 && len(p.Calendar) <= 240 && len(p.EventID) > 0 && len(p.EventID) <= 240 && !strings.ContainsAny(p.EventID, "/?# \t\r\n\x00")
	case "coding.run":
		return core.ValidRepo(p.Repository) && (core.IsCodingProvider(p.Agent) || p.Agent == "auto") && (p.Intent == "coding" || p.Intent == "review" || p.Intent == "triage") && len(p.Prompt) > 0 && len(p.Prompt) <= 12000 && (p.Base == "" || SHARE.MatchString(p.Base)) && (p.SourceRunID == "" || core.UUIDRE.MatchString(p.SourceRunID)) && (p.ArtifactDigest == "" || SHA256RE.MatchString(p.ArtifactDigest)) && p.ArtifactBytes >= 0 && p.ArtifactBytes < 500000 && p.Minutes > 0 && p.Minutes <= 30
	case "coding.apply":
		return core.ValidRepo(p.Repository) && core.UUIDRE.MatchString(p.SourceRunID) && (p.Base == "" || SHARE.MatchString(p.Base)) && (p.ArtifactDigest == "" || SHA256RE.MatchString(p.ArtifactDigest)) && p.ArtifactBytes >= 0 && p.ArtifactBytes < 500000 && p.Minutes > 0 && p.Minutes <= 30
	case "browser.inspect":
		return strings.TrimSpace(p.URL) != "" && len(p.URL) <= 2048 &&
			!core.HasControlOrBidi(false, p.URL, p.HostID, p.ProfileID) && !core.ContainsUnsafeURI(p.URL) &&
			core.UUIDRE.MatchString(p.HostID) && len(p.ProfileID) <= 64
	case "browser.submit":
		if strings.TrimSpace(p.URL) == "" || len(p.URL) > 2048 ||
			core.HasControlOrBidi(false, p.URL, p.HostID, p.ProfileID, p.ObservationRunID, p.DOMHash, p.TargetSelector, p.ActionHash) ||
			core.ContainsUnsafeURI(p.URL) ||
			!core.UUIDRE.MatchString(p.HostID) || len(p.ProfileID) > 64 ||
			!core.UUIDRE.MatchString(p.ObservationRunID) || !SHA256RE.MatchString(p.DOMHash) ||
			strings.TrimSpace(p.TargetSelector) == "" || len(p.TargetSelector) > 240 ||
			!SHA256RE.MatchString(p.ActionHash) || len(p.FormValues) > 20 {
			return false
		}
		for k, v := range p.FormValues {
			if strings.TrimSpace(k) == "" || len(k) > 120 || len(v) > 2000 ||
				core.HasControlOrBidi(true, k, v) || core.ContainsUnsafeURI(v) {
				return false
			}
		}
		return true
	case "settings.update":
		s := p.Settings
		if s == nil || (s.Timezone == "" && s.WeekdayHours == nil && !s.ResetWeekdayHours && s.SyncMinutes == 0 && s.RetentionDays == 0 && s.CodingMinutes == 0 && s.CodingProvider == "") {
			return false
		}
		if s.ResetWeekdayHours && s.WeekdayHours != nil {
			return false
		}
		if s.Timezone != "" {
			loc, err := time.LoadLocation(s.Timezone)
			if err != nil || loc == time.Local || s.Timezone == "Local" {
				return false
			}
		}
		if s.WeekdayHours != nil {
			if _, _, ok := s.WeekdayHours.Clocks(); !ok {
				return false
			}
		}
		if s.SyncMinutes != 0 && (s.SyncMinutes < 5 || s.SyncMinutes > 1440) {
			return false
		}
		if s.RetentionDays != 0 && (s.RetentionDays < 7 || s.RetentionDays > 3650) {
			return false
		}
		if s.CodingMinutes != 0 && (s.CodingMinutes < 1 || s.CodingMinutes > 30) {
			return false
		}
		if s.CodingProvider != "" && !(core.IsCodingProvider(s.CodingProvider) || s.CodingProvider == "auto") {
			return false
		}
		return true
	}
	return false
}

// ActionHash computes the canonical SHA-256 hash of an Action payload while rejecting unknown fields in raw.
func ActionHash(raw []byte, p Action) (string, error) {
	canonical, _ := json.Marshal(p)
	// Decode a second time to reject fields outside the approved action contract.
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(new(Action)); err != nil {
		return "", err
	}
	return core.Digest(canonical), nil
}
