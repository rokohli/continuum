package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type source struct {
	ID, Kind, Title, Body, URL string
	At                         time.Time
	Meta                       metadata
	Deleted                    bool
}
type metadata struct {
	Thread, From, To, MessageID, Repository, Calendar, Number, State, End, Start string
	FileProject                                                                  string       `json:",omitempty"`
	FilePath                                                                     string       `json:",omitempty"`
	FileHash, FileType                                                           string       `json:",omitempty"`
	FileSection                                                                  int          `json:",omitempty"`
	FilePage, FileStart, FileEnd                                                 int          `json:",omitempty"`
	FileNote                                                                     *fileNote    `json:",omitempty"`
	ProjectNote                                                                  string       `json:",omitempty"`
	ProjectFacts                                                                 []importFact `json:",omitempty"`
	People, Attachments, Recurrence                                              []string
	Outbound, Assigned, Review, Answered                                         bool
	SkipMailSuggestions                                                          bool `json:",omitempty"`
	CalendarFree                                                                 bool `json:",omitempty"`
}
type candidate struct {
	key, title, kind, project, status string
	due                               *time.Time
	confidence                        float32
}

func sourceExcluded(title, body string, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	text := strings.ToLower(title + " " + body)
	return slices.ContainsFunc(terms, func(term string) bool {
		return term != "" && strings.Contains(text, strings.ToLower(term))
	})
}

var words = regexp.MustCompile(`[\pL\pN]+`)
var issueReference = regexp.MustCompile(`(?i)(?:https://github\.com/)?([a-z0-9_.-]+/[a-z0-9_.-]+)(?:/(issues|pull)/|#)([0-9]+)`)
var decision = regexp.MustCompile(`(?i)\b(?:we decided to|decision:|we agreed to|architecture decision)\b`)
var promise = regexp.MustCompile(`(?i)\b(?:i['’]ll|i will|i can commit to)\s+([^.!?\n]+)`)
var deadline = regexp.MustCompile(`(?i)\bby\s+(monday|tuesday|wednesday|thursday|friday|saturday|sunday|tomorrow|[0-9]{4}-[0-9]{2}-[0-9]{2})\b`)

const mailAction = `(?:accept|approve|book|check|choose|complete|confirm|decide|fill out|finish|follow up|give|let (?:me|us) know|pay|provide|reply|respond|return|review|rsvp|schedule|select|send|set up|share|sign|submit|update|upload|verify)\b[^.!?\n]*`

// shortcut: recognize explicit action phrases, expand against reviewed false negatives.
var mailRequest = regexp.MustCompile(`(?im)(?:^|[.!?]\s+|[:,]\s+)[ \t]*(?:(?:could|can|would|will) you (?:please )?(?:help )?|please )(` + mailAction + `)`)
var mailPromise = regexp.MustCompile(`(?im)(?:^|[.!?]\s+|[:,]\s+)[ \t]*i(?:['’]ll| will| can commit to) (` + mailAction + `)`)
var optionalMailAction = regexp.MustCompile(`(?i)\b(?:no (?:reply|response|action) (?:is )?(?:needed|required|necessary)|no need to (?:reply|respond|take action)|(?:reply|response|attendance|participation) (?:is )?optional|if (?:you(?:['’]re| are) interested|you (?:want|feel like it)|(?:it['’]s|it is) (?:helpful|useful)))\b`)
var quotedMail = regexp.MustCompile(`(?mi)^(?:\s*>|On [^\n]+ wrote:\s*$|-{2,}\s*(?:forwarded|original) message\s*-{2,}\s*$)`)
var mailFooter = regexp.MustCompile(`(?mi)^[ \t]*(?:confidentiality (?:notice|statement|disclaimer)\b|(?:this (?:e-mail|email|message)(?: and (?:any|its) attachments)? is intended (?:solely |only )?for)\b|if you (?:have )?received this (?:e-mail|email|message) in error\b)`)
var routineMailAdvice = regexp.MustCompile(`(?i)^(?:(?:verify|check|confirm) (?:the )?sender\b|(?:check|review|see) (?:our|the updated|the latest) (?:privacy (?:policy|statement|notice)|terms of (?:use|service))\b|(?:report|send|forward) (?:any |this )?(?:suspicious|phishing) (?:mail|email|message)\b)`)
var emailNoticeSubject = regexp.MustCompile(`(?i)^\s*(?:security (?:alert|notice|notification)|(?:updated? (?:to )?(?:our )?)?privacy (?:policy|notice|statement)(?: update)?)\b`)
var emailNoticeAdvice = regexp.MustCompile(`(?i)^(?:(?:review|check) (?:your )?(?:(?:recent |account |sign-in )?activity|(?:security|privacy) settings)|(?:confirm|verify) your (?:account|identity))\b`)
var meeting = regexp.MustCompile(`(?i)\b(?:schedule|set up|find time for|meet to|meet on|book)\b.{0,60}\b(?:meeting|call|discussion|chat|sync|monday|tuesday|wednesday|thursday|friday)\b`)

func actionMailBody(body string) string {
	for _, end := range []*regexp.Regexp{quotedMail, mailFooter} {
		if index := end.FindStringIndex(body); index != nil {
			body = body[:index[0]]
		}
	}
	return body
}

func firstMailRequest(body, subject string) string {
	for _, match := range mailRequest.FindAllStringSubmatch(body, -1) {
		request := strings.TrimSpace(match[1])
		if routineMailAdvice.MatchString(request) ||
			(emailNoticeSubject.MatchString(subject) && emailNoticeAdvice.MatchString(request)) {
			continue
		}
		return request
	}
	return ""
}

var workTypeRules = []struct {
	kind    string
	pattern *regexp.Regexp
}{
	{"review", regexp.MustCompile(`(?i)\b(?:review (?:the |this )?(?:code|pr|pull request)|code review)\b`)},
	{"triage", regexp.MustCompile(`(?i)\b(?:triage|debug|investigate)\b.{0,45}\b(?:failure|bug|repo|crash|test|issue)\b`)},
	{"coding", regexp.MustCompile(`(?i)\b(?:fix (?:the |a )?(?:bug|regression|failing test)|refactor|implement (?:a |the )?(?:feature|endpoint|migration))\b`)},
	{"scheduling", meeting},
	{"communication", regexp.MustCompile(`(?i)\b(?:send an email|reply to|follow up with)\b`)},
}

func classifyTask(text string) string {
	for _, rule := range workTypeRules {
		if rule.pattern.MatchString(text) {
			return rule.kind
		}
	}
	return "general"
}

func dueDate(body string, at time.Time, zone string) *time.Time {
	match := deadline.FindStringSubmatch(body)
	if match == nil {
		return nil
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	local := at.In(loc)
	date := time.Date(local.Year(), local.Month(), local.Day(), 23, 59, 59, 0, loc)
	if d, err := time.ParseInLocation("2006-01-02", match[1], loc); err == nil {
		d = d.AddDate(0, 0, 1).Add(-time.Second)
		return &d
	}
	days := 1
	if !strings.EqualFold(match[1], "tomorrow") {
		for weekday := time.Sunday; weekday <= time.Saturday; weekday++ {
			if strings.EqualFold(match[1], weekday.String()) {
				days = (int(weekday) - int(local.Weekday()) + 7) % 7
				break
			}
		}
	}
	d := date.AddDate(0, 0, days)
	return &d
}

func discover(s source, zone string) *candidate {
	m := s.Meta
	c := &candidate{key: s.ID, title: s.Title, kind: "general", status: "suggested", confidence: .72}
	switch s.Kind {
	case "issue", "pull":
		if !m.Assigned && !m.Review && m.State != "closed" {
			return nil
		}
		c.key = "github:" + strings.ToLower(m.Repository) + "#" + m.Number
		c.project = m.Repository
		c.kind = "coding"
		c.confidence = .99
		if s.Kind == "pull" {
			c.kind = "review"
		}
		if m.State == "closed" {
			c.status = "completed"
		}
	case "mail":
		if m.SkipMailSuggestions || m.Answered && !m.Outbound {
			return nil
		}
		if m.Thread != "" {
			c.key = "mail:" + m.Thread
		}
		body := actionMailBody(s.Body)
		if optionalMailAction.MatchString(body) {
			return nil
		}
		commitment := mailPromise.FindStringSubmatch(body)
		ask := firstMailRequest(body, s.Title)
		switch {
		case m.Outbound && commitment != nil:
			c.title = commitment[1]
			c.kind = "communication"
			c.confidence = .85
		case !m.Outbound && ask != "":
			c.title = ask
			c.kind = "communication"
			if meeting.MatchString(c.title) {
				c.title = "Schedule: " + s.Title
				c.kind = "scheduling"
				c.confidence = .84
			}
		case m.Outbound && ask != "" && !m.Answered:
			c.title = "Await reply: " + s.Title
			c.kind = "communication"
			c.status = "waiting"
		default:
			return nil
		}
		if ref := issueReference.FindStringSubmatch(body); ref != nil {
			c.key = "github:" + strings.ToLower(ref[1]) + "#" + ref[3]
			c.project = ref[1]
		}
		switch {
		case m.Outbound && commitment != nil:
			c.due = dueDate(commitment[1], s.At, zone)
		default:
			c.due = dueDate(ask, s.At, zone)
		}
	default:
		return nil
	}
	c.title = truncate(c.title, 220)
	return c
}

func truncate(s string, n int) string {
	clean := strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
	r := []rune(clean)
	if len(r) > n {
		return string(r[:n])
	}
	return clean
}

func ingest(ctx context.Context, tx pgx.Tx, owner, connection, provider, zone string, s source) error {
	if s.ID == "" {
		return errors.New("source without identity")
	}
	if s.Deleted {
		return removeSources(ctx, tx, owner, connection, s.ID)
	}
	if s.At.IsZero() {
		s.At = time.Now()
	}
	var reopened bool
	if (s.Kind == "issue" || s.Kind == "pull") && s.Meta.State == "open" {
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND connection=$2 AND remote_id=$3 AND metadata->>'State'='closed')`, owner, connection, s.ID).Scan(&reopened)
		if err != nil {
			return err
		}
	}
	if s.Kind == "mail" && s.Meta.Thread != "" {
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sources WHERE owner=$1 AND connection=$2 AND kind='mail' AND NOT suppressed
   AND metadata->>'Thread'=$3 AND (metadata->>'Outbound')::boolean<>$4 AND occurred_at>$5
   AND (NOT $4 OR NOT coalesce((metadata->>'SkipMailSuggestions')::boolean,false)))`, owner, connection, s.Meta.Thread, s.Meta.Outbound, s.At).Scan(&s.Meta.Answered); err != nil {
			return err
		}
	}
	s.Title = truncate(s.Title, 500)
	s.Body = truncate(s.Body, 24000)
	revision := s
	revision.Meta.FileNote = nil
	raw, err := json.Marshal(revision)
	if err != nil {
		return err
	}
	meta, err := json.Marshal(s.Meta)
	if err != nil {
		return err
	}
	h := digest(raw)
	if provider == "files" && s.Meta.FileHash != "" {
		tag, err := tx.Exec(ctx, `UPDATE sources SET occurred_at=$4,metadata=$7::jsonb||CASE WHEN metadata->>'ProjectReviewed'='true'
 THEN '{"ProjectReviewed":true}'::jsonb ELSE '{}'::jsonb END WHERE owner=$1 AND connection=$2 AND remote_id=$3
 AND NOT suppressed AND title=$5 AND body=$6
 AND metadata-ARRAY['ProjectReviewed','FileHash','FileStart','FileEnd','FileNote']=$7::jsonb-ARRAY['FileHash','FileStart','FileEnd','FileNote']`, owner, connection, s.ID, s.At, s.Title, s.Body, meta)
		if err != nil || tag.RowsAffected() > 0 {
			return err
		}
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3,$4,$5,$6,CASE WHEN $4='local_file' THEN '/?view=memory&source='||id ELSE $7 END,$8,$9,$10
 FROM (SELECT gen_random_uuid() id) fresh
 ON CONFLICT(owner,connection,remote_id) DO UPDATE SET title=excluded.title,body=excluded.body,url=CASE WHEN excluded.kind='local_file' THEN sources.url ELSE excluded.url END,
 occurred_at=excluded.occurred_at,
 prior_schedule=CASE WHEN sources.kind='event' AND sources.metadata->>'State' IN('confirmed','tentative')
 AND excluded.metadata->>'State' IN('confirmed','tentative') AND sources.metadata->>'Start' LIKE '%T%'
 AND excluded.metadata->>'Start' LIKE '%T%' AND sources.occurred_at<>excluded.occurred_at
 THEN sources.metadata->>'Start' WHEN excluded.metadata->>'State'='cancelled' THEN '' ELSE sources.prior_schedule END,
 schedule_changed_at=CASE WHEN sources.kind='event' AND sources.metadata->>'State' IN('confirmed','tentative')
 AND excluded.metadata->>'State' IN('confirmed','tentative') AND sources.metadata->>'Start' LIKE '%T%'
 AND excluded.metadata->>'Start' LIKE '%T%' AND sources.occurred_at<>excluded.occurred_at
 THEN now() WHEN excluded.metadata->>'State'='cancelled' THEN NULL ELSE sources.schedule_changed_at END,
 metadata=excluded.metadata||CASE WHEN excluded.kind='local_file' AND coalesce((sources.metadata->>'ProjectReviewed')::boolean,false)
 THEN '{"ProjectReviewed":true}'::jsonb ELSE '{}'::jsonb END,content_hash=excluded.content_hash
 WHERE NOT sources.suppressed AND sources.content_hash<>excluded.content_hash RETURNING id`,
		owner, connection, s.ID, s.Kind, s.Title, s.Body, s.URL, s.At, meta, h).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO source_events(owner,source,content_hash) VALUES($1,$2,$3)`, owner, id, h); err != nil {
		return err
	}
	if provider == "files" {
		return ingestFileFacts(ctx, tx, owner, id, s)
	}
	category, statement, provenance, confidence := "episodic", s.Title, "provider", float32(1)
	if s.Kind == "decision" || decision.MatchString(s.Body) {
		category, statement, provenance, confidence = "semantic", truncate(s.Body, 1200), "observed_statement", .85
	}
	c := discover(s, zone)
	if c != nil {
		category, statement, provenance, confidence = "operational", c.title, "inference", c.confidence
	}
	oldMemories, err := tx.Query(ctx, `WITH old AS(UPDATE memories SET invalidated_at=now() WHERE owner=$1 AND source=$2 AND invalidated_at IS NULL AND provenance<>'user' RETURNING id),
 inserted AS(INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash)
 SELECT $1,$2,$3,$4,$5,$6,'rules/1',$7 FROM (SELECT count(*) FROM old) invalidated WHERE NOT EXISTS(SELECT 1 FROM memory_suppressions WHERE owner=$1 AND source=$2) AND NOT EXISTS(SELECT 1 FROM memories WHERE owner=$1 AND source=$2 AND invalidated_at IS NULL AND provenance='user') RETURNING id)
 SELECT old.id::text,inserted.id::text FROM old CROSS JOIN inserted`, owner, id, category, statement, provenance, confidence, h)
	if err != nil {
		return err
	}
	type link struct{ prior, next string }
	links, err := pgx.CollectRows(oldMemories, func(row pgx.CollectableRow) (link, error) {
		var l link
		err := row.Scan(&l.prior, &l.next)
		return l, err
	})
	if err != nil {
		return err
	}
	for _, l := range links {
		if _, err = tx.Exec(ctx, `UPDATE memories SET superseded_by=$3 WHERE owner=$1 AND id=$2`, owner, l.prior, l.next); err != nil {
			return err
		}
	}
	// Stable provider IDs and normalized email addresses are used for entity identity; manual overrides remain intact.
	if _, err = tx.Exec(ctx, `DELETE FROM source_entities WHERE owner=$1 AND source=$2 AND relationship NOT IN('confirmed','excluded')`, owner, id); err != nil {
		return err
	}
	for _, p := range append(append([]string{}, s.Meta.People...), s.Meta.Repository, s.Meta.Calendar) {
		p = strings.TrimSpace(p)
		if p == "" || len(p) > 320 {
			continue
		}
		kind := "person"
		if p == s.Meta.Repository {
			kind = "repository"
		} else if p == s.Meta.Calendar {
			kind = "calendar"
		}
		if _, err = tx.Exec(ctx, `WITH e AS(INSERT INTO entities(owner,kind,identifier,name) VALUES($1,$3,$4,$5)
  ON CONFLICT(owner,kind,identifier) DO UPDATE SET name=excluded.name RETURNING id)
  INSERT INTO source_entities(owner,source,entity,relationship) SELECT $1,$2,id,'references' FROM e ON CONFLICT DO NOTHING`, owner, id, kind, strings.ToLower(p), p); err != nil {
			return err
		}
	}
	if s.Kind == "mail" || s.Kind == "event" {
		if project := explicitImportProject(s.Body); project != "" {
			if err = linkImportProject(ctx, tx, owner, id, project, "import"); err != nil {
				return err
			}
		}
	}
	if c != nil {
		if _, err = tx.Exec(ctx, `WITH t AS(INSERT INTO tasks(owner,dedup_key,title,description,kind,origin,project,status,due_at,confidence,mail_actionable)
  SELECT $1,$3,$4,$5,$6,$7,$8,$9,$10,$11,$7='gmail' WHERE $9<>'completed' OR EXISTS(SELECT 1 FROM tasks WHERE owner=$1 AND dedup_key=$3)
  ON CONFLICT(owner,dedup_key) DO UPDATE SET
  status=CASE WHEN tasks.status='dismissed' THEN tasks.status WHEN excluded.status='completed' THEN 'completed'
 WHEN tasks.origin='gmail' AND tasks.status='historical_candidate' AND excluded.origin='gmail' THEN excluded.status
 WHEN $12::boolean AND tasks.status='completed' THEN 'suggested' ELSE tasks.status END,
  updated_at=now() RETURNING id,status),
  event AS(INSERT INTO task_events(owner,task,status,reason) SELECT $1,id,status,'Provider evidence' FROM t
  WHERE status<>'dismissed' AND status IS DISTINCT FROM (SELECT status FROM tasks WHERE owner=$1 AND dedup_key=$3))
  INSERT INTO task_evidence(owner,task,source) SELECT $1,id,$2 FROM t ON CONFLICT DO NOTHING`,
			owner, id, c.key, c.title, s.Title, c.kind, provider, c.project, c.status, c.due, c.confidence, reopened); err != nil {
			return err
		}
	}
	if provider == "gmail" && c != nil && (c.status == "suggested" || c.status == "waiting") {
		if _, err = tx.Exec(ctx, `UPDATE tasks SET title=$3,description=$4,kind=$5,project=$6,due_at=$7,confidence=$8,mail_actionable=true
 WHERE owner=$1 AND dedup_key=$2 AND origin='gmail' AND status=$9 AND NOT mail_actionable`,
			owner, c.key, c.title, s.Title, c.kind, c.project, c.due, c.confidence, c.status); err != nil {
			return err
		}
	}
	if s.Kind == "mail" && s.Meta.Thread != "" && !s.Meta.Answered && !s.Meta.SkipMailSuggestions &&
		(s.Meta.Outbound || c != nil && c.status == "suggested") {
		if _, err = tx.Exec(ctx, `WITH matches AS(SELECT t.id,t.status FROM tasks t WHERE t.owner=$1 AND t.dedup_key='mail:'||$3 AND t.kind='communication'
    AND CASE WHEN $4::boolean THEN t.status IN('open','suggested','in_progress') AND NOT `+unqualifiedMailSuggestion+`
     ELSE t.status='waiting' END
    AND EXISTS(SELECT 1 FROM task_evidence e JOIN sources prior ON (prior.owner,prior.id)=(e.owner,e.source)
    WHERE e.owner=$1 AND e.task=t.id AND prior.connection=$5 AND (prior.metadata->>'Outbound')::boolean<>$4 AND prior.occurred_at<$6)),
   changed AS(UPDATE tasks SET status=CASE WHEN $4 THEN 'waiting' ELSE 'open' END,updated_at=now()
      FROM matches WHERE tasks.owner=$1 AND tasks.id=matches.id RETURNING tasks.id,tasks.status),
   recorded AS(INSERT INTO task_events(owner,task,status,reason) SELECT $1,id,status,CASE WHEN $4 THEN 'Reply observed in Sent' ELSE 'Reply received in the source thread' END FROM changed)
   INSERT INTO task_evidence(owner,task,source) SELECT $1,id,$2 FROM changed ON CONFLICT DO NOTHING`, owner, id, s.Meta.Thread, s.Meta.Outbound, connection, s.At); err != nil {
			return err
		}
	}
	if provider == "demo" {
		return storeVector(ctx, tx, owner, id, h, "demo-hash-v1", demoVector(s.Title+" "+s.Body))
	}
	return nil
}

func removeSources(ctx context.Context, tx pgx.Tx, owner, conn, remote string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM sources WHERE owner=$1 AND connection=$2 AND NOT suppressed AND ($3='' OR remote_id=$3)`, owner, conn, remote); err != nil {
		return err
	}
	return prune(ctx, tx, owner)
}

func prune(ctx context.Context, tx pgx.Tx, owner string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM entities e WHERE owner=$1 AND NOT EXISTS(SELECT 1 FROM source_entities s WHERE (s.owner,s.entity)=(e.owner,e.id))`, owner); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM tasks t WHERE owner=$1 AND origin<>'manual' AND NOT EXISTS(SELECT 1 FROM task_evidence x WHERE (x.owner,x.task)=(t.owner,t.id))`, owner)
	return err
}

func demoVector(text string) []float32 {
	v := make([]float32, 128)
	for _, w := range words.FindAllString(strings.ToLower(text), -1) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[h.Sum32()%128]++
	}
	return v
}
func vectorString(v []float32) string {
	b := make([]string, len(v))
	for i, n := range v {
		b[i] = strconv.FormatFloat(float64(n), 'g', -1, 32)
	}
	return "[" + strings.Join(b, ",") + "]"
}
func storeVector(ctx context.Context, tx pgx.Tx, owner, id, hash, model string, v []float32) error {
	if len(v) == 0 || len(v) > 4096 {
		return errors.New("invalid embedding dimensions")
	}
	norm := float64(0)
	for _, n := range v {
		norm += float64(n) * float64(n)
	}
	if norm == 0 {
		return nil
	}
	if math.IsNaN(norm) || math.IsInf(norm, 0) {
		return errors.New("invalid embedding values")
	}
	_, err := tx.Exec(ctx, `INSERT INTO embeddings(owner,source,content_hash,model,dimensions,value)
 SELECT $1,id,$3,$4,$5,$6::vector FROM sources s WHERE owner=$1 AND id=$2 AND content_hash=$3 AND NOT suppressed
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions x WHERE (x.owner,x.source)=(s.owner,s.id) AND x.fact_key='')
 ON CONFLICT(owner,source,model) DO UPDATE SET value=excluded.value, dimensions=excluded.dimensions,content_hash=excluded.content_hash, created_at=now()`,
		owner, id, hash, model, len(v), vectorString(v))
	return err
}

type searchResult struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Body        string         `json:"body"`
	URL         string         `json:"url"`
	Kind        string         `json:"kind"`
	Provider    string         `json:"provider"`
	At          *time.Time     `json:"occurred_at"`
	Evidence    []evidenceSpan `json:"evidence,omitempty"`
	Projects    *[]string      `json:"projects,omitempty"`
	role, state string
	projects    []string
	projectIDs  []string
	rawBody     string
	correction  string
	decisions   map[string]string
	version     string
}

var sourceComparison = regexp.MustCompile(`\b(?:across|both|disagree\w*|contradict\w*|conflict\w*|compare|versus)\b`)
var sixMonthPeriod = regexp.MustCompile(`\b(?:last|past) (?:six|6) months\b`)

// Read with the ranked result and again under the disclosure locks.
const memoryProjectionVersion = `encode(sha256(convert_to(jsonb_build_array(
 (SELECT jsonb_agg(to_jsonb(x) ORDER BY x.entity,x.relationship) FROM source_entities x WHERE (x.owner,x.source)=(s.owner,s.id)),
 (SELECT jsonb_agg(jsonb_build_array(m.id,m.xmin::text,to_jsonb(d)) ORDER BY m.id)
 FROM memories m LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id) WHERE (m.owner,m.source)=(s.owner,s.id)))::text,'UTF8')),'hex')`

type retrievalMode struct {
	noVector, noLexical, noResolution, noSynthesis bool
}

func (a *app) search(w http.ResponseWriter, r *http.Request) {
	a.searchMemory(w, r, retrievalMode{})
}

type searchMetrics struct {
	ContextUS    int64               `json:"context_us"`
	EmbeddingUS  int64               `json:"embedding_us"`
	RetrievalUS  int64               `json:"retrieval_us"`
	AssessmentUS int64               `json:"assessment_us"`
	TotalUS      int64               `json:"total_us"`
	Model        *modelAnswerMetrics `json:"model,omitempty"`
}

type memorySearchInput struct {
	Question, Kind, Provider, Entity, RecentEntity string
	From, To                                       *time.Time
	CloudConsent, Diagnostics, Assistant           bool
	CloudApproval                                  string
	Conversations                                  []string
	disclosureVersions                             map[string]string
	priorProject                                   string
	priorProjectOnlyRanks                          bool
}

func (a *app) searchMemory(w http.ResponseWriter, r *http.Request, mode retrievalMode) {
	var p memorySearchInput
	if decode(w, r, &p) {
		a.searchMemoryInput(w, r, mode, p)
	}
}

func (a *app) searchMemoryInput(w http.ResponseWriter, r *http.Request, mode retrievalMode, p memorySearchInput) {
	start := time.Now()
	metrics := searchMetrics{}
	p.Question = strings.TrimSpace(p.Question)
	if p.Question == "" || len(p.Question) > 1000 {
		fail(w, 400, "Enter a question of up to 1,000 bytes")
		return
	}
	ctx := r.Context()
	owner := uid(r)
	if p.Entity != "" && !uuidRE.MatchString(p.Entity) || p.RecentEntity != "" && !uuidRE.MatchString(p.RecentEntity) || p.From != nil && p.To != nil && !p.From.Before(*p.To) {
		fail(w, 400, "Invalid search filters")
		return
	}
	if len(p.Conversations) > 20 || slices.ContainsFunc(p.Conversations, func(id string) bool { return !uuidRE.MatchString(id) }) {
		fail(w, 400, "Select up to 20 valid conversation IDs")
		return
	}
	if p.Conversations == nil {
		p.Conversations = []string{}
	}
	cfg, err := a.loadSettings(ctx, owner)
	if err != nil {
		internal(w, err)
		return
	}
	p.Entity, p.RecentEntity = strings.ToLower(p.Entity), strings.ToLower(p.RecentEntity)
	if p.Assistant && p.Kind == "" && p.Provider == "" && p.Entity == "" && p.From == nil && p.To == nil && len(p.Conversations) == 0 {
		reply, handled, err := a.assistantContext(ctx, owner, p.Question, cfg.Timezone, start)
		if err != nil {
			internal(w, err)
			return
		}
		if handled {
			encode(w, 200, reply)
			return
		}
	}
	stage := time.Now()
	if p.priorProject != "" {
		p.RecentEntity = ""
	}
	scope := searchContext{Method: "unresolved"}
	if !mode.noResolution || p.Entity != "" {
		scope, err = a.resolveSearchContext(ctx, owner, p.Question, p.Entity, p.RecentEntity)
		if err != nil {
			internal(w, err)
			return
		}
	}
	if p.priorProject != "" && !p.priorProjectOnlyRanks && len(scope.Projects) == 0 {
		if project, ok := scope.catalog[p.priorProject]; ok {
			scope.Projects = []searchEntity{project}
			scope.Method = "recent_context"
		}
	}
	metrics.ContextUS = time.Since(stage).Microseconds()
	question := strings.ToLower(p.Question)
	sixMonths := p.From == nil && p.To == nil && sixMonthPeriod.MatchString(question)
	terms := words.FindAllString(sixMonthPeriod.ReplaceAllString(question, ""), -1)
	stop := " what did i about the a an my was were happened who when where is how of do you know tell me last week month yesterday today chatgpt claude discuss discussed recommend recommended find conversation architectural decide decision decisions made search show whose have had has we with from to for and can which over worked on remember remembered save saved ask asked told captured "
	useful := []string{}
	for _, term := range terms {
		if !strings.Contains(stop, " "+term+" ") {
			useful = append(useful, term)
		}
	}
	model := "demo-hash-v1"
	vector := demoVector(strings.Join(useful, " "))
	warning := ""
	retrievalStatus := "keyword_only"
	if mode.noVector {
		model = ""
		vector = []float32{0}
	} else if cfg.EmbeddingModel != "" {
		stage = time.Now()
		model, err = a.localModelIdentity(ctx, cfg.EmbeddingModel)
		if err == nil {
			vector, err = a.embedding(ctx, cfg.EmbeddingModel, p.Question)
		}
		metrics.EmbeddingUS = time.Since(stage).Microseconds()
		if err != nil {
			model = ""
			vector = []float32{0}
			switch {
			case errors.Is(err, errRemoteModelBlocked):
				retrievalStatus = "degraded_remote_blocked"
				warning = "Remote embedding models are blocked for private memory. Keyword retrieval continued."
			case errors.Is(err, errModelMissing):
				retrievalStatus = "degraded_model_unavailable"
				warning = fmt.Sprintf("Embedding model %q is unavailable in local Ollama. Keyword retrieval continued.", cfg.EmbeddingModel)
			default:
				retrievalStatus = "degraded_unavailable"
				warning = "Local embeddings unavailable. Keyword retrieval continued."
			}
		} else {
			retrievalStatus = "hybrid"
			var totalEmbeddable, matched, mismatchedSameModel int
			var otherModelMismatch, rebuilding bool
			var rev int64
			revErr := a.db.QueryRow(ctx, `SELECT retrieval_revision FROM users WHERE id=$1`, owner).Scan(&rev)
			key := embedStatusKey{owner: owner, model: model, dim: len(vector)}
			store := a.embedStatusStore()
			cacheHit := false
			if revErr == nil {
				store.mu.RLock()
				if cached, ok := store.entries[key]; ok && cached.revision == rev {
					totalEmbeddable = cached.totalEmbeddable
					matched = cached.matched
					mismatchedSameModel = cached.mismatchedSameModel
					otherModelMismatch = cached.otherModelMismatch
					rebuilding = cached.rebuilding
					cacheHit = true
				}
				store.mu.RUnlock()
			}
			var statusErr error
			if !cacheHit {
				statusQuery := `SELECT
 count(*),
 count(e.source) FILTER(WHERE e.dimensions=$3),
 count(e.source) FILTER(WHERE e.dimensions<>$3),
 EXISTS(SELECT 1 FROM embeddings old
  JOIN sources s ON (s.owner,s.id)=(old.owner,old.source)
  JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
  WHERE old.owner=$1 AND old.model<>$2 AND old.dimensions<>$3 AND ` + embeddableSourcePredicate("$4") + `),
 EXISTS(SELECT 1 FROM jobs j WHERE j.owner=$1 AND j.kind='embed' AND j.active)
 FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN embeddings e ON (e.owner,e.source,e.content_hash,e.model)=(s.owner,s.id,s.content_hash,$2)
 WHERE s.owner=$1 AND ` + embeddableSourcePredicate("$4")
				statusErr = a.db.QueryRow(ctx, statusQuery, owner, model, len(vector), filesOwner(owner)).
					Scan(&totalEmbeddable, &matched, &mismatchedSameModel, &otherModelMismatch, &rebuilding)
				if statusErr == nil && revErr == nil {
					store.mu.Lock()
					store.entries[key] = embedStatusEntry{
						revision:            rev,
						totalEmbeddable:     totalEmbeddable,
						matched:             matched,
						mismatchedSameModel: mismatchedSameModel,
						otherModelMismatch:  otherModelMismatch,
						rebuilding:          rebuilding,
					}
					store.mu.Unlock()
				}
			}
			if statusErr == nil {
				switch {
				case mismatchedSameModel > 0:
					retrievalStatus = "degraded_dimension_mismatch"
					warning = fmt.Sprintf("Stored embeddings use a different dimension than %s (%d dims). Keyword retrieval continued until reindex finishes.", cfg.EmbeddingModel, len(vector))
				case totalEmbeddable > 0 && matched < totalEmbeddable:
					if rebuilding {
						retrievalStatus = "rebuilding"
						if otherModelMismatch {
							warning = fmt.Sprintf("Embeddings are rebuilding for %d-dim %s (%d/%d sources indexed); keyword retrieval covers unindexed sources without mixing prior dimensions.", len(vector), cfg.EmbeddingModel, matched, totalEmbeddable)
						} else {
							warning = fmt.Sprintf("Embeddings are rebuilding (%d/%d sources indexed). Keyword retrieval remains active.", matched, totalEmbeddable)
						}
					} else if matched == 0 {
						if otherModelMismatch {
							retrievalStatus = "degraded_dimension_mismatch"
							warning = fmt.Sprintf("Stored embeddings use a different dimension than %s (%d dims). Keyword retrieval continued until reindex finishes.", cfg.EmbeddingModel, len(vector))
						} else {
							retrievalStatus = "degraded_not_indexed"
							warning = "Local embeddings are not built yet for the active model. Keyword retrieval continued."
						}
					} else {
						retrievalStatus = "partial"
						warning = fmt.Sprintf("Local embeddings cover %d of %d sources. Keyword retrieval covers the rest.", matched, totalEmbeddable)
					}
				}
			}
		}
	}
	if len(useful) == 0 && model == "demo-hash-v1" {
		model = ""
		vector = []float32{0}
	}
	from, to := p.From, p.To
	if from == nil && to == nil && (sixMonths || strings.Contains(question, "yesterday") || strings.Contains(question, "last week") || strings.Contains(question, "last month") || strings.Contains(question, "today")) {
		zone, _ := time.LoadLocation(cfg.Timezone)
		if zone == nil {
			zone = time.UTC
		}
		now := time.Now().In(zone)
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
		end := start.AddDate(0, 0, 1)
		if sixMonths {
			start = start.AddDate(0, -6, 0)
		}
		if strings.Contains(question, "yesterday") {
			end = start
			start = start.AddDate(0, 0, -1)
		}
		if strings.Contains(question, "last week") {
			end = start.AddDate(0, 0, -(int(start.Weekday())+6)%7)
			start = end.AddDate(0, 0, -7)
		}
		if strings.Contains(question, "last month") {
			end = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, zone)
			start = end.AddDate(0, -1, 0)
		}
		from, to = &start, &end
	}
	if err = disambiguateScopeByWindow(ctx, a.db, owner, &scope, from, to); err != nil {
		internal(w, err)
		return
	}
	if p.Provider == "" && !sourceComparison.MatchString(question) {
		hasChatGPT := strings.Contains(question, "chatgpt")
		hasClaudeCode := strings.Contains(question, "claude code") || strings.Contains(question, "claude-code")
		hasClaude := strings.Contains(question, "claude") && !hasClaudeCode
		hasCodex := strings.Contains(question, "codex")
		hasCursor := strings.Contains(question, "cursor") || strings.Contains(question, "grok build")
		matches := 0
		var inferred string
		for _, candidate := range []struct {
			ok       bool
			provider string
		}{
			{hasChatGPT, "chatgpt"},
			{hasClaude, "claude"},
			{hasClaudeCode, "claude-code"},
			{hasCodex, "codex"},
			{hasCursor, "cursor"},
		} {
			if candidate.ok {
				matches++
				inferred = candidate.provider
			}
		}
		if matches == 1 {
			p.Provider = inferred
		}
	}
	decisionQuery := strings.Contains(question, "decision") || strings.Contains(question, "decide") ||
		strings.Contains(question, "contradict") || strings.Contains(question, "disagree") ||
		strings.Contains(question, "abandon") || strings.Contains(question, "unfinished") || strings.Contains(question, "projects")
	discussion := parseDatedDiscussion(p.Question, scope)
	var preferredProject string
	if p.priorProjectOnlyRanks {
		preferredProject, p.priorProject = p.priorProject, ""
	}
	stage = time.Now()
	rows, err := a.db.Query(ctx, `WITH q AS(SELECT to_tsquery('english',array_to_string($2::text[],' | ')) terms),
 user_correction_hits AS MATERIALIZED (
  SELECT src_id AS source, ts_rank_cd(to_tsvector('english',statement),q.terms)*3 AS rank
  FROM (
   SELECT DISTINCT ON (m.source) m.source AS src_id, m.statement
   FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
   WHERE NOT $14 AND cardinality($2::text[])>0 AND m.owner=$1 AND m.invalidated_at IS NULL AND m.provenance='user' AND NOT s.suppressed
    AND (s.kind<>'user_note' OR m.extractor='correction' OR EXISTS(SELECT 1 FROM memories prev WHERE (prev.owner,prev.source)=(m.owner,m.source) AND prev.superseded_by=m.id))
   ORDER BY m.source,m.created_at DESC,m.id
  ) latest CROSS JOIN q
  WHERE to_tsvector('english',statement) @@ q.terms
 ),
 candidate_sources AS (
  SELECT s.id,s.title,s.body,s.url,s.kind,c.provider,
   CASE WHEN ($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL) AND s.kind IN ('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL
    THEN imported_meta.fact_at ELSE s.occurred_at END AS base_occurred_at,
   s.metadata,
   (CASE WHEN $14 THEN 0 ELSE
    (CASE WHEN s.search @@ q.terms THEN ts_rank_cd(s.search,q.terms)*2+.12 ELSE 0 END)+
    CASE WHEN $11::boolean AND (cardinality($2::text[])=0 OR s.search@@q.terms OR $10<>'') AND imported_meta.has_imported THEN .18 ELSE 0 END+
    coalesce(uc.rank,0) END)+
   CASE WHEN $16 AND s.kind='issue' AND c.provider='github' AND s.metadata->>'State'='open' THEN .25 ELSE 0 END+
   CASE WHEN e.dimensions=$5 AND $5>0 THEN coalesce(greatest(0,1-(e.value <=> $4::vector)),0) ELSE 0 END AS score,
   CASE WHEN NOT $14 AND cardinality($2::text[])=0 AND ($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL OR $9<>'' OR $10<>'') THEN .1 ELSE 0 END AS time_match,
   coalesce(s.metadata->>'Role',CASE WHEN c.provider='gmail' AND s.metadata->>'Outbound'='true' THEN 'user' ELSE '' END) AS role,
   coalesce(s.metadata->>'State','') AS state,
   s.body AS raw_body,
   s.remote_id,
   s.xmin::text AS version,
   false AS is_preference
  FROM sources s
  JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
  CROSS JOIN q
  LEFT JOIN embeddings e ON (e.owner,e.source,e.content_hash,e.model)=(s.owner,s.id,s.content_hash,$3)
  LEFT JOIN user_correction_hits uc ON uc.source=s.id
  LEFT JOIN LATERAL (
   SELECT
    count(*)>0 AS has_imported,
    max(m.fact_at) AS fact_at
   FROM memories m
   WHERE (($11::boolean AND (cardinality($2::text[])=0 OR s.search@@q.terms OR $10<>''))
     OR (($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL) AND s.kind IN ('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL))
    AND (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL
    AND (m.owner_superseded_by IS NOT NULL OR m.fact_type=ANY($12::text[]) OR (m.fact_at IS NOT NULL AND ($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL))
     OR (m.fact_type='decision' AND m.owner_superseded_by IS NULL AND m.decision_state IN ('approved','replacement')
      AND EXISTS(SELECT 1 FROM memories rej JOIN sources rs ON (rs.owner,rs.id)=(rej.owner,rej.source)
       WHERE rej.owner=m.owner AND rej.owner_superseded_by=m.id AND rej.invalidated_at IS NULL AND rej.fact_type='decision'
        AND (rej.fact_project,rej.fact_topic)=(m.fact_project,m.fact_topic) AND NOT rs.suppressed)))
    AND ($7::timestamptz IS NULL OR m.fact_at>=$7) AND ($8::timestamptz IS NULL OR m.fact_at<$8)
  ) imported_meta ON true
  WHERE s.owner=$1 AND NOT s.suppressed AND ($6='' OR s.kind=$6) AND ($9='' OR c.provider=$9)
   AND ($10='' OR EXISTS(SELECT 1 FROM source_entities x WHERE (x.owner,x.source,x.entity)=(s.owner,s.id,$10::uuid) AND `+activeRelationship+`))
   AND ($20='' OR EXISTS(SELECT 1 FROM source_entities x WHERE (x.owner,x.source,x.entity)=(s.owner,s.id,$20::uuid) AND `+activeRelationship+`)
    OR (NOT EXISTS(SELECT 1 FROM source_entities x JOIN entities ent ON (ent.owner,ent.id)=(x.owner,x.entity)
     WHERE (x.owner,x.source)=(s.owner,s.id) AND ent.kind IN('project','repository') AND `+activeRelationship+`)
     AND NOT EXISTS(SELECT 1 FROM source_entities se WHERE (se.owner,se.source)=(s.owner,s.id) AND se.entity::text=$20 AND se.relationship='excluded')))
   AND (NOT $18 OR (s.kind IN ('ai_conversation','ai_summary') AND EXISTS(
    SELECT 1 FROM source_entities x WHERE (x.owner,x.source)=(s.owner,s.id) AND x.entity::text=ANY($15::text[]) AND `+activeRelationship+`)))
   AND (cardinality($17::text[])=0 OR EXISTS(SELECT 1 FROM import_evidence ie
    WHERE (ie.owner,ie.source)=(s.owner,s.id) AND ie.conversation=ANY(($17::text[])::uuid[])))
   AND (s.kind NOT IN ('ai_conversation','ai_summary') OR coalesce(s.metadata->>'Role','') NOT IN ('structure','system','tool','developer'))
   AND (($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL) AND s.kind IN ('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL AND imported_meta.fact_at IS NOT NULL
    OR (
     ($7::timestamptz IS NULL AND $8::timestamptz IS NULL OR s.kind NOT IN ('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL)
     AND ($7::timestamptz IS NULL OR s.occurred_at>=$7) AND ($8::timestamptz IS NULL OR s.occurred_at<$8)))
 ),
 matched_sources AS MATERIALIZED (
  SELECT id,title,url,kind,provider,
   CASE WHEN $7::timestamptz IS NULL AND $8::timestamptz IS NULL AND kind IN ('ai_conversation','ai_summary') AND metadata->>'Created' IS NULL THEN (
    SELECT max(m.fact_at) FROM memories m
    WHERE (m.owner,m.source)=($1,candidate_sources.id) AND m.invalidated_at IS NULL
     AND (m.owner_superseded_by IS NOT NULL OR m.fact_type=ANY($12::text[])
      OR (m.fact_type='decision' AND m.owner_superseded_by IS NULL AND m.decision_state IN ('approved','replacement')
       AND EXISTS(SELECT 1 FROM memories rej JOIN sources rs ON (rs.owner,rs.id)=(rej.owner,rej.source)
        WHERE rej.owner=m.owner AND rej.owner_superseded_by=m.id AND rej.invalidated_at IS NULL AND rej.fact_type='decision'
         AND (rej.fact_project,rej.fact_topic)=(m.fact_project,m.fact_topic) AND NOT rs.suppressed)))
   ) ELSE base_occurred_at END AS occurred_at,
   score,time_match,role,state,raw_body,remote_id,version,is_preference
  FROM candidate_sources WHERE score>.11 OR time_match>.0
 ),
 ranked AS (
  SELECT id,title,url,kind,provider,occurred_at,score,time_match,
   score + CASE WHEN cardinality($15::text[])>0 AND EXISTS(
    SELECT 1 FROM source_entities x WHERE (x.owner,x.source)=($1,matched_sources.id) AND x.entity::text=ANY($15::text[]) AND `+activeRelationship+`
   ) THEN 2
   WHEN $21<>'' AND EXISTS(
    SELECT 1 FROM source_entities x WHERE (x.owner,x.source)=($1,matched_sources.id) AND x.entity::text=$21 AND `+activeRelationship+`
   ) THEN .02 ELSE 0 END AS relevance,
   role,state,raw_body,remote_id,version,is_preference
  FROM matched_sources
  UNION ALL
  SELECT m.id,'Saved preference','','preference','manual',m.created_at,
   CASE WHEN $14 THEN 0 ELSE ts_rank_cd(setweight(to_tsvector('english',m.statement),'A'),q.terms)*3 END AS score,
   0 AS time_match,
   CASE WHEN $14 THEN 0 ELSE ts_rank_cd(setweight(to_tsvector('english',m.statement),'A'),q.terms)*3 END AS relevance,
   'user','',''||m.statement,m.id::text,m.xmin::text,true
  FROM memories m CROSS JOIN q
  WHERE m.owner=$1 AND m.source IS NULL AND m.category='preference' AND m.invalidated_at IS NULL AND $7::timestamptz IS NULL AND $8::timestamptz IS NULL AND $9='' AND $10='' AND $6 IN('','preference') AND cardinality($17::text[])=0 AND NOT $18
   AND (CASE WHEN $14 THEN 0 ELSE ts_rank_cd(setweight(to_tsvector('english',m.statement),'A'),q.terms)*3 END)>.11
 ),
 ordered AS (SELECT * FROM ranked ORDER BY relevance DESC,occurred_at DESC NULLS LAST,provider,remote_id,id LIMIT 80),
 spread AS (SELECT *,row_number() OVER(PARTITION BY provider ORDER BY relevance DESC,occurred_at DESC NULLS LAST,provider,remote_id,id) position FROM ordered),
 top_results AS MATERIALIZED (
  SELECT * FROM spread
  ORDER BY relevance-CASE WHEN $13::boolean THEN .08*(position-1) ELSE 0 END DESC,occurred_at DESC NULLS LAST,provider,remote_id,id LIMIT 24
 ),
 top_decisions AS MATERIALIZED (
  SELECT d.id,d.resolution,d.owner_confirmed
  FROM memory_decisions d
  WHERE d.owner=$1 AND d.id IN (
   SELECT m.id FROM memories m JOIN top_results t ON (m.owner,m.source)=($1,t.id)
   WHERE NOT t.is_preference AND m.fact_type='decision' AND m.invalidated_at IS NULL
  )
 )
 SELECT t.id,t.title,
  CASE WHEN t.is_preference THEN t.raw_body ELSE
   CASE WHEN correction.statement IS NULL THEN '' ELSE 'User correction: '||correction.statement||E'\n\n' END ||
   CASE WHEN imported.statement IS NULL THEN '' ELSE 'Structured evidence: '||imported.statement||E'\n\n' END || t.raw_body END AS body,
  t.url,t.kind,t.provider,t.occurred_at,t.role,t.state,
  coalesce(linked.ids,'{}'::text[]),coalesce(linked.project_ids,'{}'::text[]),t.raw_body,
  coalesce(correction.statement,''),coalesce(imported.decisions,'{}'::jsonb),
  t.version || CASE WHEN $19 AND s.id IS NOT NULL THEN ':' || `+memoryProjectionVersion+` ELSE '' END
 FROM top_results t
 LEFT JOIN sources s ON (s.owner,s.id)=($1,t.id) AND NOT t.is_preference
 LEFT JOIN LATERAL(SELECT coalesce(array_agg(DISTINCT x.entity::text ORDER BY x.entity::text),'{}') ids,
  coalesce(array_agg(DISTINCT x.entity::text ORDER BY x.entity::text) FILTER (WHERE ent.kind IN('project','repository')),'{}') project_ids
  FROM source_entities x LEFT JOIN entities ent ON (ent.owner,ent.id)=(x.owner,x.entity) WHERE NOT t.is_preference AND (x.owner,x.source)=($1,t.id) AND `+activeRelationship+`) linked ON true
 LEFT JOIN LATERAL(SELECT statement FROM memories m WHERE NOT t.is_preference AND (m.owner,m.source)=($1,t.id) AND m.invalidated_at IS NULL AND provenance='user'
  AND (t.kind<>'user_note' OR m.extractor='correction' OR EXISTS(SELECT 1 FROM memories prev WHERE (prev.owner,prev.source)=(m.owner,m.source) AND prev.superseded_by=m.id))
  ORDER BY m.created_at DESC,m.id LIMIT 1) correction ON true
 LEFT JOIN LATERAL(SELECT string_agg(m.statement||coalesce(' ('||d.resolution||')',''), E'\n' ORDER BY m.fact_at DESC NULLS LAST,m.id) AS statement,
  jsonb_object_agg(m.statement,CASE WHEN d.owner_confirmed AND d.resolution='current' THEN 'owner_confirmed' ELSE d.resolution END ORDER BY m.fact_at NULLS FIRST,m.id)
  FILTER(WHERE d.resolution IS NOT NULL) decisions
  FROM memories m LEFT JOIN top_decisions d ON d.id=m.id WHERE NOT t.is_preference AND (m.owner,m.source)=($1,t.id)
  AND m.invalidated_at IS NULL AND (d.owner_confirmed OR m.owner_superseded_by IS NOT NULL OR m.fact_type=ANY($12::text[]) OR m.fact_at IS NOT NULL AND ($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL))
  AND ($7::timestamptz IS NULL OR m.fact_at>=$7) AND ($8::timestamptz IS NULL OR m.fact_at<$8)) imported ON true
 ORDER BY t.relevance-CASE WHEN $13::boolean THEN .08*(t.position-1) ELSE 0 END DESC,t.occurred_at DESC NULLS LAST,t.provider,t.remote_id,t.id`,
		owner, useful, model, vectorString(vector), len(vector), p.Kind, from, to, p.Provider, p.Entity, decisionQuery, requestedFactTypes(question), p.Provider == "" && (sixMonths || sourceComparison.MatchString(question)), mode.noLexical, scope.ids(), !mode.noLexical && openIssueQuestion(p.Question), p.Conversations, discussion.date != "", p.disclosureVersions != nil || !mode.noSynthesis && cfg.Inference == "cloud" && p.CloudApproval != "", p.priorProject, preferredProject)
	if err != nil {
		internal(w, err)
		return
	}
	results, err := pgx.CollectRows(rows, scanSearchResult)
	if err != nil {
		internal(w, err)
		return
	}
	metrics.RetrievalUS = time.Since(stage).Microseconds()
	stage = time.Now()
	if scope.Method == "recent_context" {
		unscoped := searchContext{Method: "unresolved", catalog: scope.catalog}
		candidate := assessSearchEvidence(p.Question, unscoped, results)
		unscoped.inferFromEvidence(p.Question, candidate.Citations)
		if unscoped.Method == "evidence_association" && unscoped.Projects[0].ID == scope.Projects[0].ID {
			scope.Ambiguous = false
		}
	}
	assessment := assessSearchEvidence(p.Question, scope, results)
	if discussion.date != "" {
		assessment = discussion.assess(scope, results, cfg.Timezone)
	}
	scope.inferFromEvidence(p.Question, assessment.Citations)
	if scope.Ambiguous && assessment.Status != "ambiguous" {
		assessment = assessSearchEvidence(p.Question, scope, results)
	}
	metrics.AssessmentUS = time.Since(stage).Microseconds()
	results = results[:min(8, len(results))]
	if results == nil {
		results = []searchResult{}
	}
	for i := range results {
		results[i].Body = truncate(results[i].Body, 2200)
	}
	for i := range assessment.Citations {
		assessment.Citations[i].Body = truncate(assessment.Citations[i].Body, 2200)
	}
	var fallbackReason string
	var disclosure *memoryDisclosure
	if !mode.noSynthesis && cfg.Inference != "off" && cfg.Model != "" && (assessment.Status == "supported" || assessment.Status == "partial") && len(scope.Projects) <= 1 {
		registry := answerRegistry(p.Question, assessment.Citations)
		if len(registry) > 0 {
			if slices.ContainsFunc(registry[1:], func(e answerEvidence) bool {
				return !sameClaim(registry[0], e)
			}) {
				metrics.Model = &modelAnswerMetrics{}
				claims, err := a.answer(ctx, owner, cfg, p.Question, assessment.Status, registry, metrics.Model, p.CloudApproval, &disclosure)
				if err == nil {
					assessment = renderAnswer(p.Question, assessment, claims)
				} else if disclosure != nil {
					metrics.Model = nil
					warning = "Showing local excerpts. Review the exact request to use cloud synthesis."
				} else {
					fallbackReason = "model_setup_failed"
					var reason answerFailure
					if errors.As(err, &reason) {
						fallbackReason = string(reason)
					}
					metrics.Model.Failure = fallbackReason
					warning = "Showing assessed excerpts. The model did not return a grounded answer."
					switch fallbackReason {
					case "disclosure_already_used", "disclosure_settings_changed":
						warning = "Showing local excerpts. Search again to review a fresh cloud request."
					case "disclosure_evidence_changed":
						assessment = searchEvidence{Status: "insufficient", Answer: "The evidence changed during this search. Search again for current excerpts."}
						results = []searchResult{}
						warning = "The approved request was not sent."
					}
				}
			} else if len(registry) <= 8 {
				assessment = renderAnswer(p.Question, assessment, [][]answerEvidence{registry})
			}
		}
	}
	metrics.TotalUS = time.Since(start).Microseconds()
	var diagnostics *searchMetrics
	if p.Diagnostics {
		diagnostics = &metrics
		for i := range results {
			ids := slices.Clone(results[i].projectIDs)
			if ids == nil {
				ids = []string{}
			}
			results[i].Projects = &ids
		}
		for i := range assessment.Citations {
			ids := slices.Clone(assessment.Citations[i].projectIDs)
			if ids == nil {
				ids = []string{}
			}
			assessment.Citations[i].Projects = &ids
		}
	}
	if p.disclosureVersions != nil {
		for _, sources := range [][]searchResult{results, assessment.Citations} {
			for _, source := range sources {
				if prior, seen := p.disclosureVersions[source.ID]; !seen || prior == source.version {
					p.disclosureVersions[source.ID] = source.version
				} else {
					p.disclosureVersions[source.ID] = ""
				}
			}
		}
	}
	if fallbackReason == "" && (strings.HasPrefix(retrievalStatus, "degraded_") || retrievalStatus == "rebuilding") {
		fallbackReason = retrievalStatus
	}
	encode(w, 200, struct {
		searchEvidence
		Results         []searchResult    `json:"results"`
		Context         searchContext     `json:"context"`
		Warning         string            `json:"warning"`
		FallbackReason  string            `json:"fallback_reason,omitempty"`
		RetrievalStatus string            `json:"retrieval_status,omitempty"`
		Diagnostics     *searchMetrics    `json:"diagnostics,omitempty"`
		Disclosure      *memoryDisclosure `json:"cloudDisclosure,omitempty"`
	}{assessment, results, scope, warning, fallbackReason, retrievalStatus, diagnostics, disclosure})
}

func requestedFactTypes(question string) []string {
	switch {
	case strings.Contains(question, "unfinished"):
		return []string{"commitment"}
	case strings.Contains(question, "abandon"):
		return []string{"event"}
	case strings.Contains(question, "projects"):
		return []string{"project"}
	default:
		return []string{"decision"}
	}
}

func (a *app) memoryList(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `WITH paged_direct AS (
 SELECT m.*,s.title AS source_title,s.url,coalesce(m.fact_at,s.occurred_at,m.created_at) AS occurred_at
 FROM memories m LEFT JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 WHERE NOT $4::boolean AND m.owner=$1 AND (s.id IS NULL OR NOT s.suppressed)
  AND (m.invalidated_at IS NULL OR $3::boolean) AND ($2='' OR m.category=$2)
  AND (NOT $5::boolean OR m.fact_type='decision')
 ORDER BY coalesce(m.fact_at,s.occurred_at,m.created_at) DESC,m.created_at DESC,m.id LIMIT 100 OFFSET $6
), direct_items AS (
 SELECT p.*,d.resolution,d.owner_confirmed,coalesce(d.replacement,p.superseded_by) AS replacement
 FROM paged_direct p LEFT JOIN memory_decisions d ON (d.owner,d.id)=(p.owner,p.id) AND p.fact_type='decision' AND p.invalidated_at IS NULL
), review_visible AS (
 SELECT m.*,s.title AS source_title,s.url,coalesce(m.fact_at,s.occurred_at,m.created_at) AS occurred_at,
  d.resolution,d.owner_confirmed,coalesce(d.replacement,m.superseded_by) AS replacement
 FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
  JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE $4::boolean AND m.owner=$1 AND NOT s.suppressed AND m.invalidated_at IS NULL
  AND m.fact_type='decision' AND m.fact_project<>'' AND m.fact_topic<>'' AND d.resolution='needs_review'
  AND ($2='' OR m.category=$2)
), review_items AS (
 SELECT DISTINCT ON (fact_project,fact_topic) * FROM review_visible
 ORDER BY fact_project,fact_topic,occurred_at DESC,id
), items AS (
 SELECT * FROM direct_items
 UNION ALL
 SELECT * FROM (SELECT * FROM review_items ORDER BY occurred_at DESC,created_at DESC,id LIMIT 100 OFFSET $6) r
)
SELECT coalesce(jsonb_agg(to_jsonb(x)-'owner'),'[]') FROM (
 SELECT * FROM items ORDER BY occurred_at DESC,created_at DESC,id LIMIT 100)x`, uid(r),
		r.URL.Query().Get("category"), r.URL.Query().Get("history") == "true",
		r.URL.Query().Get("view") == "review", r.URL.Query().Get("view") == "decisions", queryOffset(r))
}
func (a *app) entities(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(e)-'owner'),'[]') FROM (SELECT ent.*, count(DISTINCT x.source) evidence_count FROM entities ent JOIN source_entities x ON (x.owner,x.entity)=(ent.owner,ent.id) JOIN sources src ON (src.owner,src.id)=(x.owner,x.source) WHERE ent.owner=$1 AND NOT src.suppressed AND `+activeRelationship+` GROUP BY ent.id ORDER BY ent.kind,ent.name LIMIT 100)e`, uid(r))
}

type knowledgeCaptureInput struct {
	Statement string
	Title     string
	Category  string
	Kind      string
	Project   string
	Origin    string
	Extractor string
	Role      string
	ThreadID  string
	TurnID    int64
}

type capturedKnowledge struct {
	ID          string          `json:"id"`
	SourceID    string          `json:"source"`
	SourceTitle string          `json:"source_title"`
	URL         string          `json:"url"`
	Statement   string          `json:"statement"`
	Category    string          `json:"category"`
	Provenance  string          `json:"provenance"`
	ProjectID   string          `json:"project_id,omitempty"`
	ProjectName string          `json:"project_name,omitempty"`
	Raw         json.RawMessage `json:"-"`
}

const maxKnowledgeStatementBytes = 3000

func (a *app) captureUserKnowledge(ctx context.Context, owner string, in knowledgeCaptureInput) (capturedKnowledge, int, error) {
	in.Statement = strings.TrimSpace(in.Statement)
	in.Title = strings.TrimSpace(in.Title)
	in.Category = strings.ToLower(strings.TrimSpace(in.Category))
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	in.Project = strings.TrimSpace(in.Project)
	if in.Statement == "" || len(in.Statement) > maxKnowledgeStatementBytes || strings.ContainsRune(in.Statement, 0) ||
		len(in.Title) > 240 || strings.ContainsRune(in.Title, 0) ||
		len(in.Project) > 240 || strings.ContainsRune(in.Project, 0) {
		return capturedKnowledge{}, 400, errors.New("Enter a statement of up to 3,000 bytes")
	}
	switch in.Category {
	case "", "preference", "semantic", "operational", "episodic":
	default:
		return capturedKnowledge{}, 400, errors.New("Choose a valid memory category")
	}
	switch in.Kind {
	case "", "note", "preference", "decision", "fact", "commitment":
	default:
		return capturedKnowledge{}, 400, errors.New("Choose a valid memory type")
	}
	role := in.Role
	if role == "" {
		role = "user"
	}
	if role != "user" && role != "assistant" {
		return capturedKnowledge{}, 400, errors.New("Invalid knowledge role")
	}
	category, defaultTitle := "preference", "Saved preference"
	switch {
	case in.Kind == "preference" || in.Category == "preference":
		category, defaultTitle = "preference", "Saved preference"
	case in.Kind == "decision":
		category, defaultTitle = "semantic", "Decision note"
	case in.Kind == "commitment" || in.Category == "operational":
		category, defaultTitle = "operational", "Work note"
	case in.Category == "episodic":
		category, defaultTitle = "episodic", "Event note"
	case in.Category == "semantic" || in.Kind == "note" || in.Kind == "fact":
		category, defaultTitle = "semantic", "Saved note"
	}
	if role == "assistant" {
		defaultTitle = "Assistant reply (unconfirmed)"
	}
	title := defaultTitle
	if in.Title != "" {
		title = truncate(in.Title, 160)
	}
	sourceKind, provenance, confidence := "user_note", "user", float32(1)
	if role == "assistant" {
		sourceKind, provenance, confidence = "ai_conversation", "assistant_claim", 0.5
	}
	extractor := in.Extractor
	if extractor == "" {
		extractor = "manual"
	}
	origin := in.Origin
	if origin == "" {
		origin = "manual"
	}

	tx, err := a.db.Begin(ctx)
	if err != nil {
		return capturedKnowledge{}, 500, err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		return capturedKnowledge{}, 500, err
	}
	var projectID, projectLabel, projectIdentifier string
	if in.Project != "" {
		if uuidRE.MatchString(in.Project) {
			err = tx.QueryRow(ctx, `SELECT id::text,name,identifier FROM entities WHERE owner=$1 AND id=$2::uuid AND kind IN('project','repository')`, owner, in.Project).
				Scan(&projectID, &projectLabel, &projectIdentifier)
			if errors.Is(err, pgx.ErrNoRows) {
				return capturedKnowledge{}, 404, errors.New("Project not found")
			}
			if err != nil {
				return capturedKnowledge{}, 500, err
			}
		} else {
			scope, scopeErr := resolveSearchContext(ctx, tx, owner, in.Project, "", "")
			if scopeErr != nil {
				return capturedKnowledge{}, 500, scopeErr
			}
			if len(scope.Projects) > 1 {
				return capturedKnowledge{}, 409, errors.New("Multiple projects match that name; specify which project")
			}
			if len(scope.Projects) == 1 && !scope.Ambiguous {
				projectID = scope.Projects[0].ID
				if err = tx.QueryRow(ctx, `SELECT name,identifier FROM entities WHERE owner=$1 AND id=$2::uuid`, owner, projectID).
					Scan(&projectLabel, &projectIdentifier); err != nil {
					return capturedKnowledge{}, 500, err
				}
			} else if projectName.MatchString(in.Project) {
				projectLabel = in.Project
				projectIdentifier = strings.ToLower(in.Project)
				kind := "project"
				if validRepo(in.Project) {
					kind = "repository"
				}
				if err = tx.QueryRow(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,$2,$3,$4)
 ON CONFLICT(owner,kind,identifier) DO UPDATE SET name=entities.name RETURNING id::text,name,identifier`,
					owner, kind, projectIdentifier, projectLabel).Scan(&projectID, &projectLabel, &projectIdentifier); err != nil {
					return capturedKnowledge{}, 500, err
				}
			} else {
				return capturedKnowledge{}, 400, errors.New("Enter a valid project name")
			}
		}
	}

	var factType string
	if in.Kind == "decision" {
		factType = "decision"
	}

	var out capturedKnowledge
	if role == "user" {
		err = tx.QueryRow(ctx, `SELECT m.id::text,s.id::text,s.title,s.url,m.statement,m.category,m.provenance,
 to_jsonb(m)-'owner'||jsonb_build_object('source_title',s.title,'url',s.url,'occurred_at',coalesce(m.fact_at,s.occurred_at,m.created_at))
 FROM memories m JOIN sources s ON (s.owner,s.id)=(m.owner,m.source)
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE m.owner=$1 AND c.provider='continuum' AND s.kind='user_note' AND NOT s.suppressed
 AND m.invalidated_at IS NULL AND m.category=$2 AND m.fact_type=$5
 AND btrim(regexp_replace(m.statement,'[[:space:]]+',' ','g'))
    =btrim(regexp_replace($3,'[[:space:]]+',' ','g'))
 AND (($4='' AND NOT EXISTS(SELECT 1 FROM source_entities se JOIN entities e ON (e.owner,e.id)=(se.owner,se.entity)
   WHERE (se.owner,se.source)=(s.owner,s.id) AND e.kind IN('project','repository') AND se.relationship<>'excluded'))
  OR ($4<>'' AND EXISTS(SELECT 1 FROM source_entities se WHERE (se.owner,se.source,se.entity)=(s.owner,s.id,$4::uuid) AND se.relationship='confirmed')))
 ORDER BY m.created_at DESC,m.id LIMIT 1`, owner, category, in.Statement, projectID, factType).
			Scan(&out.ID, &out.SourceID, &out.SourceTitle, &out.URL, &out.Statement, &out.Category, &out.Provenance, &out.Raw)
		if err == nil {
			out.ProjectID, out.ProjectName = projectID, projectLabel
			if commitErr := tx.Commit(ctx); commitErr != nil {
				return capturedKnowledge{}, 500, commitErr
			}
			return out, 200, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return capturedKnowledge{}, 500, err
		}
	}

	if _, err = tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'continuum','Continuum','paused') ON CONFLICT(owner,provider) DO NOTHING`, owner); err != nil {
		return capturedKnowledge{}, 500, err
	}
	var connID string
	if err = tx.QueryRow(ctx, `SELECT id::text FROM connections WHERE owner=$1 AND provider='continuum'`, owner).Scan(&connID); err != nil {
		return capturedKnowledge{}, 500, err
	}
	now := time.Now().UTC()
	metaMap := map[string]any{"Role": role, "Origin": origin, "Category": category}
	if role == "assistant" {
		metaMap["Created"] = now.Format(time.RFC3339)
		metaMap["AssistantAttributed"] = true
	}
	if in.ThreadID != "" {
		metaMap["ThreadID"] = in.ThreadID
	}
	if in.TurnID > 0 {
		metaMap["TurnID"] = in.TurnID
	}
	metaRaw, _ := json.Marshal(metaMap)
	contentHash := digest([]byte(sourceKind + "\x00" + title + "\x00" + in.Statement + "\x00" + string(metaRaw)))
	var srcID, srcURL string
	if err = tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3||':'||id::text,$4,$5,$6,'/?view=memory&source='||id::text,$7,$8::jsonb,$9
 FROM (SELECT gen_random_uuid() id) fresh RETURNING id::text,url`,
		owner, connID, origin, sourceKind, title, in.Statement, now, metaRaw, contentHash).Scan(&srcID, &srcURL); err != nil {
		return capturedKnowledge{}, 500, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO source_events(owner,source,content_hash) VALUES($1,$2,$3)`, owner, srcID, contentHash); err != nil {
		return capturedKnowledge{}, 500, err
	}
	if projectID != "" {
		if _, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'confirmed') ON CONFLICT DO NOTHING`,
			owner, srcID, projectID); err != nil {
			return capturedKnowledge{}, 500, err
		}
	}
	var factTopic, factProject, decisionState string
	var factAt *time.Time
	if factType == "decision" {
		decisionState = "approved"
		if role == "assistant" {
			decisionState = "proposal"
		}
		factProject = projectIdentifier
		if databaseTopic.MatchString(in.Statement) {
			factTopic = "database"
		}
		factAt = &now
	}
	err = tx.QueryRow(ctx, `WITH inserted AS (
 INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,md5(regexp_replace(lower(btrim($4)),'[[:space:][:punct:]]+',' ','g')),$9,$10,$11,$12,$13)
 RETURNING *)
 SELECT id::text,source::text,$14::text,$15::text,statement,category,provenance,
 to_jsonb(inserted)-'owner'||jsonb_build_object('source_title',$14::text,'url',$15::text,'occurred_at',coalesce(fact_at,$16::timestamptz,created_at))
 FROM inserted`,
		owner, srcID, category, in.Statement, provenance, confidence, extractor, contentHash,
		factType, factTopic, factProject, decisionState, factAt, title, srcURL, now).
		Scan(&out.ID, &out.SourceID, &out.SourceTitle, &out.URL, &out.Statement, &out.Category, &out.Provenance, &out.Raw)
	if err != nil {
		return capturedKnowledge{}, 500, err
	}
	if err = tx.Commit(ctx); err != nil {
		return capturedKnowledge{}, 500, err
	}
	out.ProjectID, out.ProjectName = projectID, projectLabel
	a.embedCapturedSource(ctx, owner, srcID, contentHash, title+" "+in.Statement)
	return out, 200, nil
}

func (a *app) embedCapturedSource(ctx context.Context, owner, sourceID, contentHash, text string) {
	cfg, err := a.loadSettings(ctx, owner)
	if err != nil {
		return
	}
	model := "demo-hash-v1"
	vector := demoVector(text)
	if cfg.EmbeddingModel != "" {
		embedCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		id, idErr := a.localModelIdentity(embedCtx, cfg.EmbeddingModel)
		if idErr != nil {
			return
		}
		v, vecErr := a.embedding(embedCtx, cfg.EmbeddingModel, text)
		if vecErr != nil {
			return
		}
		model, vector = id, v
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if storeVector(ctx, tx, owner, sourceID, contentHash, model, vector) == nil {
		_ = tx.Commit(ctx)
	}
}

func (a *app) createPreference(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Statement string `json:"statement"`
		Title     string `json:"title,omitempty"`
		Category  string `json:"category,omitempty"`
		Kind      string `json:"kind,omitempty"`
		Project   string `json:"project,omitempty"`
	}
	if !decode(w, r, &p) {
		return
	}
	if strings.TrimSpace(p.Statement) == "" || len(p.Statement) > maxKnowledgeStatementBytes {
		fail(w, 400, "Enter a preference or note")
		return
	}
	out, status, err := a.captureUserKnowledge(r.Context(), uid(r), knowledgeCaptureInput{
		Statement: p.Statement,
		Title:     p.Title,
		Category:  p.Category,
		Kind:      p.Kind,
		Project:   p.Project,
		Origin:    "manual",
		Extractor: "manual",
		Role:      "user",
	})
	if err != nil {
		if status >= 500 {
			internal(w, err)
			return
		}
		fail(w, status, err.Error())
		return
	}
	encode(w, 200, out.Raw)
}
func (a *app) correctMemory(w http.ResponseWriter, r *http.Request) {
	var p struct{ Statement string }
	if !decode(w, r, &p) {
		return
	}
	if strings.TrimSpace(p.Statement) == "" || len(p.Statement) > 3000 {
		fail(w, 400, "Enter a corrected statement")
		return
	}
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	if !uuidRE.MatchString(id) {
		fail(w, 404, "Record not found")
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var newID string
	var result json.RawMessage
	err = tx.QueryRow(ctx, `WITH old AS(UPDATE memories SET invalidated_at=now() WHERE owner=$1 AND id=$2 AND invalidated_at IS NULL RETURNING *),
 inserted AS(INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at,owner_superseded_by)
 SELECT owner,source,category,$3,'user',1,'correction',content_hash,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at,owner_superseded_by FROM old RETURNING *)
 SELECT id, to_jsonb(inserted)-'owner' FROM inserted`, owner, id, p.Statement).Scan(&newID, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Record not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE memories SET superseded_by=$3 WHERE owner=$1 AND id=$2`, owner, id, newID); err != nil {
		internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE memories SET owner_superseded_by=$3 WHERE owner=$1 AND owner_superseded_by=$2`, owner, id, newID); err != nil {
		internal(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, result)
}
func forgetMemoryTx(ctx context.Context, tx pgx.Tx, owner, id string) (int64, error) {
	if !uuidRE.MatchString(id) {
		return 0, nil
	}
	var count int64
	var sources []string
	rows, err := tx.Query(ctx, `WITH m AS(SELECT source,category,fact_key FROM memories WHERE owner=$1 AND id=$2),
 suppress AS(INSERT INTO memory_suppressions(owner,source,fact_key) SELECT $1,source,fact_key FROM m WHERE source IS NOT NULL ON CONFLICT DO NOTHING),
 removed AS(DELETE FROM memories WHERE owner=$1 AND (id=$2 OR (source,category,fact_key) IN (SELECT source,category,fact_key FROM m)) RETURNING source),
 vectors AS(DELETE FROM embeddings WHERE owner=$1 AND source IN(SELECT source FROM m WHERE fact_key='') AND EXISTS(SELECT 1 FROM removed))
 SELECT coalesce(source::text,'') FROM removed`, owner, id)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var src string
		if err := rows.Scan(&src); err != nil {
			rows.Close()
			return 0, err
		}
		count++
		if src != "" && !slices.Contains(sources, src) {
			sources = append(sources, src)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(sources) > 0 {
		// When a user-captured note or promoted turn loses its last memory, blank and suppress that synthetic source too.
		var suppressed int64
		err = tx.QueryRow(ctx, `WITH victim AS (
 SELECT s.id FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.owner=$1 AND s.id=ANY($2::uuid[]) AND NOT s.suppressed
 AND (s.kind='user_note' OR c.provider='continuum')
 AND NOT EXISTS(SELECT 1 FROM memories rem WHERE (rem.owner,rem.source)=(s.owner,s.id))
), blanked AS (
 UPDATE sources SET suppressed=true,title='',body='',url='',metadata='{}',content_hash='',prior_schedule='',schedule_changed_at=NULL
 FROM victim WHERE sources.owner=$1 AND sources.id=victim.id RETURNING sources.id
), del_te AS (DELETE FROM task_evidence WHERE owner=$1 AND source IN(SELECT id FROM blanked)),
 del_se AS (DELETE FROM source_entities WHERE owner=$1 AND source IN(SELECT id FROM blanked)),
 del_em AS (DELETE FROM embeddings WHERE owner=$1 AND source IN(SELECT id FROM blanked)),
 del_ev AS (DELETE FROM source_events WHERE owner=$1 AND source IN(SELECT id FROM blanked))
 SELECT count(*) FROM blanked`, owner, sources).Scan(&suppressed)
		if err != nil {
			return 0, err
		}
		if suppressed > 0 {
			if err = prune(ctx, tx, owner); err != nil {
				return 0, err
			}
		}
	}
	return count, nil
}

func (a *app) deleteMemory(w http.ResponseWriter, r *http.Request) {
	ctx, owner, id := r.Context(), uid(r), sqlID(r)
	if !uuidRE.MatchString(id) {
		fail(w, 404, "Record not found")
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	count, err := forgetMemoryTx(ctx, tx, owner, id)
	if err != nil {
		internal(w, err)
		return
	}
	if count == 0 {
		fail(w, 404, "Record not found")
		return
	}
	if err = tx.Commit(ctx); err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, count)
}
func (a *app) deleteSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner, id := uid(r), sqlID(r)
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var active bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND source=$2 AND state='executing')`, owner, id).Scan(&active); err != nil {
		internal(w, err)
		return
	}
	if active {
		fail(w, 409, "An action using this source is executing")
		return
	}
	if _, err = tx.Exec(ctx, `DELETE FROM workflows WHERE owner=$1 AND source=$2`, owner, id); err != nil {
		internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `DELETE FROM runs WHERE owner=$1 AND source=$2`, owner, id); err != nil {
		internal(w, err)
		return
	}
	tag, err := tx.Exec(ctx, `UPDATE sources SET suppressed=true,title='',body='',url='',metadata='{}',content_hash='',prior_schedule='',schedule_changed_at=NULL WHERE owner=$1 AND id=$2`, owner, id)
	if err == nil && tag.RowsAffected() == 0 {
		fail(w, 404, "Source not found")
		return
	}
	for _, table := range []string{"task_evidence", "source_entities", "embeddings", "memories", "source_events"} {
		if err != nil {
			break
		}
		_, err = tx.Exec(ctx, "DELETE FROM "+table+" WHERE owner=$1 AND source=$2", owner, id)
	}
	if err == nil {
		err = prune(ctx, tx, owner)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, true)
}
