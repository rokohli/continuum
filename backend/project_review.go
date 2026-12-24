package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var projectDefaultCalendar = regexp.MustCompile(`(?i)\bdefault (?:selected )?calendar\b`)
var projectAvailableSlot = regexp.MustCompile(`(?i)\bnext available (?:business[- ]hours? )?(?:time|slot)\b`)
var projectDeclinedSlot = regexp.MustCompile(`(?i)\b(?:not|never|avoid|instead of|rather than|without)(?: (?:use|using|choose|choosing|pick|picking))?(?: at)? (?:the )?next available\b`)
var projectCalendarField = regexp.MustCompile(`(?i)\b(start|end|time zone)[: \t]+(\S+)`)
var projectCalendarDate = regexp.MustCompile(`(?i)\b(?:tomorrow|today|tonight|(?:this|next) (?:monday|tuesday|wednesday|thursday|friday|saturday|sunday|morning|afternoon|evening)|(?:january|february|march|april|may|june|july|august|september|october|november|december) \d{1,2}|\d{4}-\d{2}-\d{2}|\d{1,2}:\d{2}(?:\s*[ap]m)?|\d{1,2}\s*[ap]m)\b`)
var projectSlotDuration = regexp.MustCompile(`(?i)\b(?:schedule|reserve|block|book)\b[^.!?]*?\b([0-9]{1,4})[- ]+(minute|hour)s?\b`)
var reviewLimitationHeading = regexp.MustCompile(`(?i)\b(?:limitations?|unmeasured|unverified|not verified)\b`)
var reviewNamedExperiment = regexp.MustCompile(`(?i)\b(?:current|latest) ([^.,;!?]{3,100}?) experiment\b`)

func projectCalendarTiming(goal, clarification, defaultZone string, p *action) error {
	input := goal
	if clarification != "" {
		input = clarification
	}
	fields := map[string]string{}
	for _, match := range projectCalendarField.FindAllStringSubmatch(input, -1) {
		name := strings.ToLower(match[1])
		value := strings.TrimRight(match[2], ".,;")
		if name != "time zone" && !projectCalendarDate.MatchString(value) {
			continue
		}
		if _, exists := fields[name]; exists {
			return errors.New("Provide one Calendar start, end, and time zone")
		}
		fields[name] = value
	}
	if clarification != "" || fields["start"] != "" || fields["end"] != "" {
		p.Start, p.End, p.Timezone = fields["start"], fields["end"], fields["time zone"]
		if p.Timezone == "" {
			p.Timezone = defaultZone
		}
		if !calendarTimesUsable(*p) {
			return errors.New("Provide a future Calendar start and end in RFC3339 with offsets matching the time zone")
		}
		return nil
	}
	if projectAvailableSlot.MatchString(goal) && !projectDeclinedSlot.MatchString(goal) {
		p.Start, p.End, p.Timezone = "", "", ""
	} else if projectCalendarDate.MatchString(goal) && !calendarTimesUsable(*p) {
		return errors.New("I couldn’t confirm the requested Calendar time. Provide the start, end, and time zone, or ask for the next available slot")
	}
	return nil
}

func projectReviewDuration(goal string) (time.Duration, error) {
	match := projectSlotDuration.FindStringSubmatch(goal)
	if match == nil {
		return 30 * time.Minute, nil
	}
	amount, _ := strconv.Atoi(match[1])
	duration := time.Duration(amount) * time.Minute
	if strings.EqualFold(match[2], "hour") {
		duration *= 60
	}
	if duration <= 0 || duration > 8*time.Hour {
		return 0, errors.New("Choose a work session between one minute and eight hours")
	}
	return duration, nil
}

type reviewSource struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Hash         string `json:"-"`
	DecisionHash string `json:"-"`
}

type reviewEntry struct {
	ID       string      `json:"id"`
	Title    string      `json:"title"`
	Kind     string      `json:"kind"`
	State    string      `json:"state,omitempty"`
	Heading  string      `json:"heading,omitempty"`
	Passage  string      `json:"passage,omitempty"`
	SourceID string      `json:"-"`
	Task     *reviewTask `json:"-"`
}

type reviewDocument struct {
	Body    string
	Entries []reviewEntry
	Used    map[string]bool
	Tasks   map[string]string
}

type reviewRecord struct {
	reviewSource
	Kind, State, Body string
	ContentHash       string `json:"hash"`
	Superseded        []string
	SupersededHash    string `json:"decision_hash"`
}

type reviewTask struct{ ID, Title, Status, Hash string }

// Both preparation and execution require the task to belong to this project.
const projectReviewTaskScope = `t.owner=e.owner AND t.origin NOT IN('demo','gmail','calendar')
 AND t.status NOT IN('dismissed','historical_candidate','suggested')
 AND ((lower(t.project)=lower(e.identifier) AND (t.origin='manual' OR EXISTS(
 SELECT 1 FROM task_events ev WHERE (ev.owner,ev.task)=(t.owner,t.id) AND ev.reason='Task title edited by owner')))
 OR EXISTS(SELECT 1 FROM task_evidence te
 JOIN source_entities x ON (x.owner,x.source)=(te.owner,te.source)
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 JOIN entities linked_project ON (linked_project.owner,linked_project.id)=(x.owner,x.entity)
 WHERE (te.owner,te.task)=(t.owner,t.id) AND NOT s.suppressed AND linked_project.kind IN('project','repository')
 AND s.kind IN('local_file','issue','pull','agent_handoff','agent_decision','ai_conversation','ai_summary','user_note')
 AND (s.kind NOT IN('ai_conversation','ai_summary') OR coalesce(s.metadata->>'Role','') NOT IN('structure','system','tool','developer'))
 AND ` + activeRelationship + `
 AND (x.entity=e.id OR (lower(t.project)=lower(e.identifier) AND NOT EXISTS (SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(s.owner,s.id,e.id) AND excluded.relationship='excluded')))))`

const projectReviewTaskHash = `encode(sha256(convert_to(jsonb_build_array(t.title,t.status,t.updated_at AT TIME ZONE 'UTC')::text,'UTF8')),'hex')`

const projectReviewSupersessions = `SELECT coalesce(jsonb_agg(DISTINCT m.statement ORDER BY m.statement),'[]') AS statements
 FROM memories m JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE (m.owner,m.source,m.fact_project)=(s.owner,s.id,e.identifier) AND d.resolution='superseded'`

const currentAuthoredNote = `SELECT m.statement FROM memories m WHERE s.kind='user_note'
 AND (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL AND m.provenance='user'
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=m.owner AND ms.source=m.source AND ms.fact_key IN('',m.fact_key))
 ORDER BY m.created_at DESC,m.id LIMIT 1`

// Preserve existing evidence seals when the effective note body still matches the source.
const projectReviewDecisionHash = `encode(sha256(convert_to(CASE
 WHEN note.statement IS NOT NULL AND note.statement<>s.body
 THEN jsonb_build_array(decisions.statements,note.statement)::text
 ELSE decisions.statements::text END,'UTF8')),'hex')`

func (s *reviewRecord) omitSuperseded() {
	if len(s.Superseded) == 0 {
		return
	}
	superseded := func(line string) bool {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-* "))
		return slices.Contains(s.Superseded, line) || slices.Contains(s.Superseded, truncate(line, 1000))
	}
	s.Body = strings.Join(slices.DeleteFunc(strings.Split(s.Body, "\n"), superseded), "\n")
	if superseded(s.Title) {
		s.Title = "Project evidence"
	}
}

type checklistFile struct{ id, title, url, path string }

func checklistChoices(project string, files []checklistFile) string {
	var message strings.Builder
	message.WriteString("Which checklist should I update for " + project + "? Reply with the number or path.")
	for i, file := range files {
		fmt.Fprintf(&message, "\n%d. %s", i+1, file.path)
	}
	return message.String()
}

var checklistReply = regexp.MustCompile(`^(\d+)\s*(?:[.):-]\s*)?(.*)$`)

func chooseChecklist(files []checklistFile, choice string) (checklistFile, bool) {
	choice = strings.TrimRight(strings.TrimSpace(choice), ".!?")
	if choice == "" {
		if len(files) == 1 {
			return files[0], true
		}
		return checklistFile{}, false
	}
	if match := checklistReply.FindStringSubmatch(choice); match != nil {
		n, _ := strconv.Atoi(match[1])
		rest := strings.TrimSpace(match[2])
		if n >= 1 && n <= len(files) && (rest == "" || rest == files[n-1].path || strings.HasSuffix(files[n-1].path, "/"+rest)) {
			return files[n-1], true
		}
		if rest != "" {
			choice = rest
		}
	}
	var exact, suffix []checklistFile
	for _, file := range files {
		if file.path == choice {
			exact = append(exact, file)
		} else if strings.HasSuffix(file.path, "/"+choice) {
			suffix = append(suffix, file)
		}
	}
	if len(exact) == 1 {
		return exact[0], true
	}
	if len(exact) == 0 && len(suffix) == 1 {
		return suffix[0], true
	}
	return checklistFile{}, false
}

func focusReviewEvidence(goal string, tasks []reviewTask, sources []reviewRecord) ([]reviewTask, []reviewRecord) {
	focus := reviewNamedExperiment.FindStringSubmatch(goal)
	if focus == nil {
		return tasks, sources
	}
	terms := evidenceTerms(focus[1], nil)
	if len(terms) == 0 {
		return tasks, sources
	}
	minimum := min(2, len(terms))
	matches := func(text string) bool {
		count := 0
		for _, term := range terms {
			if includesTerms(text, []string{term}) {
				count++
			}
		}
		return count >= minimum
	}
	sources = slices.DeleteFunc(sources, func(s reviewRecord) bool { return !matches(s.Title + " " + s.Body) })
	if slices.ContainsFunc(sources, func(s reviewRecord) bool { return s.Kind == "local_file" }) {
		// For a named current experiment, use matching documents over archived pull-request descriptions.
		sources = slices.DeleteFunc(sources, func(s reviewRecord) bool { return s.Kind == "pull" && s.State == "closed" })
	}
	return slices.DeleteFunc(tasks, func(t reviewTask) bool { return !matches(t.Title) }), sources
}

func reviewEntries(tasks []reviewTask, sources []reviewRecord) []reviewEntry {
	entries := make([]reviewEntry, 0, 32)
	appendEntry := func(entry reviewEntry) {
		entry.ID = fmt.Sprintf("E%d", len(entries)+1)
		entries = append(entries, entry)
	}
	for _, task := range tasks[:min(len(tasks), 10)] {
		appendEntry(reviewEntry{Title: task.Title, Kind: "Tracked task", State: task.Status, Task: &task})
	}
	for _, s := range sources {
		if len(entries) >= 32 {
			break
		}
		label := strings.ReplaceAll(s.Kind, "_", " ")
		switch s.Kind {
		case "agent_handoff":
			if s.State == "verified" {
				label += " (verified)"
			} else {
				label += " (reported)"
			}
		case "agent_decision":
			if s.State == "approved" {
				label += " (approved)"
			} else {
				label += " (proposed)"
			}
		case "ai_conversation", "ai_summary":
			label += " (reported)"
		}
		if (s.Kind == "issue" || s.Kind == "pull") && (s.State == "open" || s.State == "closed") {
			appendEntry(reviewEntry{Title: s.Title, Kind: "GitHub " + label, State: s.State, SourceID: s.ID})
		}
		heading, added := "", 0
		for _, block := range strings.Split(strings.ReplaceAll(s.Body, "\r\n", "\n"), "\n\n") {
			if len(entries) >= 32 || added == 4 {
				break
			}
			block = strings.TrimSpace(block)
			if strings.HasPrefix(block, "#") && !strings.Contains(block, "\n") {
				heading = strings.TrimSpace(strings.TrimLeft(block, "#"))
				continue
			}
			// Keep whole passages together so qualifiers cannot be detached from a selected claim.
			if len(block) < 24 || len(block) > 1200 || !strings.ContainsAny(block[len(block)-1:], ".!?") ||
				importProject.MatchString(block) || strings.Contains(block, "```") || strings.Contains(block, "~~~") || strings.HasPrefix(block, "|") {
				continue
			}
			appendEntry(reviewEntry{Title: s.Title, Kind: label, Heading: truncate(heading, 160), Passage: block, SourceID: s.ID})
			added++
		}
	}
	return entries
}

const reviewStart = "<!-- continuum:project-review -->"
const reviewEnd = "<!-- /continuum:project-review -->"

func renderProjectReview(doc *reviewDocument, ids []string) (string, error) {
	if len(ids) == 0 || len(ids) > 8 {
		return "", errors.New("The planner did not select enough cited project evidence")
	}
	byID := map[string]reviewEntry{}
	for _, entry := range doc.Entries {
		byID[entry.ID] = entry
	}
	var items, excerpts []string
	used := make(map[string]bool)
	tasks := make(map[string]string)
	plain := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]")
	selected := make([]reviewEntry, 0, len(ids))
	for _, id := range ids {
		entry, ok := byID[id]
		if !ok {
			return "", errors.New("The planner selected unknown or duplicate project evidence")
		}
		delete(byID, id)
		if entry.SourceID != "" {
			used[entry.SourceID] = true
		}
		if entry.Task != nil {
			tasks[entry.Task.ID] = entry.Task.Hash
		}
		selected = append(selected, entry)
	}
	for _, entry := range doc.Entries {
		if _, unselected := byID[entry.ID]; unselected && used[entry.SourceID] && reviewLimitationHeading.MatchString(entry.Heading) {
			selected = append(selected, entry)
		}
	}
	for _, entry := range selected {
		title := plain.Replace(strings.Join(strings.Fields(entry.Title), " "))
		if entry.Passage != "" {
			if entry.Heading != "" {
				title += " / " + plain.Replace(entry.Heading)
			}
			excerpts = append(excerpts, "- **"+title+"** ("+entry.Kind+")\n  > "+strings.ReplaceAll(plain.Replace(entry.Passage), "\n", "\n  > "))
		} else if entry.Kind != "Tracked task" && entry.State == "closed" {
			excerpts = append(excerpts, "- **"+title+"** ("+entry.Kind+" · closed)")
		} else {
			check := " "
			if entry.Kind == "Tracked task" && entry.State == "completed" {
				check = "x"
			}
			items = append(items, "- ["+check+"] "+title+" ("+entry.Kind+" · "+strings.ReplaceAll(entry.State, "_", " ")+")")
		}
	}
	section := reviewStart + "\n## Project review\n"
	if len(items) > 0 {
		section += "\n### Tracked work\n\n" + strings.Join(items, "\n") + "\n"
	}
	if len(excerpts) > 0 {
		section += "\n### Source excerpts\n\n" + strings.Join(excerpts, "\n\n") + "\n"
	}
	section += reviewEnd
	before, after, found := strings.Cut(doc.Body, reviewStart)
	if !found && !strings.Contains(doc.Body, reviewEnd) {
		doc.Used, doc.Tasks = used, tasks
		return doc.Body + "\n\n" + section + "\n", nil
	}
	_, suffix, ends := strings.Cut(after, reviewEnd)
	if !ends || strings.Count(doc.Body, reviewStart) != 1 || strings.Count(doc.Body, reviewEnd) != 1 {
		return "", errors.New("The checklist has an incomplete project review section")
	}
	doc.Used, doc.Tasks = used, tasks
	return before + section + suffix, nil
}

func (a *app) prepareProjectReview(w http.ResponseWriter, r *http.Request, req workflowInput, evidence *workflowContext) bool {
	ctx, owner := r.Context(), uid(r)
	name := strings.TrimSpace(req.Project)
	query := req.Goal
	if name != "" {
		query = name
	}
	var scope searchContext
	var err error
	if uuidRE.MatchString(name) {
		scope, err = a.resolveSearchContext(ctx, owner, "", strings.ToLower(name), "")
	} else {
		scope, err = a.resolveSearchContext(ctx, owner, query, "", "")
	}
	if err != nil {
		internal(w, err)
		return false
	}
	if name == "" && (strings.Contains(strings.ToLower(query), "my project") || strings.Contains(strings.ToLower(query), "this project")) && len(scope.Projects) == 0 && len(scope.catalog) == 1 {
		for _, project := range scope.catalog {
			scope.Projects = append(scope.Projects, project)
		}
	}
	if scope.Ambiguous || len(scope.Projects) != 1 || scope.Projects[0].Name == "" {
		fail(w, 422, "Which project should I review? Reply with its name.")
		return false
	}
	project := scope.Projects[0]
	rows, err := a.db.Query(ctx, `SELECT DISTINCT ON (s.metadata->>'FilePath') s.id,s.title,s.url,s.metadata->>'FilePath'
 FROM source_entities x JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE x.owner=$1 AND x.entity=$2 AND NOT s.suppressed AND `+activeRelationship+`
 AND s.kind='local_file' AND s.metadata->>'FilePath' ~* '(^|/)checklist\.(md|txt)$'
 ORDER BY s.metadata->>'FilePath',s.id LIMIT 8`, owner, project.ID)
	if err != nil {
		internal(w, err)
		return false
	}
	checklists, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (checklistFile, error) {
		var item checklistFile
		err := row.Scan(&item.id, &item.title, &item.url, &item.path)
		return item, err
	})
	if err != nil {
		internal(w, err)
		return false
	}
	checklists = slices.DeleteFunc(checklists, func(file checklistFile) bool {
		if !validActionPath(file.path, false) {
			return true
		}
		snapshot, err := inspectActionFile(file.path)
		return err == nil && snapshot.version == ""
	})
	if len(checklists) == 0 {
		fail(w, 409, "Link one indexed checklist.md or checklist.txt to "+project.Name+" in Memory, then try again.")
		return false
	}
	file, ok := chooseChecklist(checklists, req.Checklist)
	// Home resolves numbered replies against the choices it showed and sends the exact path.
	if !ok || req.Checklist != "" && req.Checklist != file.path {
		if home, ok := w.(*homeCapture); ok {
			home.checklistProject = project.Name
			for _, file := range checklists {
				home.checklistPaths = append(home.checklistPaths, file.path)
			}
		}
		fail(w, 422, checklistChoices(project.Name, checklists))
		return false
	}
	c, err := a.workflowConnection(ctx, owner, "files")
	if err != nil || !validActionPath(file.path, false) || !fileReadable(c, file.path) || !fileWritable(c, file.path, true) {
		fail(w, 409, "Authorize file editing for the project checklist before planning")
		return false
	}
	snapshot, err := inspectActionFile(file.path)
	if err != nil || snapshot.version == "" {
		fail(w, 409, "The project checklist could not be read safely")
		return false
	}
	var taskJSON, sourceJSON json.RawMessage
	err = a.db.QueryRow(ctx, `SELECT
 (SELECT coalesce(jsonb_agg(to_jsonb(t)),'[]') FROM (
 SELECT t.id,t.title,t.status,`+projectReviewTaskHash+` AS hash FROM tasks t
 WHERE `+projectReviewTaskScope+`
 ORDER BY (status='completed'),priority,due_at NULLS LAST,updated_at DESC,id LIMIT 10)t),
 (SELECT coalesce(jsonb_agg(to_jsonb(s)),'[]') FROM (
 SELECT s.id,s.kind,s.title,CASE WHEN length(text.body)>1500 THEN regexp_replace(left(text.body,1500),E'[^\\n]*$','') ELSE text.body END AS body,
 s.state,s.content_hash AS hash,decisions.statements AS superseded,`+projectReviewDecisionHash+` AS decision_hash
 FROM (SELECT s.owner,s.id,s.kind,s.title,s.body,s.metadata->>'State' AS state,s.content_hash FROM sources s
 WHERE s.owner=e.owner AND NOT s.suppressed AND s.kind IN('local_file','ai_conversation','ai_summary','issue','pull','agent_handoff','agent_decision','user_note')
 AND coalesce(s.metadata->>'Role','') NOT IN('structure','system','tool','developer')
 AND EXISTS(SELECT 1 FROM source_entities x WHERE (x.owner,x.source)=(s.owner,s.id) AND x.entity=e.id AND `+activeRelationship+`)
 AND s.metadata->>'FilePath' IS DISTINCT FROM $3
 ORDER BY row_number() OVER (PARTITION BY CASE WHEN s.kind IN('ai_conversation','ai_summary') THEN 'discussion' ELSE s.kind END
 ORDER BY s.occurred_at DESC,s.id),s.occurred_at DESC,s.id LIMIT 10)s
 LEFT JOIN LATERAL (`+currentAuthoredNote+`) note ON true
 CROSS JOIN LATERAL (SELECT coalesce(note.statement,s.body) AS body) text
 CROSS JOIN LATERAL (`+projectReviewSupersessions+`) decisions)s)
 FROM entities e WHERE e.owner=$1 AND e.id=$2`, owner, project.ID, file.path).Scan(&taskJSON, &sourceJSON)
	if err != nil {
		internal(w, err)
		return false
	}
	var sources []reviewRecord
	var tasks []reviewTask
	if err = json.Unmarshal(sourceJSON, &sources); err == nil {
		err = json.Unmarshal(taskJSON, &tasks)
	}
	if err != nil {
		internal(w, err)
		return false
	}
	for i := range sources {
		sources[i].omitSuperseded()
	}
	tasks, sources = focusReviewEvidence(req.Goal, tasks, sources)
	entries := reviewEntries(tasks, sources)
	if len(entries) == 0 {
		fail(w, 409, "I couldn’t find enough linked project evidence to update the checklist")
		return false
	}
	for _, s := range sources {
		s.reviewSource.Hash = s.ContentHash
		s.reviewSource.DecisionHash = s.SupersededHash
		evidence.projectSources = append(evidence.projectSources, s.reviewSource)
	}
	evidence.projectReview = &reviewDocument{Body: snapshot.body, Entries: entries}
	evidence.checklistVersion = snapshot.version
	evidence.task.Project = project.Name
	evidence.projectID = project.ID
	evidence.evidence = source{ID: file.id, Title: file.title, URL: file.url, Meta: metadata{FilePath: file.path}}
	evidence.reason = "Prepared from the current checklist and linked project evidence. Review the changes before approval."
	return true
}
