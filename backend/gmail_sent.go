package main

import (
	"context"
	"encoding/base64"
	"errors"
	"mime"
	"net/url"
	"strings"
)

func (a *app) verifyGmailSent(ctx context.Context, account, tok string, r runRecord) (effect, error) {
	ref := r.Ref
	if ref == "" {
		var results struct {
			Messages      []struct{ ID string }
			NextPageToken string
		}
		q := url.Values{"q": {"in:sent rfc822msgid:" + strings.Trim(mailKey(r.ID), "<>")}, "maxResults": {"2"}}
		if err := a.providerRequest(ctx, tok, "GET", gmailBase+"/messages?"+q.Encode(), nil, &results); err != nil {
			return effect{}, err
		}
		if len(results.Messages) != 1 || results.Messages[0].ID == "" || results.NextPageToken != "" {
			return effect{}, errors.New("No unique Gmail message receipt yet")
		}
		ref = results.Messages[0].ID
	}
	var m gmailMessage
	if err := a.providerRequest(ctx, tok, "GET", gmailBase+"/messages/"+url.PathEscape(ref)+"?format=full", nil, &m); err != nil {
		return effect{}, err
	}
	if m.Id != ref || !containsFold(m.LabelIds, "SENT") || !matchesSentMail(m, r) {
		return effect{}, errors.New("Gmail Sent does not match the approved action")
	}
	var synced *source
	if normalized, normErr := normalizeMail(m, connection{Account: account}); normErr == nil && !normalized.Deleted {
		synced = &normalized
	}
	return effect{ref: ref, result: map[string]any{
		"verification": "Gmail confirmed the approved message in Sent",
		"url":          "https://mail.google.com/mail/u/" + url.PathEscape(account) + "/#all/" + url.PathEscape(m.ThreadId),
	}, synced: synced}, nil
}

func matchesSentMail(m gmailMessage, r runRecord) bool {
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
		(r.Ref != "" || headers["message-id"] == mailKey(r.ID)) && (p.Thread == "" || m.ThreadId == p.Thread)
}
