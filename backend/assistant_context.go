package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type assistantItem struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	URL    string `json:"url,omitempty"`
	Task   string `json:"task,omitempty"`
}

type assistantReply struct {
	Answer    string          `json:"answer"`
	Status    string          `json:"status,omitempty"`
	Items     []assistantItem `json:"items,omitempty"`
	Citations []searchResult  `json:"citations,omitempty"`
	Context   *searchContext  `json:"context,omitempty"`
	Warning   string          `json:"warning,omitempty"`
	Connect   bool            `json:"connectCalendar,omitempty"`
}

// shortcut: route explicit schedule and work-resumption phrases; expand with reviewed examples.
var calendarQuestion = regexp.MustCompile(`(?i)^(?:do i have anything (?:on my calendar|scheduled)|(?:show me )?what(?:'s| is) (?:on my calendar|scheduled)|what do i have (?:on my calendar|scheduled)|(?:show me )?my (?:calendar|schedule)) (?:for )?(today|tomorrow|this week|this coming week|the coming week|next week|(?:the )?next (?:seven|7) days)$`)
var projectWorkQuestion = regexp.MustCompile(`(?i)^(?:i (?:need|want) to work on|(?:help me )?(?:resume|pick up) work on|what should i work on (?:for|in)) (.{1,160})$`)

func (a *app) assistantContext(ctx context.Context, owner, question, zone string, now time.Time) (assistantReply, bool, error) {
	prompt := strings.Join(strings.Fields(strings.TrimRight(strings.ReplaceAll(question, "’", "'"), ".!?")), " ")
	if match := calendarQuestion.FindStringSubmatch(prompt); match != nil {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			loc = time.UTC
		}
		from, to := agendaWindow(now.In(loc), strings.ToLower(match[1]))
		reply, err := a.calendarAgenda(ctx, owner, from, to)
		return reply, true, err
	}
	if match := projectWorkQuestion.FindStringSubmatch(prompt); match != nil {
		reply, err := a.projectWork(ctx, owner, match[1])
		return reply, true, err
	}
	return assistantReply{}, false, nil
}

func agendaWindow(now time.Time, period string) (time.Time, time.Time) {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch period {
	case "today":
		return day, day.AddDate(0, 0, 1)
	case "tomorrow":
		return day.AddDate(0, 0, 1), day.AddDate(0, 0, 2)
	case "this week", "this coming week", "the coming week", "next week":
		monday := day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		if period != "this week" {
			monday = monday.AddDate(0, 0, 7)
		}
		return monday, monday.AddDate(0, 0, 7)
	default:
		return day, day.AddDate(0, 0, 7)
	}
}

func (a *app) calendarAgenda(ctx context.Context, owner string, from, to time.Time) (assistantReply, error) {
	var reply assistantReply
	c, err := a.workflowConnection(ctx, owner, "calendar")
	if errors.Is(err, pgx.ErrNoRows) || err == nil && c.Status != "connected" {
		reply.Answer, reply.Connect = "Connect Google Calendar in Settings so I can check your schedule.", true
		return reply, nil
	}
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	token, err := a.access(ctx, c)
	if err != nil || token == "" {
		reply.Answer, reply.Connect = "I couldn’t access Google Calendar. Check the connection in Settings and try again.", true
		return reply, nil
	}
	rows, err := a.db.Query(ctx, `SELECT remote_id FROM sources WHERE owner=$1 AND connection=$2 AND kind='event' AND suppressed`, owner, c.ID)
	if err != nil {
		return reply, err
	}
	hidden, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return reply, err
	}
	suppressed := make(map[string]bool, len(hidden))
	for _, id := range hidden {
		suppressed[id] = true
	}
	calendars := c.Config.Selected
	if len(calendars) == 0 {
		calendars = []string{"primary"}
	}
	type entry struct {
		assistantItem
		at time.Time
	}
	var entries []entry
	incomplete := false
	fields := "nextPageToken,items(id,summary,status,htmlLink,recurringEventId,start,end)"
	if len(c.Config.Exclude) > 0 {
		fields = "nextPageToken,items(id,summary,status,htmlLink,recurringEventId,start,end,description,location)"
	}
	for _, calendar := range calendars {
		query := url.Values{
			"timeMin": {from.Format(time.RFC3339)}, "timeMax": {to.Format(time.RFC3339)},
			"timeZone": {from.Location().String()}, "singleEvents": {"true"}, "orderBy": {"startTime"},
			"maxResults": {"50"}, "fields": {fields},
		}
		for page := range 4 {
			var result struct {
				Items         []calendarEvent
				NextPageToken string
			}
			if err := a.providerRequest(ctx, token, "GET", calendarBase+"/calendars/"+url.PathEscape(calendar)+"/events?"+query.Encode(), nil, &result); err != nil {
				incomplete = true
				break
			}
			for _, event := range result.Items {
				if event.Status == "cancelled" || suppressed[calendar+":"+event.ID] || suppressed[calendar+":"+event.RecurringEventID] {
					continue
				}
				if sourceExcluded(event.Summary, strings.TrimSpace(event.Description+"\n"+event.Location), c.Config.Exclude) {
					continue
				}
				start, end := event.Start.DateTime, event.End.DateTime
				layout := time.RFC3339
				if event.Start.Date != "" {
					start, end, layout = event.Start.Date, event.End.Date, time.DateOnly
				}
				at, startErr := time.ParseInLocation(layout, start, from.Location())
				ends, endErr := time.ParseInLocation(layout, end, from.Location())
				if startErr != nil || endErr != nil || ends.Before(at) {
					incomplete = true
					continue
				}
				if !at.Before(to) || !ends.After(from) {
					continue
				}
				at, ends = at.In(from.Location()), ends.In(from.Location())
				detail := at.Format("Mon, Jan 2, 3:04 PM MST") + " – " + ends.Format("3:04 PM MST")
				if at.YearDay() != ends.YearDay() || at.Year() != ends.Year() {
					detail = at.Format("Mon, Jan 2, 3:04 PM MST") + " – " + ends.Format("Mon, Jan 2, 3:04 PM MST")
				}
				if layout == time.DateOnly {
					detail = at.Format("Mon, Jan 2") + " · All day"
					if last := ends.AddDate(0, 0, -1); last.After(at) {
						detail = at.Format("Mon, Jan 2") + " – " + last.Format("Mon, Jan 2") + " · All day"
					}
				}
				if event.Status == "tentative" {
					detail += " · Tentative"
				}
				title := truncate(strings.TrimSpace(event.Summary), 500)
				if title == "" {
					title = "Calendar event"
				}
				entries = append(entries, entry{assistantItem{Title: title, Detail: detail, URL: event.HTMLLink}, at})
			}
			if result.NextPageToken == "" {
				break
			}
			incomplete = incomplete || page == 3
			query.Set("pageToken", result.NextPageToken)
		}
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return a.at.Compare(b.at) })
	window := from.Format("Jan 2") + "–" + to.AddDate(0, 0, -1).Format("Jan 2, 2006")
	if to.Equal(from.AddDate(0, 0, 1)) {
		window = from.Format("Jan 2, 2006")
	}
	switch {
	case len(entries) > 0:
		reply.Answer = "Here’s what’s on your selected calendars for " + window + "."
	case incomplete:
		reply.Answer = "I couldn’t verify your schedule for " + window + "."
	default:
		reply.Answer = "I found no events on your selected calendars for " + window + "."
	}
	for _, event := range entries[:min(len(entries), 20)] {
		reply.Items = append(reply.Items, event.assistantItem)
	}
	if len(entries) > 20 {
		reply.Warning = fmt.Sprintf("Showing the first 20 of %d events returned.", len(entries))
	}
	if incomplete {
		reply.Warning = strings.TrimSpace(reply.Warning + " Some calendar results were unavailable or incomplete. Check Google Calendar for your full schedule.")
	}
	return reply, nil
}

func (a *app) projectWork(ctx context.Context, owner, name string) (assistantReply, error) {
	scope, err := a.resolveSearchContext(ctx, owner, name, "", "")
	if err != nil {
		return assistantReply{}, err
	}
	reply := assistantReply{Context: &scope}
	guess := ""
	if len(scope.Projects) == 0 {
		for _, project := range scope.catalog {
			org, _, _ := strings.Cut(project.Name, "/")
			first, _, shortened := strings.Cut(org, "-")
			if validRepo(project.Name) && (strings.EqualFold(name, org) || shortened && strings.EqualFold(name, first)) {
				scope.Projects = append(scope.Projects, project)
			}
		}
		if len(scope.Projects) > 0 {
			var literalProject bool
			if err := a.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE owner=$1 AND lower(project)=lower($2))`, owner, name).Scan(&literalProject); err != nil {
				return reply, err
			}
			if literalProject {
				scope.Projects = nil
			} else {
				scope.Ambiguous, scope.Method = true, "repository_suggestion"
				slices.SortFunc(scope.Projects, func(a, b searchEntity) int { return strings.Compare(a.Name, b.Name) })
				if len(scope.Projects) == 1 {
					guess = "Did you mean " + scope.Projects[0].Name + "? "
				}
			}
		}
	}
	if len(scope.Projects) > 1 {
		var names []string
		for _, project := range scope.Projects {
			names = append(names, project.Name)
		}
		reply.Answer = "Which project should I pull up? I found " + strings.Join(names, ", ") + "."
		return reply, nil
	}
	labels := []string{strings.ToLower(name)}
	if len(scope.Projects) == 1 {
		project := scope.Projects[0]
		name = project.Name
		if guess != "" {
			labels = []string{strings.ToLower(name)}
		} else {
			labels = append(labels, strings.ToLower(name))
		}
	}
	rows, err := a.db.Query(ctx, `SELECT t.id,t.title,t.status,
 EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed') AS has_blocker
 FROM tasks t WHERE t.owner=$1 AND t.status IN ('in_progress','open','awaiting_review','blocked','waiting','suggested')
 AND NOT `+unqualifiedMailSuggestion+`
 AND (lower(t.project)=ANY($2::text[]) OR EXISTS(
 SELECT 1 FROM task_evidence te JOIN sources s ON (s.owner,s.id)=(te.owner,te.source)
 JOIN source_entities se ON (se.owner,se.source)=(s.owner,s.id)
 WHERE (te.owner,te.task)=(t.owner,t.id) AND NOT s.suppressed AND se.relationship<>'excluded' AND se.entity::text=ANY($3::text[])))
 ORDER BY has_blocker,
 CASE t.status WHEN 'in_progress' THEN 0 WHEN 'open' THEN 1 WHEN 'awaiting_review' THEN 2 WHEN 'suggested' THEN 3 ELSE 4 END,
 t.priority,t.due_at NULLS LAST,t.updated_at DESC,t.id LIMIT 3`, owner, labels, scope.ids())
	if err != nil {
		return reply, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (assistantItem, error) {
		var item assistantItem
		var status string
		var blocked bool
		err := row.Scan(&item.Task, &item.Title, &status, &blocked)
		item.Detail = strings.ReplaceAll(status, "_", " ")
		if blocked && status != "blocked" {
			item.Detail += " · unresolved dependency"
		}
		return item, err
	})
	if err != nil {
		return reply, err
	}
	if len(items) > 0 {
		reply.Answer, reply.Items = guess+"Here’s the work tracked for "+name+". Open an item to review what’s next.", items
		return reply, nil
	}
	if len(scope.Projects) == 1 {
		rows, err := a.db.Query(ctx, `SELECT s.id,s.title,s.url,s.kind,c.provider,s.occurred_at FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities se ON (se.owner,se.source)=(s.owner,s.id)
 WHERE s.owner=$1 AND NOT s.suppressed AND se.entity=$2 AND se.relationship<>'excluded'
 AND (s.kind NOT IN ('ai_conversation','ai_summary') OR coalesce(s.metadata->>'Role','') NOT IN ('structure','system','tool','developer'))
 ORDER BY CASE WHEN c.provider='github' AND s.metadata->>'State'='open' THEN 0 ELSE 1 END, s.occurred_at DESC,s.id LIMIT 3`, owner, scope.Projects[0].ID)
		if err != nil {
			return reply, err
		}
		reply.Citations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (searchResult, error) {
			var source searchResult
			err := row.Scan(&source.ID, &source.Title, &source.URL, &source.Kind, &source.Provider, &source.At)
			return source, err
		})
		if err != nil {
			return reply, err
		}
	}
	reply.Answer = guess + "I couldn’t find tracked work for " + name + ". Which task, issue, or repository should we start with?"
	if len(reply.Citations) > 0 {
		reply.Answer = guess + "There are no active tasks tracked for " + name + ". Here are a few linked sources to pick up from. Which item should we start with?"
		reply.Status = "sources"
	}
	return reply, nil
}
