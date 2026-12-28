package main

import (
	"context"
	"io"
	"net/http"
	"time"

	"continuum/internal/actions"
	"continuum/internal/core"
	"continuum/internal/execengine"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

type settingsAction = tools.SettingsAction
type action = tools.Action
type runRecord = tools.RunRecord
type runInput = tools.RunInput
type runPreviewResult = tools.RunPreviewResult
type planRunResult = tools.PlanRunResult
type runDetailView = tools.RunDetailView
type calendarMatch = actions.CalendarMatch
type calendarBusyInterval = actions.CalendarBusyInterval

var toolRegistry = tools.Registry
var issueNumber = tools.IssueNumberRE
var messageID = tools.MessageIDRE
var shaRE = tools.SHARE
var sha256RE = tools.SHA256RE
var errBusy = core.ErrBusy

func isBidiControl(r rune) bool { return core.IsBidiControl(r) }
func isUnsafeControlRune(r rune, allowNewlineTab bool) bool {
	return core.IsUnsafeControlRune(r, allowNewlineTab)
}
func hasControlOrBidi(allowNewlineTab bool, values ...string) bool {
	return core.HasControlOrBidi(allowNewlineTab, values...)
}
func sanitizeUntrustedText(s string, allowNewlineTab bool) string {
	return core.SanitizeUntrustedText(s, allowNewlineTab)
}
func sanitizeDisplayURL(raw string) string { return core.SanitizeDisplayURL(raw) }
func containsUnsafeURI(text string) bool   { return core.ContainsUnsafeURI(text) }
func validArtifactPath(item string) bool   { return core.ValidArtifactPath(item) }
func validAgentRef(item string) bool       { return core.ValidAgentRef(item) }

func (a *app) auditSecurityFailure(ctx context.Context, owner, event string) {
	if a == nil {
		return
	}
	core.AuditSecurityFailure(ctx, a.db, owner, event)
}

func safeMailbox(addr string) bool              { return tools.SafeMailbox(addr) }
func calendarTimesUsable(p action) bool         { return tools.CalendarTimesUsable(p) }
func validateAction(tool string, p action) bool { return tools.ValidateAction(tool, p) }
func codingProvider(name string) bool           { return core.IsCodingProvider(name) }
func containsFold(values []string, v string) bool {
	return core.ContainsFold(values, v)
}
func selectedCalendar(c connection, calendar string) bool {
	return actions.SelectedCalendar(c, calendar)
}

func (a *app) planRun(w http.ResponseWriter, r *http.Request) {
	a.actions().PlanRunHTTP(w, r, uid(r))
}

func (a *app) PlanRun(ctx context.Context, owner string, req runInput) (planRunResult, *serviceError) {
	return a.actions().PlanRun(ctx, owner, req)
}

func (a *app) draft(ctx context.Context, owner, tool string, c connection, cfg settings, s source, t taskInput, p action, calendarDuration time.Duration) (action, error) {
	return a.actions().Draft(ctx, owner, tool, c, cfg, s, t, p, calendarDuration)
}

func (a *app) resolveCalendarEvent(ctx context.Context, c connection, cfg settings, p action, matchTitleWithID, matchWindow bool) (calendarMatch, error) {
	return a.actions().ResolveCalendarEvent(ctx, c, cfg, p, matchTitleWithID, matchWindow)
}

func (a *app) resolveCalendarDelete(ctx context.Context, c connection, cfg settings, p action) (action, error) {
	return a.actions().ResolveCalendarDelete(ctx, c, cfg, p)
}

func (a *app) resolveCalendarUpdate(ctx context.Context, c connection, cfg settings, p action, duration time.Duration) (action, error) {
	return a.actions().ResolveCalendarUpdate(ctx, c, cfg, p, duration)
}

func (a *app) resolveGitHubIssueUpdate(ctx context.Context, c connection, p action) (action, error) {
	return a.actions().ResolveGitHubIssueUpdate(ctx, c, p)
}

func (a *app) checkAvailability(ctx context.Context, c connection, p action) error {
	return a.actions().CheckAvailability(ctx, c, p)
}

func (a *app) checkAvailabilityExclude(ctx context.Context, c connection, p action, excludeRemote string) error {
	return a.actions().CheckAvailabilityExclude(ctx, c, p, excludeRemote)
}

func (a *app) calendarFreeBusyCalendars(ctx context.Context, c connection, p action, calendars []string) ([]calendarBusyInterval, error) {
	return a.actions().CalendarFreeBusyCalendars(ctx, c, p, calendars)
}

func (a *app) calendarFreeBusy(ctx context.Context, c connection, p action) ([]calendarBusyInterval, error) {
	return a.actions().CalendarFreeBusy(ctx, c, p)
}

func (a *app) nextProjectReviewSlot(ctx context.Context, c connection, p action, now time.Time, duration time.Duration, hours *weekdayHours) (action, error) {
	return a.actions().NextProjectReviewSlot(ctx, c, p, now, duration, hours)
}

func (a *app) nextWeekdayCalendarSlot(ctx context.Context, c connection, p action, now, deadline time.Time, duration time.Duration, hours *weekdayHours) (action, error) {
	return a.actions().NextWeekdayCalendarSlot(ctx, c, p, now, deadline, duration, hours)
}

func event(ctx context.Context, tx pgx.Tx, owner, id, stage string, data any) error {
	return core.RecordRunEvent(ctx, tx, owner, id, stage, data)
}

func (a *app) runs(w http.ResponseWriter, r *http.Request) {
	a.actions().RunsHTTP(w, r, uid(r))
}

func (a *app) runDetail(w http.ResponseWriter, r *http.Request) {
	a.actions().RunDetailHTTP(w, r, uid(r), sqlID(r))
}

func (a *app) GetRun(ctx context.Context, owner, id string) (runDetailView, *serviceError) {
	return a.actions().GetRun(ctx, owner, id)
}

func (a *app) decide(w http.ResponseWriter, r *http.Request) {
	a.actions().DecideHTTP(w, r, uid(r), sqlID(r), r.PathValue("decision"))
}

func codingRecoveryAllowed(owner string, payload action) bool {
	return codingSpool() != "" && codingOwner(owner) && allowedCodingRepo(payload.Repository)
}

func (a *app) providerRecoveryAllowed(ctx context.Context, tx pgx.Tx, owner, id, tool string) (bool, error) {
	return a.actions().ProviderRecoveryAllowed(ctx, tx, owner, id, tool)
}

func reserveRunRecovery(ctx context.Context, tx pgx.Tx, owner, id string) (bool, error) {
	return actions.ReserveRunRecovery(ctx, tx, owner, id)
}

func providerRunAllowed(tool string, c connection, p action) bool {
	return actions.ProviderRunAllowed(tool, c, p)
}

func gmailWire(p action, id string) string { return actions.GmailWire(p, id) }
func mailKey(id string) string           { return actions.MailKey(id) }
func marker(id string) string            { return actions.Marker(id) }
func calendarID(id string) string        { return actions.CalendarID(id) }
func calendarSnapshotHash(m calendarMatch) string { return actions.CalendarSnapshotHash(m) }
func issueSnapshotHash(issue gitIssue) string     { return actions.IssueSnapshotHash(issue) }
func isGitHubIssueTarget(issue gitIssue, number string) bool {
	return actions.IsGitHubIssueTarget(issue, number)
}

type effect struct {
	ref    string
	result map[string]any
	synced *source
}

func (e effect) toActions() actions.Effect {
	return actions.Effect{Ref: e.ref, Result: e.result, Synced: e.synced}
}

func fromActionsEffect(e actions.Effect) effect {
	return effect{ref: e.Ref, result: e.Result, synced: e.Synced}
}

func fromExecOutcome(o execengine.StepOutcome) effect {
	return effect{ref: o.Ref, result: o.Result, synced: o.Synced}
}

func (a *app) writeEffect(ctx context.Context, c connection, tok string, r runRecord) (effect, error) {
	eff, err := a.actions().WriteEffect(ctx, c, tok, r)
	return fromActionsEffect(eff), wrapProviderError(err)
}

func (a *app) reconcile(ctx context.Context, c connection, tok string, r runRecord) (effect, error) {
	eff, err := a.actions().Reconcile(ctx, c, tok, r)
	return fromActionsEffect(eff), wrapProviderError(err)
}

func readBounded(r io.Reader, n int64) ([]byte, error) { return core.ReadBounded(r, n) }
