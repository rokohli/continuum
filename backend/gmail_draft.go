package main

import (
	"context"
	"errors"
	"mime"
	"net/url"
	"strings"
)

func (a *app) verifyGmailDraft(ctx context.Context, account, tok string, r runRecord) (effect, error) {
	type draft struct {
		ID      string
		Message gmailMessage
	}
	ref := r.Ref
	if ref == "" {
		var matches struct {
			Drafts        []draft
			NextPageToken string
		}
		q := url.Values{"q": {"rfc822msgid:" + strings.Trim(mailKey(r.ID), "<>")}, "maxResults": {"2"}}
		err := a.providerRequest(ctx, tok, "GET", gmailBase+"/drafts?"+q.Encode(), nil, &matches)
		if err != nil {
			return effect{}, err
		}
		if len(matches.Drafts) != 1 || matches.NextPageToken != "" || matches.Drafts[0].ID == "" {
			return effect{}, errors.New("No unique Gmail draft receipt yet")
		}
		ref = matches.Drafts[0].ID
	}
	var saved draft
	err := a.providerRequest(ctx, tok, "GET", gmailBase+"/drafts/"+url.PathEscape(ref)+"?format=full", nil, &saved)
	if err != nil {
		return effect{}, err
	}
	headers := map[string]string{}
	for _, h := range saved.Message.Payload.Headers {
		headers[strings.ToLower(h.Name)] = h.Value
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(headers["subject"])
	body, attachments := mimeBody(saved.Message.Payload)
	normalized := func(s string) string {
		return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	}
	// Gmail may rewrite Message-ID. A create receipt identifies the draft directly.
	if saved.ID != ref || !containsFold(saved.Message.LabelIds, "DRAFT") ||
		(r.Ref == "" && headers["message-id"] != mailKey(r.ID)) || subject != r.Payload.Subject ||
		!strings.EqualFold(headers["to"], r.Payload.To) || headers["cc"] != "" || headers["bcc"] != "" ||
		normalized(body) != normalized(r.Payload.Body) || len(attachments) != 0 ||
		r.Payload.Thread != "" && saved.Message.ThreadId != r.Payload.Thread {
		return effect{}, errors.New("Gmail draft does not match the approved action")
	}
	return effect{ref: ref, result: map[string]any{
		"verification": "Gmail confirmed the saved draft",
		"url":          "https://mail.google.com/mail/u/" + url.PathEscape(account) + "/#drafts",
	}}, nil
}
