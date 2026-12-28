package home

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"
	"continuum/internal/memory"
	"continuum/internal/tools"

	"github.com/jackc/pgx/v5"
)

var (
	// CalendarQuestionRE matches deterministic calendar schedule questions.
	CalendarQuestionRE = regexp.MustCompile(`(?i)^(?:(?:do i have|is there) anything (?:on my calendar|scheduled)|(?:show(?: me)? )?what(?:'s| is) (?:on my calendar|scheduled)|what do i have (?:on my calendar|scheduled)|(?:show(?: me)? )?my (?:calendar|schedule)) (?:for )?(today|tomorrow|this week|this coming week|the coming week|next week|(?:the )?next (?:seven|7) days)$`)
	// ProjectWorkQuestionRE matches deterministic project work resumption questions.
	ProjectWorkQuestionRE = regexp.MustCompile(`(?i)^(?:i (?:need|want) to work on|(?:help me )?(?:resume|pick up) work on|what should i work on (?:for|in)|(?:can we |could you )?start(?: work on)?) (.{1,240})$`)
	// NextProjectItemRE matches "next open item/task/issue" sub-clauses.
	NextProjectItemRE = regexp.MustCompile(`(?i)^(?:the )?next (?:open )?(?:item|task|issue) (?:for|on|in) (.{1,220})$`)
	// ProjectRecapQuestionRE matches deterministic project workflow/coding recap questions.
	ProjectRecapQuestionRE = regexp.MustCompile(`(?i)^(?:what (?:did you (?:do|finish|complete)|have you (?:done|finished|completed))|(?:show (?:me )?)?(?:the )?execution history) (?:for|on|in) (.{1,240})$`)
)

func toChecklistPrepOrigin(started time.Time, replay *tools.WorkflowHomeReplay) tools.WorkflowPreparation {
	return tools.WorkflowPreparation{Started: started, HomeReplay: replay}
}

// AssistantPrompt normalizes punctuation, whitespace, and trailing sentence punctuation for shortcut matching.
func AssistantPrompt(question string) string {
	return strings.Join(strings.Fields(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(question), "’", "'"), ".!?")), " ")
}

// AssistantContext answers deterministic schedule, recap, and project work shortcuts when matched.
func (s *Service) AssistantContext(ctx context.Context, owner, question, zone string, now time.Time) (AssistantReply, bool, error) {
	prompt := AssistantPrompt(question)
	if match := CalendarQuestionRE.FindStringSubmatch(prompt); match != nil {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			loc = time.UTC
		}
		from, to := AgendaWindow(now.In(loc), strings.ToLower(match[1]))
		reply, err := s.CalendarAgenda(ctx, owner, from, to)
		return reply, true, err
	}
	if match := ProjectRecapQuestionRE.FindStringSubmatch(prompt); match != nil {
		reply, err := s.ProjectRecap(ctx, owner, match[1])
		return reply, true, err
	}
	if match := ProjectWorkQuestionRE.FindStringSubmatch(prompt); match != nil {
		name, next := match[1], false
		if item := NextProjectItemRE.FindStringSubmatch(name); item != nil {
			name, next = item[1], true
		}
		reply, err := s.ProjectWork(ctx, owner, name, next)
		return reply, true, err
	}
	if repo := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(prompt), "https://github.com/"), ".git"); core.ValidRepo(repo) {
		reply, err := s.ProjectWork(ctx, owner, repo, true)
		return reply, true, err
	}
	return AssistantReply{}, false, nil
}

// ProjectRecap retrieves verified workflow steps and recent coding-agent handoffs for a project.
func (s *Service) ProjectRecap(ctx context.Context, owner, name string) (AssistantReply, error) {
	trimmed := strings.TrimSpace(name)
	var scope memory.SearchContext
	var err error
	if core.UUIDRE.MatchString(trimmed) {
		scope, err = s.deps.Memory.ResolveSearchContext(ctx, owner, "", strings.ToLower(trimmed), "")
	} else {
		scope, err = s.deps.Memory.ResolveSearchContext(ctx, owner, name, "", "")
	}
	if err != nil {
		return AssistantReply{}, err
	}
	if scope.Ambiguous || len(scope.Projects) != 1 || scope.Projects[0].Name == "" {
		return AssistantReply{Answer: "Which project should I recap? Use its project name or repository."}, nil
	}
	project := scope.Projects[0]
	reply := AssistantReply{Answer: "I didn’t find a verified workflow for " + project.Name + ".", Context: &scope}
	rows, err := s.deps.DB.Query(ctx, `WITH latest AS (
 SELECT w.id,w.owner,s.state FROM workflows w JOIN workflow_status s USING(owner,id)
 JOIN entities e ON e.owner=w.owner AND e.id=$2
 WHERE w.owner=$1 AND lower(w.evidence->>'project') IN (lower(e.name),lower(e.identifier))
 AND EXISTS(SELECT 1 FROM runs r WHERE (r.owner,r.workflow)=(w.owner,w.id) AND r.state='verified')
 ORDER BY w.approved_at DESC NULLS LAST,w.created_at DESC LIMIT 1)
 SELECT w.id::text,w.state,r.tool,coalesce(r.payload->>'title',r.payload->>'subject',r.outcome->>'path',''),
 coalesce(r.payload->>'start',''),coalesce(r.payload->>'end',''),coalesce(r.payload->>'timezone',''),
 coalesce(r.outcome->>'verification',''),coalesce(r.outcome->>'url','')
 FROM latest w JOIN runs r ON (r.owner,r.workflow)=(w.owner,w.id) AND r.state='verified' ORDER BY r.workflow_step`, owner, project.ID)
	if err != nil {
		return AssistantReply{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item Item
		var state, tool, title, start, end, zone string
		if err := rows.Scan(&reply.Workflow, &state, &tool, &title, &start, &end, &zone, &item.Detail, &item.URL); err != nil {
			return AssistantReply{}, err
		}
		reply.Answer = "Here’s what I verified in the latest workflow for " + project.Name + "."
		if state != "completed" {
			reply.Answer += " This workflow still has unverified steps."
		}
		item.Title = title
		if title == "" {
			item.Title = tools.Registry[tool].Description
		}
		if tool == "file.edit" && title != "" {
			item.Title = "Updated " + title
		}
		if tool == "calendar.create" {
			from, startErr := time.Parse(time.RFC3339, start)
			to, endErr := time.Parse(time.RFC3339, end)
			loc, zoneErr := time.LoadLocation(zone)
			if startErr == nil && endErr == nil && zoneErr == nil {
				item.Detail = from.In(loc).Format("Mon, Jan 2, 3:04 PM MST") + " – " + to.In(loc).Format("Mon, Jan 2, 3:04 PM MST")
			}
		}
		reply.Items = append(reply.Items, item)
	}
	if err = rows.Err(); err != nil {
		return AssistantReply{}, err
	}
	hasWorkflow := len(reply.Items) > 0
	agentRows, err := s.deps.DB.Query(ctx, `SELECT s.id::text,s.kind,s.title,c.provider,coalesce(s.metadata->>'State',''),
 coalesce(s.metadata#>>'{Handoff,summary}','')
 FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id) AND x.relationship IN('agent_reported','confirmed')
 WHERE s.owner=$1 AND x.entity=$2 AND NOT s.suppressed AND s.kind IN('agent_handoff','agent_decision')
 AND coalesce(s.metadata->>'State','')<>'rejected'
 AND NOT EXISTS(SELECT 1 FROM source_entities ex WHERE (ex.owner,ex.source,ex.entity)=(x.owner,x.source,x.entity) AND ex.relationship='excluded')
 ORDER BY s.occurred_at DESC,s.id LIMIT 5`, owner, project.ID)
	if err != nil {
		return AssistantReply{}, err
	}
	defer agentRows.Close()
	var agentItems []Item
	for agentRows.Next() {
		var id, kind, title, provider, state, summary string
		if err := agentRows.Scan(&id, &kind, &title, &provider, &state, &summary); err != nil {
			return AssistantReply{}, err
		}
		label := "Agent handoff"
		if kind == "agent_decision" {
			label = "Agent decision"
		}
		if provider != "" {
			label = provider + " " + strings.ToLower(label)
		}
		detail := label + " (" + strings.ReplaceAll(state, "_", "-") + ")"
		if summary != "" {
			detail += ": " + core.Truncate(summary, 180)
		}
		agentItems = append(agentItems, Item{
			Title:  title,
			Detail: detail,
			URL:    "/?view=memory&source=" + id,
		})
	}
	if err = agentRows.Err(); err != nil {
		return AssistantReply{}, err
	}
	if len(agentItems) > 0 {
		reply.Items = append(reply.Items, agentItems...)
		if !hasWorkflow {
			reply.Answer = "I didn’t find a verified workflow for " + project.Name + ", but here is recent coding-agent activity."
		}
	}
	return reply, nil
}

// AgendaWindow computes the start and end bounds for a relative calendar period.
func AgendaWindow(now time.Time, period string) (time.Time, time.Time) {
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

// CalendarAgenda queries selected Google Calendars for events within [from, to).
func (s *Service) CalendarAgenda(ctx context.Context, owner string, from, to time.Time) (AssistantReply, error) {
	var reply AssistantReply
	c, err := s.deps.WorkflowConnection(ctx, owner, "calendar")
	if errors.Is(err, pgx.ErrNoRows) || err == nil && c.Status != "connected" {
		reply.Answer, reply.Connect = "Connect Google Calendar in Settings so I can check your schedule.", true
		return reply, nil
	}
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	token, err := s.deps.AccessToken(ctx, c)
	if err != nil || token == "" {
		reply.Answer, reply.Connect = "I couldn’t access Google Calendar. Check the connection in Settings and try again.", true
		return reply, nil
	}
	rows, err := s.deps.DB.Query(ctx, `SELECT remote_id FROM sources WHERE owner=$1 AND connection=$2 AND kind='event' AND suppressed`, owner, c.ID)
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
		Item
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
			if err := s.deps.ProviderRequest(ctx, token, "GET", calendarBase+"/calendars/"+url.PathEscape(calendar)+"/events?"+query.Encode(), nil, &result); err != nil {
				incomplete = true
				break
			}
			for _, event := range result.Items {
				if event.Status == "cancelled" || suppressed[calendar+":"+event.ID] || suppressed[calendar+":"+event.RecurringEventID] {
					continue
				}
				if memory.SourceExcluded(event.Summary, strings.TrimSpace(event.Description+"\n"+event.Location), c.Config.Exclude) {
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
				title := core.Truncate(strings.TrimSpace(event.Summary), 500)
				if title == "" {
					title = "Calendar event"
				}
				entries = append(entries, entry{Item{Title: title, Detail: detail, URL: event.HTMLLink}, at})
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
		reply.Items = append(reply.Items, event.Item)
	}
	if len(entries) > 20 {
		reply.Warning = fmt.Sprintf("Showing the first 20 of %d events returned.", len(entries))
	}
	if incomplete {
		reply.Warning = strings.TrimSpace(reply.Warning + " Some calendar results were unavailable or incomplete. Check Google Calendar for your full schedule.")
	}
	return reply, nil
}

// ProjectWork looks up tracked tasks or open GitHub issues for a project.
func (s *Service) ProjectWork(ctx context.Context, owner, name string, next bool) (AssistantReply, error) {
	return s.FindWork(ctx, owner, name, "", next)
}

// FindWork searches active tracked tasks by project and/or query, optionally selecting the next unblocked work item.
func (s *Service) FindWork(ctx context.Context, owner, name, query string, next bool) (AssistantReply, error) {
	name = strings.TrimSpace(name)
	query = strings.TrimSpace(query)
	type trackedWork struct {
		item                          Item
		status, kind, origin, project string
		blocked                       bool
	}
	scanWork := func(rows pgx.Rows) ([]trackedWork, error) {
		defer rows.Close()
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (trackedWork, error) {
			var work trackedWork
			err := row.Scan(&work.item.Task, &work.item.Title, &work.status, &work.kind, &work.origin, &work.project, &work.blocked)
			work.item.Detail = strings.ReplaceAll(work.status, "_", " ")
			if work.blocked && work.status != "blocked" {
				work.item.Detail += " · unresolved dependency"
			}
			return work, err
		})
	}
	selectWork := func(items []trackedWork, repoName string) (*Work, Item, bool) {
		for _, item := range items {
			if item.blocked || (item.status != "open" && item.status != "in_progress") || item.origin == "demo" || next && item.origin == "github" {
				continue
			}
			work := Work{Title: item.item.Title, Task: item.item.Task}
			project := repoName
			if project == "" {
				project = item.project
			}
			switch item.kind {
			case "coding", "triage", "review":
				if !core.ValidRepo(project) {
					continue
				}
				work.Repository, work.Intent = project, item.kind
			case "general":
				if item.status == "in_progress" {
					continue
				}
			default:
				continue
			}
			return &work, item.item, true
		}
		return nil, Item{}, false
	}
	if name == "" {
		rows, err := s.deps.DB.Query(ctx, `SELECT t.id,t.title,t.status,t.kind,t.origin,coalesce(t.project,''),
 EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed') AS has_blocker
 FROM tasks t WHERE t.owner=$1
 AND (
  (NOT $3 AND (t.status IN ('in_progress','open','awaiting_review','blocked','waiting','suggested') OR ($4 AND t.status IN ('completed','dismissed'))))
  OR ($3 AND t.origin NOT IN ('demo','github')
   AND ((t.kind='general' AND t.status='open')
    OR (t.kind IN ('coding','triage','review') AND t.status IN ('in_progress','open') AND position('/' in coalesce(t.project,''))>0))
   AND NOT EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency) WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed'))
 )
 AND NOT `+core.UnqualifiedMailSuggestion+`
 AND ($2='' OR strpos(lower(t.title),lower($2))>0 OR strpos(lower(t.description),lower($2))>0 OR (length(t.title)>=4 AND strpos(lower($2),lower(t.title))>0))
 ORDER BY CASE t.status WHEN 'in_progress' THEN 0 WHEN 'open' THEN 1 WHEN 'awaiting_review' THEN 2 WHEN 'suggested' THEN 3 WHEN 'blocked' THEN 4 WHEN 'waiting' THEN 5 ELSE 6 END,
 t.priority,t.due_at NULLS LAST,t.updated_at DESC,t.id LIMIT CASE WHEN $3 THEN NULL::int ELSE 6 END`, owner, query, next, query != "" && !next)
		if err != nil {
			return AssistantReply{}, err
		}
		items, err := scanWork(rows)
		if err != nil {
			return AssistantReply{}, err
		}
		reply := AssistantReply{}
		if next {
			if work, chosen, ok := selectWork(items, ""); ok {
				reply.Answer = "Here’s the next tracked item."
				reply.Items = []Item{chosen}
				reply.Work = work
				return reply, nil
			}
			reply.Answer = "There is no open unblocked task ready to work on."
			return reply, nil
		}
		if len(items) == 0 {
			reply.Answer = "There are no active tracked tasks matching that request."
			return reply, nil
		}
		reply.Answer = "Here are the matching tracked tasks."
		for _, item := range items[:min(6, len(items))] {
			reply.Items = append(reply.Items, item.item)
		}
		return reply, nil
	}
	selected, question := "", name
	if trimmed := strings.TrimSpace(name); core.UUIDRE.MatchString(trimmed) {
		selected, question = strings.ToLower(trimmed), ""
	}
	scope, err := s.deps.Memory.ResolveSearchContext(ctx, owner, question, selected, "")
	if err != nil {
		return AssistantReply{}, err
	}
	if selected != "" && (len(scope.Projects) != 1 || scope.Projects[0].Name == "") {
		return AssistantReply{Answer: "I couldn’t find tracked work for that project."}, nil
	}
	reply := AssistantReply{Context: &scope}
	guess := ""
	if len(scope.Projects) == 0 {
		for _, project := range scope.Catalog() {
			org, _, _ := strings.Cut(project.Name, "/")
			first, _, shortened := strings.Cut(org, "-")
			if core.ValidRepo(project.Name) && (strings.EqualFold(name, org) || shortened && strings.EqualFold(name, first)) {
				scope.Projects = append(scope.Projects, project)
			}
		}
		if len(scope.Projects) > 0 {
			var literalProject bool
			if err := s.deps.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE owner=$1 AND lower(project)=lower($2))`, owner, name).Scan(&literalProject); err != nil {
				return reply, err
			}
			if literalProject {
				scope.Projects = nil
			} else {
				scope.Ambiguous, scope.Method = true, "repository_suggestion"
				slices.SortFunc(scope.Projects, func(a, b memory.SearchEntity) int { return strings.Compare(a.Name, b.Name) })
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
	var labels []string
	if selected == "" {
		labels = []string{strings.ToLower(name)}
	}
	if len(scope.Projects) == 1 {
		project := scope.Projects[0]
		name = project.Name
		if guess != "" || len(labels) == 0 {
			labels = []string{strings.ToLower(name)}
		} else {
			labels = append(labels, strings.ToLower(name))
		}
		if selected != "" {
			var ident string
			if err := s.deps.DB.QueryRow(ctx, `SELECT lower(identifier) FROM entities WHERE owner=$1 AND id=$2::uuid`, owner, project.ID).Scan(&ident); err == nil && ident != "" && !slices.Contains(labels, ident) {
				labels = append(labels, ident)
			}
		}
	}
	rows, err := s.deps.DB.Query(ctx, `SELECT t.id,t.title,t.status,t.kind,t.origin,coalesce(t.project,''),
 EXISTS(SELECT 1 FROM task_dependencies d JOIN tasks dep ON (dep.owner,dep.id)=(d.owner,d.dependency)
 WHERE (d.owner,d.task)=(t.owner,t.id) AND dep.status<>'completed') AS has_blocker
 FROM tasks t WHERE t.owner=$1 AND (t.status IN ('in_progress','open','awaiting_review','blocked','waiting','suggested') OR ($4<>'' AND NOT $5 AND t.status IN ('completed','dismissed')))
 AND NOT `+core.UnqualifiedMailSuggestion+`
 AND ($4='' OR strpos(lower(t.title),lower($4))>0 OR strpos(lower(t.description),lower($4))>0)
 AND (lower(t.project)=ANY($2::text[]) OR EXISTS(
 SELECT 1 FROM task_evidence te JOIN sources s ON (s.owner,s.id)=(te.owner,te.source)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id)
 WHERE (te.owner,te.task)=(t.owner,t.id) AND NOT s.suppressed AND `+core.ActiveRelationship+` AND x.entity::text=ANY($3::text[])))
 ORDER BY (t.origin IN ('github','demo') AND $5),has_blocker,
 CASE t.status WHEN 'in_progress' THEN 0 WHEN 'open' THEN 1 WHEN 'awaiting_review' THEN 2 WHEN 'suggested' THEN 3 WHEN 'blocked' THEN 4 WHEN 'waiting' THEN 5 ELSE 6 END,
 t.priority,t.due_at NULLS LAST,t.updated_at DESC,t.id LIMIT 3`, owner, labels, scope.IDs(), query, next)
	if err != nil {
		return reply, err
	}
	items, err := scanWork(rows)
	if err != nil {
		return reply, err
	}
	if len(items) == 0 && len(scope.Projects) == 0 && !next && query == "" {
		var knownProject bool
		if err := s.deps.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE owner=$1 AND lower(project)=lower($2))`, owner, name).Scan(&knownProject); err != nil {
			return reply, err
		}
		if !knownProject {
			if fallback, fbErr := s.FindWork(ctx, owner, "", name, false); fbErr == nil && len(fallback.Items) > 0 {
				return fallback, nil
			}
		}
	}
	if !scope.Ambiguous {
		if work, chosen, ok := selectWork(items, name); ok {
			reply.Work = work
			if next {
				reply.Answer, reply.Items = "Here’s the next tracked item for "+name+".", []Item{chosen}
				return reply, nil
			}
		}
	}
	if next && core.ValidRepo(name) {
		return s.NextGitHubIssue(ctx, owner, strings.ToLower(name), guess, reply)
	}
	if len(items) > 0 {
		reply.Answer = guess + "Here’s the work tracked for " + name + ". Open an item to review what’s next."
		for _, item := range items {
			reply.Items = append(reply.Items, item.item)
		}
		return reply, nil
	}
	if len(scope.Projects) == 1 {
		rows, err := s.deps.DB.Query(ctx, `SELECT s.id,s.title,s.url,s.kind,c.provider,s.occurred_at FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 JOIN source_entities x ON (x.owner,x.source)=(s.owner,s.id)
 WHERE s.owner=$1 AND NOT s.suppressed AND x.entity=$2 AND `+core.ActiveRelationship+`
 AND (s.kind NOT IN ('ai_conversation','ai_summary') OR coalesce(s.metadata->>'Role','') NOT IN ('structure','system','tool','developer'))
 ORDER BY CASE WHEN c.provider='github' AND s.metadata->>'State'='open' THEN 0 ELSE 1 END, s.occurred_at DESC,s.id LIMIT 3`, owner, scope.Projects[0].ID)
		if err != nil {
			return reply, err
		}
		reply.Citations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (memory.SearchResult, error) {
			var source memory.SearchResult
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

// NextGitHubIssue selects the top candidate open GitHub issue for a repository.
func (s *Service) NextGitHubIssue(ctx context.Context, owner, repo, guess string, reply AssistantReply) (AssistantReply, error) {
	c, err := s.deps.WorkflowConnection(ctx, owner, "github")
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !core.ContainsFold(c.Config.Selected, repo) {
		reply.Answer = guess + "Select " + repo + " under GitHub in Connections so I can check its open issues."
		reply.GitHub = true
		return reply, nil
	}
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	token, err := s.deps.AccessToken(ctx, c)
	if err != nil || token == "" {
		reply.Answer = "I couldn’t access GitHub. Check the connection in Settings and try again."
		reply.GitHub = true
		return reply, nil
	}
	rows, err := s.deps.DB.Query(ctx, `SELECT remote_id FROM sources WHERE owner=$1 AND connection=$2
 AND kind='issue' AND suppressed AND lower(metadata->>'Repository')=$3`, owner, c.ID, repo)
	if err != nil {
		return reply, err
	}
	hidden, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return reply, err
	}
	var candidate gitIssue
	q := url.Values{"state": {"open"}, "per_page": {"50"}, "sort": {"updated"}, "direction": {"desc"}}
	for page := 1; page <= 2; page++ {
		q.Set("page", strconv.Itoa(page))
		var issues []gitIssue
		if err = s.deps.ProviderRequest(ctx, token, "GET", ghBase+"/repos/"+repo+"/issues?"+q.Encode(), nil, &issues); err != nil {
			reply.Answer = "I couldn’t verify the open issues for " + repo + ". Check GitHub access in Connections."
			reply.GitHub = true
			return reply, nil
		}
		assigned := false
		for _, issue := range issues {
			if issue.Number <= 0 || issue.State != "open" || issue.PullRequest != nil || strings.TrimSpace(issue.Title) == "" ||
				core.ContainsFold(hidden, repo+"#"+strconv.Itoa(issue.Number)) || memory.SourceExcluded(issue.Title, issue.Body, c.Config.Exclude) {
				continue
			}
			if slices.ContainsFunc(issue.Assignees, func(user gitUser) bool { return strings.EqualFold(user.Login, c.Account) }) {
				candidate, assigned = issue, true
				break
			}
			if len(issue.Assignees) == 0 && candidate.Number == 0 {
				candidate = issue
			}
		}
		if assigned || len(issues) < 50 {
			break
		}
	}
	if candidate.Number == 0 {
		reply.Answer = guess + "I didn’t find an open issue assigned to you or unassigned among the GitHub issues I checked for " + repo + "."
		return reply, nil
	}
	link := "https://github.com/" + repo + "/issues/" + strconv.Itoa(candidate.Number)
	title := "#" + strconv.Itoa(candidate.Number) + " " + core.Truncate(candidate.Title, 240)
	reply.Answer = guess + "Here’s an open issue from GitHub for " + repo + "."
	reply.Items = []Item{{Title: title, Detail: "Open issue", URL: link}}
	if !reply.Context.Ambiguous {
		reply.Work = &Work{Title: title, Repository: repo, Intent: "coding", URL: link}
	}
	return reply, nil
}
