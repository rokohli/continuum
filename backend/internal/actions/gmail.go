package actions

import (
	"context"
	"encoding/base64"
	"errors"
	"mime"
	"net/url"
	"strings"

	"continuum/internal/core"
	"continuum/internal/memory"
	"continuum/internal/tools"
)

// MailKey returns the synthetic RFC-2822 Message-ID used to bind Gmail drafts and sent mail to run IDs.
func MailKey(id string) string { return "<" + id + "@continuum.local>" }

// GmailWire builds the base64url-encoded RFC-2822 payload for Gmail drafts and sends.
func GmailWire(p tools.Action, id string) string {
	body := base64.StdEncoding.EncodeToString([]byte(p.Body))
	lines := []string{}
	for len(body) > 76 {
		lines = append(lines, body[:76])
		body = body[76:]
	}
	lines = append(lines, body)
	msg := "To: " + p.To + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", p.Subject) + "\r\nMessage-ID: " + MailKey(id) + "\r\n"
	if p.ReplyTo != "" {
		msg += "In-Reply-To: " + p.ReplyTo + "\r\nReferences: " + p.ReplyTo + "\r\n"
	}
	return base64.RawURLEncoding.EncodeToString([]byte(msg + "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" + strings.Join(lines, "\r\n") + "\r\n"))
}

// VerifyGmailDraft verifies by read-back that a Gmail draft matches the approved run payload.
func (s *Service) VerifyGmailDraft(ctx context.Context, account, tok string, r tools.RunRecord) (Effect, error) {
	type draft struct {
		ID      string
		Message GmailMessage
	}
	ref := r.Ref
	if ref == "" {
		var matches struct {
			Drafts        []draft
			NextPageToken string
		}
		q := url.Values{"q": {"rfc822msgid:" + strings.Trim(MailKey(r.ID), "<>")}, "maxResults": {"2"}}
		err := s.ProviderRequest(ctx, tok, "GET", GmailBase+"/drafts?"+q.Encode(), nil, &matches)
		if err != nil {
			return Effect{}, err
		}
		if len(matches.Drafts) != 1 || matches.NextPageToken != "" || matches.Drafts[0].ID == "" {
			return Effect{}, errors.New("No unique Gmail draft receipt yet")
		}
		ref = matches.Drafts[0].ID
	}
	var saved draft
	err := s.ProviderRequest(ctx, tok, "GET", GmailBase+"/drafts/"+url.PathEscape(ref)+"?format=full", nil, &saved)
	if err != nil {
		return Effect{}, err
	}
	headers := map[string]string{}
	for _, h := range saved.Message.Payload.Headers {
		headers[strings.ToLower(h.Name)] = h.Value
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(headers["subject"])
	body, attachments := MimeBody(saved.Message.Payload)
	normalized := func(val string) string {
		return strings.TrimSpace(strings.ReplaceAll(val, "\r\n", "\n"))
	}
	// Gmail may rewrite Message-ID. A create receipt identifies the draft directly.
	if saved.ID != ref || !core.ContainsFold(saved.Message.LabelIds, "DRAFT") ||
		(r.Ref == "" && headers["message-id"] != MailKey(r.ID)) || subject != r.Payload.Subject ||
		!strings.EqualFold(headers["to"], r.Payload.To) || headers["cc"] != "" || headers["bcc"] != "" ||
		normalized(body) != normalized(r.Payload.Body) || len(attachments) != 0 ||
		r.Payload.Thread != "" && saved.Message.ThreadId != r.Payload.Thread {
		return Effect{}, errors.New("Gmail draft does not match the approved action")
	}
	return Effect{Ref: ref, Result: map[string]any{
		"verification": "Gmail confirmed the saved draft",
		"url":          "https://mail.google.com/mail/u/" + url.PathEscape(account) + "/#drafts",
	}}, nil
}

// VerifyGmailSent verifies by read-back that a sent message in Gmail Sent matches the approved run payload.
func (s *Service) VerifyGmailSent(ctx context.Context, account, tok string, r tools.RunRecord) (Effect, error) {
	ref := r.Ref
	if ref == "" {
		var results struct {
			Messages      []struct{ ID string }
			NextPageToken string
		}
		q := url.Values{"q": {"in:sent rfc822msgid:" + strings.Trim(MailKey(r.ID), "<>")}, "maxResults": {"2"}}
		if err := s.ProviderRequest(ctx, tok, "GET", GmailBase+"/messages?"+q.Encode(), nil, &results); err != nil {
			return Effect{}, err
		}
		if len(results.Messages) != 1 || results.Messages[0].ID == "" || results.NextPageToken != "" {
			return Effect{}, errors.New("No unique Gmail message receipt yet")
		}
		ref = results.Messages[0].ID
	}
	var m GmailMessage
	if err := s.ProviderRequest(ctx, tok, "GET", GmailBase+"/messages/"+url.PathEscape(ref)+"?format=full", nil, &m); err != nil {
		return Effect{}, err
	}
	if m.Id != ref || !core.ContainsFold(m.LabelIds, "SENT") || !MatchesSentMail(m, r) {
		return Effect{}, errors.New("Gmail Sent does not match the approved action")
	}
	var synced *memory.Source
	if normalized, normErr := NormalizeMail(m, core.Connection{Account: account}); normErr == nil && !normalized.Deleted {
		synced = &normalized
	}
	return Effect{Ref: ref, Result: map[string]any{
		"verification": "Gmail confirmed the approved message in Sent",
		"url":          "https://mail.google.com/mail/u/" + url.PathEscape(account) + "/#all/" + url.PathEscape(m.ThreadId),
	}, Synced: synced}, nil
}

// MatchesSentMail compares the fetched Gmail Sent MIME message strictly against the approved payload.
func MatchesSentMail(m GmailMessage, r tools.RunRecord) bool {
	p := r.Payload
	part := m.Payload
	if part.MimeType != "text/plain" || len(part.Parts) != 0 || part.Filename != "" || part.Body.AttachmentId != "" {
		return false
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(part.Body.Data, "="))
	if err != nil || strings.ReplaceAll(string(body), "\r\n", "\n") != strings.ReplaceAll(p.Body, "\r\n", "\n") {
		return false
	}
	headers := map[string]string{}
	for _, h := range part.Headers {
		key := strings.ToLower(h.Name)
		switch key {
		case "to", "cc", "bcc", "subject", "message-id", "in-reply-to", "references":
			if _, duplicate := headers[key]; duplicate {
				return false
			}
			headers[key] = h.Value
		}
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(headers["subject"])
	// A known create receipt identifies the message even if Gmail rewrote the Message-ID.
	return err == nil && subject == p.Subject && strings.EqualFold(headers["to"], p.To) &&
		headers["cc"] == "" && headers["bcc"] == "" && headers["in-reply-to"] == p.ReplyTo && headers["references"] == p.ReplyTo &&
		(r.Ref != "" || headers["message-id"] == MailKey(r.ID)) && (p.Thread == "" || m.ThreadId == p.Thread)
}
