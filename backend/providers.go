package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"continuum/internal/actions"
)

const (
	gmailBase    = "https://gmail.googleapis.com/gmail/v1/users/me"
	calendarBase = "https://www.googleapis.com/calendar/v3"
	ghBase       = "https://api.github.com"
)

type syncBatch = actions.SyncBatch
type sourceOption = actions.SourceOption
type gmailHeader = actions.GmailHeader
type gmailPart = actions.GmailPart
type gmailMessage = actions.GmailMessage
type calendarEvent = actions.CalendarEvent
type gitUser = actions.GitUser
type gitIssue = actions.GitIssue
type gitComment = actions.GitComment
type gitCommit = actions.GitCommit

type connector interface {
	sync(context.Context, connection, string) (syncBatch, error)
	options(context.Context, connection, string) ([]sourceOption, error)
}

type connectorAdapter struct {
	inner actions.Connector
}

func (c connectorAdapter) sync(ctx context.Context, conn connection, tok string) (syncBatch, error) {
	b, err := c.inner.Sync(ctx, conn, tok)
	return b, wrapProviderError(err)
}

func (c connectorAdapter) options(ctx context.Context, conn connection, tok string) ([]sourceOption, error) {
	opts, err := c.inner.Options(ctx, conn, tok)
	return opts, wrapProviderError(err)
}

type gmailConnector struct{ a *app }
type githubConnector struct{ a *app }
type calendarConnector struct{ a *app }

func (g gmailConnector) sync(ctx context.Context, conn connection, tok string) (syncBatch, error) {
	return g.a.connector("gmail").sync(ctx, conn, tok)
}
func (g gmailConnector) options(ctx context.Context, conn connection, tok string) ([]sourceOption, error) {
	return g.a.connector("gmail").options(ctx, conn, tok)
}
func (g githubConnector) sync(ctx context.Context, conn connection, tok string) (syncBatch, error) {
	return g.a.connector("github").sync(ctx, conn, tok)
}
func (g githubConnector) options(ctx context.Context, conn connection, tok string) ([]sourceOption, error) {
	return g.a.connector("github").options(ctx, conn, tok)
}
func (c calendarConnector) sync(ctx context.Context, conn connection, tok string) (syncBatch, error) {
	return c.a.connector("calendar").sync(ctx, conn, tok)
}
func (c calendarConnector) options(ctx context.Context, conn connection, tok string) ([]sourceOption, error) {
	return c.a.connector("calendar").options(ctx, conn, tok)
}

func (a *app) connector(provider string) connector {
	if c := a.actions().Connector(provider); c != nil {
		return connectorAdapter{inner: c}
	}
	return nil
}

func (a *app) connectionOptions(w http.ResponseWriter, r *http.Request) {
	a.actions().ConnectionOptionsHTTP(w, r, uid(r), sqlID(r))
}

func mimeBody(p gmailPart) (string, []string) { return actions.MimeBody(p) }
func normalizeMail(m gmailMessage, c connection) (source, error) {
	return actions.NormalizeMail(m, c)
}
func normalizeCalendarEvent(calendar string, e calendarEvent) source {
	return actions.NormalizeCalendarEvent(calendar, e)
}
func normalizeGitHubIssue(repo, account string, item gitIssue) source {
	return actions.NormalizeGitHubIssue(repo, account, item)
}
func normalizeGitHubComment(repo, collectionPath, label string, comment gitComment) source {
	return actions.NormalizeGitHubComment(repo, collectionPath, label, comment)
}

type upstreamError struct {
	status  int
	retryAt time.Time
	reason  string
}

func (e upstreamError) Error() string {
	message := fmt.Sprintf("provider returned HTTP %d", e.status)
	if e.reason != "" {
		message += " (" + e.reason + ")"
	}
	return message
}

func wrapProviderError(err error) error {
	var ue actions.UpstreamError
	if errors.As(err, &ue) {
		return upstreamError{status: ue.Status, retryAt: ue.RetryAt, reason: ue.Reason}
	}
	return err
}

func isHTTP(err error, status int) bool {
	var e upstreamError
	return actions.IsHTTP(err, status) || (errors.As(err, &e) && e.status == status)
}

func rateLimited(err error) bool {
	var e upstreamError
	return actions.RateLimited(err) || (errors.As(err, &e) && !e.retryAt.IsZero())
}
