package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// ProjectDefaultCalendar matches natural-language references to the default calendar.
	ProjectDefaultCalendar = regexp.MustCompile(`(?i)\bdefault (?:selected )?calendar\b`)
	projectAvailableSlot   = regexp.MustCompile(`(?i)\bnext available (?:business[- ]hours? )?(?:time|slot)\b`)
	projectDeclinedSlot    = regexp.MustCompile(`(?i)\b(?:not|never|avoid|instead of|rather than|without)(?: (?:use|using|choose|choosing|pick|picking))?(?: at)? (?:the )?next available\b`)
	projectCalendarField   = regexp.MustCompile(`(?i)\b(start|end|time zone)[: \t]+(\S+)`)
	projectCalendarDate    = regexp.MustCompile(`(?i)\b(?:tomorrow|today|tonight|(?:this|next) (?:monday|tuesday|wednesday|thursday|friday|saturday|sunday|morning|afternoon|evening)|(?:january|february|march|april|may|june|july|august|september|october|november|december) \d{1,2}|\d{4}-\d{2}-\d{2}|\d{1,2}:\d{2}(?:\s*[ap]m)?|\d{1,2}\s*[ap]m)\b`)
	projectSlotDuration    = regexp.MustCompile(`(?i)\b(?:schedule|reserve|block|book)\b[^.!?]*?\b([0-9]{1,4})[- ]+(minute|hour)s?\b`)
	reviewLimitationHead   = regexp.MustCompile(`(?i)\b(?:limitations?|unmeasured|unverified|not verified)\b`)
	reviewNamedExperiment  = regexp.MustCompile(`(?i)\b(?:current|latest) ([^.,;!?]{3,100}?) experiment\b`)
)

// ProjectCalendarTiming parses explicit calendar start/end/timezone overrides or slot-selection cues from goal/clarification.
func ProjectCalendarTiming(goal, clarification, defaultZone string, p *tools.Action) error {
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
		if !tools.CalendarTimesUsable(*p) {
			return errors.New("Provide a future Calendar start and end in RFC3339 with offsets matching the time zone")
		}
		return nil
	}
	if projectAvailableSlot.MatchString(goal) && !projectDeclinedSlot.MatchString(goal) {
		p.Start, p.End, p.Timezone = "", "", ""
	} else if projectCalendarDate.MatchString(goal) && !tools.CalendarTimesUsable(*p) {
		return errors.New("I couldn’t confirm the requested Calendar time. Provide the start, end, and time zone, or ask for the next available slot")
	}
	return nil
}

// ProjectReviewDuration parses an explicit work session duration from goal, defaulting to 30 minutes.
func ProjectReviewDuration(goal string) (time.Duration, error) {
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

// ReviewRecord models a project review source record scanned from PostgreSQL.
type ReviewRecord struct {
	core.ReviewSource
	Kind, State, Body string
	ContentHash       string `json:"hash"`
	Superseded        []string
	SupersededHash    string `json:"decision_hash"`
}

// ChecklistFile identifies an indexed checklist document attached to a project.
type ChecklistFile struct{ ID, Title, URL, Path string }

// ChooseChecklistPath selects a matching checklist path from user reply text.
func ChooseChecklistPath(paths []string, message string) (string, bool) {
	files := make([]ChecklistFile, 0, len(paths))
	for _, p := range paths {
		files = append(files, ChecklistFile{Path: p})
	}
	chosen, ok := ChooseChecklist(files, message)
	return chosen.Path, ok
}

// ProjectReviewTaskScope is the canonical SQL predicate binding tasks to a project entity for review workflows.
const ProjectReviewTaskScope = `t.owner=e.owner AND t.origin NOT IN('demo','gmail','calendar')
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
 AND ` + core.ActiveRelationship + `
 AND (x.entity=e.id OR (lower(t.project)=lower(e.identifier) AND NOT EXISTS (SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(s.owner,s.id,e.id) AND excluded.relationship='excluded')))))`

// ProjectReviewTaskHash computes the deterministic content hash sealed for project review tasks.
const ProjectReviewTaskHash = `encode(sha256(convert_to(jsonb_build_array(t.title,t.status,t.updated_at AT TIME ZONE 'UTC')::text,'UTF8')),'hex')`

// ProjectReviewSupersessions aggregates superseded memory statements tied to a project review source.
const ProjectReviewSupersessions = `SELECT coalesce(jsonb_agg(DISTINCT m.statement ORDER BY m.statement),'[]') AS statements
 FROM memories m JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE (m.owner,m.source,m.fact_project)=(s.owner,s.id,e.identifier) AND d.resolution='superseded'`

// CurrentAuthoredNote fetches the active user-authored replacement statement for a user_note source.
const CurrentAuthoredNote = `SELECT m.statement FROM memories m WHERE s.kind='user_note'
 AND (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL AND m.provenance='user'
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions ms WHERE ms.owner=m.owner AND ms.source=m.source AND ms.fact_key IN('',m.fact_key))
 ORDER BY m.created_at DESC,m.id LIMIT 1`

// ProjectReviewDecisionHash hashes superseded statements and current authored notes for evidence-freshness checks.
// Preserve existing evidence seals when the effective note body still matches the source.
const ProjectReviewDecisionHash = `encode(sha256(convert_to(CASE
 WHEN note.statement IS NOT NULL AND note.statement<>s.body
 THEN jsonb_build_array(decisions.statements,note.statement)::text
 ELSE decisions.statements::text END,'UTF8')),'hex')`

// OmitSuperseded removes superseded decision lines from a review record before rendering entries.
func (s *ReviewRecord) OmitSuperseded() {
	if len(s.Superseded) == 0 {
		return
	}
	superseded := func(line string) bool {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-* "))
		return slices.Contains(s.Superseded, line) || slices.Contains(s.Superseded, core.Truncate(line, 1000))
	}
	s.Body = strings.Join(slices.DeleteFunc(strings.Split(s.Body, "\n"), superseded), "\n")
	if superseded(s.Title) {
		s.Title = "Project evidence"
	}
}

// ChecklistChoices formats a numbered clarification prompt asking which checklist to update.
func ChecklistChoices(project string, files []ChecklistFile) string {
	var message strings.Builder
	message.WriteString("Which checklist should I update for " + project + "? Reply with the number or path.")
	for i, file := range files {
		fmt.Fprintf(&message, "\n%d. %s", i+1, file.Path)
	}
	return message.String()
}

var checklistReply = regexp.MustCompile(`^(\d+)\s*(?:[.):-]\s*)?(.*)$`)

// ChooseChecklist resolves a user's numbered or path selection against candidate checklist files.
func ChooseChecklist(files []ChecklistFile, choice string) (ChecklistFile, bool) {
	choice = strings.TrimRight(strings.TrimSpace(choice), ".!?")
	if choice == "" {
		if len(files) == 1 {
			return files[0], true
		}
		return ChecklistFile{}, false
	}
	if match := checklistReply.FindStringSubmatch(choice); match != nil {
		n, _ := strconv.Atoi(match[1])
		rest := strings.TrimSpace(match[2])
		if n >= 1 && n <= len(files) && (rest == "" || rest == files[n-1].Path || strings.HasSuffix(files[n-1].Path, "/"+rest)) {
			return files[n-1], true
		}
		if rest != "" {
			choice = rest
		}
	}
	var exact, suffix []ChecklistFile
	for _, file := range files {
		if file.Path == choice {
			exact = append(exact, file)
		} else if strings.HasSuffix(file.Path, "/"+choice) {
			suffix = append(suffix, file)
		}
	}
	if len(exact) == 1 {
		return exact[0], true
	}
	if len(exact) == 0 && len(suffix) == 1 {
		return suffix[0], true
	}
	return ChecklistFile{}, false
}

// FocusReviewEvidence filters tasks and sources when the goal references a specific named experiment.
func FocusReviewEvidence(goal string, tasks []core.ReviewTask, sources []ReviewRecord) ([]core.ReviewTask, []ReviewRecord) {
	focus := reviewNamedExperiment.FindStringSubmatch(goal)
	if focus == nil {
		return tasks, sources
	}
	terms := memory.EvidenceTerms(focus[1], nil)
	if len(terms) == 0 {
		return tasks, sources
	}
	minimum := min(2, len(terms))
	matches := func(text string) bool {
		count := 0
		for _, term := range terms {
			if memory.IncludesTerms(text, []string{term}) {
				count++
			}
		}
		return count >= minimum
	}
	sources = slices.DeleteFunc(sources, func(s ReviewRecord) bool { return !matches(s.Title + " " + s.Body) })
	if slices.ContainsFunc(sources, func(s ReviewRecord) bool { return s.Kind == "local_file" }) {
		// For a named current experiment, use matching documents over archived pull-request descriptions.
		sources = slices.DeleteFunc(sources, func(s ReviewRecord) bool { return s.Kind == "pull" && s.State == "closed" })
	}
	return slices.DeleteFunc(tasks, func(t core.ReviewTask) bool { return !matches(t.Title) }), sources
}

// ReviewEntries builds numbered evidence entries from project tasks and source passages.
func ReviewEntries(tasks []core.ReviewTask, sources []ReviewRecord) []core.ReviewEntry {
	entries := make([]core.ReviewEntry, 0, 32)
	appendEntry := func(entry core.ReviewEntry) {
		entry.ID = fmt.Sprintf("E%d", len(entries)+1)
		entries = append(entries, entry)
	}
	for _, task := range tasks[:min(len(tasks), 10)] {
		t := task
		appendEntry(core.ReviewEntry{Title: t.Title, Kind: "Tracked task", State: t.Status, Task: &t})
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
			appendEntry(core.ReviewEntry{Title: s.Title, Kind: "GitHub " + label, State: s.State, SourceID: s.ID})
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
				memory.ImportProjectRE.MatchString(block) || strings.Contains(block, "```") || strings.Contains(block, "~~~") || strings.HasPrefix(block, "|") {
				continue
			}
			appendEntry(core.ReviewEntry{Title: s.Title, Kind: label, Heading: core.Truncate(heading, 160), Passage: block, SourceID: s.ID})
			added++
		}
	}
	return entries
}

const reviewStart = "<!-- continuum:project-review -->"
const reviewEnd = "<!-- /continuum:project-review -->"

// RenderProjectReview renders selected evidence entries into the checklist's fenced continuum:project-review section.
func RenderProjectReview(doc *core.ReviewDocument, ids []string) (string, error) {
	if len(ids) == 0 || len(ids) > 8 {
		return "", errors.New("The planner did not select enough cited project evidence")
	}
	byID := map[string]core.ReviewEntry{}
	for _, entry := range doc.Entries {
		byID[entry.ID] = entry
	}
	var items, excerpts []string
	used := make(map[string]bool)
	tasks := make(map[string]string)
	plain := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]")
	selected := make([]core.ReviewEntry, 0, len(ids))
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
		if _, unselected := byID[entry.ID]; unselected && used[entry.SourceID] && reviewLimitationHead.MatchString(entry.Heading) {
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

// PrepareProjectReview gathers project checklist permissions, tasks, and sources to ground a project-review workflow.
func (s *Service) PrepareProjectReview(ctx context.Context, owner string, req tools.WorkflowInput, evidence *WorkflowContext) (*core.ChecklistPromptInfo, *core.ServiceError) {
	name := strings.TrimSpace(req.Project)
	query := req.Goal
	if name != "" {
		query = name
	}
	var scope memory.SearchContext
	var err error
	if core.UUIDRE.MatchString(name) {
		scope, err = s.deps.Memory.ResolveSearchContext(ctx, owner, "", strings.ToLower(name), "")
	} else {
		scope, err = s.deps.Memory.ResolveSearchContext(ctx, owner, query, "", "")
	}
	if err != nil {
		return nil, core.SvcInternal(err)
	}
	if name == "" && (strings.Contains(strings.ToLower(query), "my project") || strings.Contains(strings.ToLower(query), "this project")) && len(scope.Projects) == 0 && len(scope.Catalog()) == 1 {
		for _, project := range scope.Catalog() {
			scope.Projects = append(scope.Projects, project)
		}
	}
	if scope.Ambiguous || len(scope.Projects) != 1 || scope.Projects[0].Name == "" {
		return nil, core.SvcFail(422, "Which project should I review? Reply with its name.")
	}
	project := scope.Projects[0]
	rows, err := s.deps.DB.Query(ctx, `SELECT DISTINCT ON (s.metadata->>'FilePath') s.id,s.title,s.url,s.metadata->>'FilePath'
 FROM source_entities x JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE x.owner=$1 AND x.entity=$2 AND NOT s.suppressed AND `+core.ActiveRelationship+`
 AND s.kind='local_file' AND s.metadata->>'FilePath' ~* '(^|/)checklist\.(md|txt)$'
 ORDER BY s.metadata->>'FilePath',s.id LIMIT 8`, owner, project.ID)
	if err != nil {
		return nil, core.SvcInternal(err)
	}
	checklists, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ChecklistFile, error) {
		var item ChecklistFile
		err := row.Scan(&item.ID, &item.Title, &item.URL, &item.Path)
		return item, err
	})
	if err != nil {
		return nil, core.SvcInternal(err)
	}
	checklists = slices.DeleteFunc(checklists, func(file ChecklistFile) bool {
		if !s.deps.ValidActionPath(file.Path, false) {
			return true
		}
		snapshot, err := s.deps.InspectActionFile(file.Path)
		return err == nil && snapshot.Version == ""
	})
	if len(checklists) == 0 {
		return nil, core.SvcFail(409, "Link one indexed checklist.md or checklist.txt to "+project.Name+" in Memory, then try again.")
	}
	file, ok := ChooseChecklist(checklists, req.Checklist)
	// Home resolves numbered replies against the choices it showed and sends the exact path.
	if !ok || req.Checklist != "" && req.Checklist != file.Path {
		paths := make([]string, 0, len(checklists))
		for _, f := range checklists {
			paths = append(paths, f.Path)
		}
		return &core.ChecklistPromptInfo{Project: project.Name, Paths: paths}, core.SvcFail(422, ChecklistChoices(project.Name, checklists))
	}
	c, err := s.WorkflowConnection(ctx, owner, "files")
	if err != nil || !s.deps.ValidActionPath(file.Path, false) || !s.deps.FileReadable(c, file.Path) || !s.deps.FileWritable(c, file.Path, true) {
		return nil, core.SvcFail(409, "Authorize file editing for the project checklist before planning")
	}
	snapshot, err := s.deps.InspectActionFile(file.Path)
	if err != nil || snapshot.Version == "" {
		return nil, core.SvcFail(409, "The project checklist could not be read safely")
	}
	var taskJSON, sourceJSON json.RawMessage
	err = s.deps.DB.QueryRow(ctx, `SELECT
 (SELECT coalesce(jsonb_agg(to_jsonb(t)),'[]') FROM (
 SELECT t.id,t.title,t.status,`+ProjectReviewTaskHash+` AS hash FROM tasks t
 WHERE `+ProjectReviewTaskScope+`
 ORDER BY (status='completed'),priority,due_at NULLS LAST,updated_at DESC,id LIMIT 10)t),
 (SELECT coalesce(jsonb_agg(to_jsonb(s)),'[]') FROM (
 SELECT s.id,s.kind,s.title,CASE WHEN length(text.body)>1500 THEN regexp_replace(left(text.body,1500),E'[^\\n]*$','') ELSE text.body END AS body,
 s.state,s.content_hash AS hash,decisions.statements AS superseded,`+ProjectReviewDecisionHash+` AS decision_hash
 FROM (SELECT s.owner,s.id,s.kind,s.title,s.body,s.metadata->>'State' AS state,s.content_hash FROM sources s
 WHERE s.owner=e.owner AND NOT s.suppressed AND s.kind IN('local_file','ai_conversation','ai_summary','issue','pull','agent_handoff','agent_decision','user_note')
 AND coalesce(s.metadata->>'Role','') NOT IN('structure','system','tool','developer')
 AND EXISTS(SELECT 1 FROM source_entities x WHERE (x.owner,x.source)=(s.owner,s.id) AND x.entity=e.id AND `+core.ActiveRelationship+`)
 AND s.metadata->>'FilePath' IS DISTINCT FROM $3
 ORDER BY row_number() OVER (PARTITION BY CASE WHEN s.kind IN('ai_conversation','ai_summary') THEN 'discussion' ELSE s.kind END
 ORDER BY s.occurred_at DESC,s.id),s.occurred_at DESC,s.id LIMIT 10)s
 LEFT JOIN LATERAL (`+CurrentAuthoredNote+`) note ON true
 CROSS JOIN LATERAL (SELECT coalesce(note.statement,s.body) AS body) text
 CROSS JOIN LATERAL (`+ProjectReviewSupersessions+`) decisions)s)
 FROM entities e WHERE e.owner=$1 AND e.id=$2`, owner, project.ID, file.Path).Scan(&taskJSON, &sourceJSON)
	if err != nil {
		return nil, core.SvcInternal(err)
	}
	var sources []ReviewRecord
	var tasks []core.ReviewTask
	if err = json.Unmarshal(sourceJSON, &sources); err == nil {
		err = json.Unmarshal(taskJSON, &tasks)
	}
	if err != nil {
		return nil, core.SvcInternal(err)
	}
	for i := range sources {
		sources[i].OmitSuperseded()
	}
	tasks, sources = FocusReviewEvidence(req.Goal, tasks, sources)
	entries := ReviewEntries(tasks, sources)
	if len(entries) == 0 {
		return nil, core.SvcFail(409, "I couldn’t find enough linked project evidence to update the checklist")
	}
	for _, src := range sources {
		src.ReviewSource.Hash = src.ContentHash
		src.ReviewSource.DecisionHash = src.SupersededHash
		evidence.ProjectSources = append(evidence.ProjectSources, src.ReviewSource)
	}
	evidence.ProjectReview = &core.ReviewDocument{Body: snapshot.Body, Entries: entries}
	evidence.ChecklistVersion = snapshot.Version
	evidence.Task.Project = project.Name
	evidence.ProjectID = project.ID
	evidence.Evidence = memory.Source{ID: file.ID, Title: file.Title, URL: file.URL, Meta: memory.Metadata{FilePath: file.Path}}
	evidence.Reason = "Prepared from the current checklist and linked project evidence. Review the changes before approval."
	return nil, nil
}
