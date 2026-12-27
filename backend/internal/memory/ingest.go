package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

func SourceExcluded(title, body string, terms []string) bool {
	if len(terms) == 0 {
		return false
	}
	text := strings.ToLower(title + " " + body)
	return slices.ContainsFunc(terms, func(term string) bool {
		return term != "" && strings.Contains(text, strings.ToLower(term))
	})
}

var (
	WordsRE             = regexp.MustCompile(`[\pL\pN]+`)
	IssueReferenceRE    = regexp.MustCompile(`(?i)(?:https://github\.com/)?([a-z0-9_.-]+/[a-z0-9_.-]+)(?:/(issues|pull)/|#)([0-9]+)`)
	DecisionRE          = regexp.MustCompile(`(?i)\b(?:we decided to|decision:|we agreed to|architecture decision)\b`)
	PromiseRE           = regexp.MustCompile(`(?i)\b(?:i['’]ll|i will|i can commit to)\s+([^.!?\n]+)`)
	DeadlineRE          = regexp.MustCompile(`(?i)\bby\s+(monday|tuesday|wednesday|thursday|friday|saturday|sunday|tomorrow|[0-9]{4}-[0-9]{2}-[0-9]{2})\b`)
	ImportProjectRE     = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:project|repository|repo)\s*:\s*([^\n.;:]+(?:\.[^\s\n.;:][^\n.;:]*)*)`)
	ProjectNameRE       = regexp.MustCompile(`^[\pL\pN][\pL\pN _./-]{0,119}$`)
	PreferenceLineRE    = regexp.MustCompile(`(?i)^(?:i prefer|my preference is|preference:|i like|i usually|the user prefers|user prefers|prefers|prefer)\b|(?i)^preference:`)
	CommittedDecisionRE = regexp.MustCompile(`(?i)\b(?:we|i) (?:decided|agreed|approved|chose|migrated)\b|(?i)^decision:`)
	DatabaseTopicRE     = regexp.MustCompile(`(?i)\b(?:database|postgres(?:ql)?|mysql|sqlite|mariadb|mongodb|cockroachdb)\b`)
)

const mailAction = `(?:accept|approve|book|check|choose|complete|confirm|decide|fill out|finish|follow up|give|let (?:me|us) know|pay|provide|reply|respond|return|review|rsvp|schedule|select|send|set up|share|sign|submit|update|upload|verify)\b[^.!?\n]*`

// shortcut: recognize explicit action phrases, expand against reviewed false negatives.
var MailRequestRE = regexp.MustCompile(`(?im)(?:^|[.!?]\s+|[:,]\s+)[ \t]*(?:(?:could|can|would|will) you (?:please )?(?:help )?|please )(` + mailAction + `)`)
var mailPromise = regexp.MustCompile(`(?im)(?:^|[.!?]\s+|[:,]\s+)[ \t]*i(?:['’]ll| will| can commit to) (` + mailAction + `)`)
var optionalMailAction = regexp.MustCompile(`(?i)\b(?:no (?:reply|response|action) (?:is )?(?:needed|required|necessary)|no need to (?:reply|respond|take action)|(?:reply|response|attendance|participation) (?:is )?optional|if (?:you(?:['’]re| are) interested|you (?:want|feel like it)|(?:it['’]s|it is) (?:helpful|useful)))\b`)
var QuotedMailRE = regexp.MustCompile(`(?mi)^(?:\s*>|On [^\n]+ wrote:\s*$|-{2,}\s*(?:forwarded|original) message\s*-{2,}\s*$)`)
var mailFooter = regexp.MustCompile(`(?mi)^[ \t]*(?:confidentiality (?:notice|statement|disclaimer)\b|(?:this (?:e-mail|email|message)(?: and (?:any|its) attachments)? is intended (?:solely |only )?for)\b|if you (?:have )?received this (?:e-mail|email|message) in error\b)`)
var routineMailAdvice = regexp.MustCompile(`(?i)^(?:(?:verify|check|confirm) (?:the )?sender\b|(?:check|review|see) (?:our|the updated|the latest) (?:privacy (?:policy|statement|notice)|terms of (?:use|service))\b|(?:report|send|forward) (?:any |this )?(?:suspicious|phishing) (?:mail|email|message)\b)`)
var emailNoticeSubject = regexp.MustCompile(`(?i)^\s*(?:security (?:alert|notice|notification)|(?:updated? (?:to )?(?:our )?)?privacy (?:policy|notice|statement)(?: update)?)\b`)
var emailNoticeAdvice = regexp.MustCompile(`(?i)^(?:(?:review|check) (?:your )?(?:(?:recent |account |sign-in )?activity|(?:security|privacy) settings)|(?:confirm|verify) your (?:account|identity))\b`)
var meeting = regexp.MustCompile(`(?i)\b(?:schedule|set up|find time for|meet to|meet on|book)\b.{0,60}\b(?:meeting|call|discussion|chat|sync|monday|tuesday|wednesday|thursday|friday)\b`)

func ActionMailBody(body string) string {
	for _, end := range []*regexp.Regexp{QuotedMailRE, mailFooter} {
		if index := end.FindStringIndex(body); index != nil {
			body = body[:index[0]]
		}
	}
	return body
}

func FirstMailRequest(body, subject string) string {
	for _, match := range MailRequestRE.FindAllStringSubmatch(body, -1) {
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

func ClassifyTask(text string) string {
	for _, rule := range workTypeRules {
		if rule.pattern.MatchString(text) {
			return rule.kind
		}
	}
	return "general"
}

func DueDate(body string, at time.Time, zone string) *time.Time {
	match := DeadlineRE.FindStringSubmatch(body)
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

func Discover(s Source, zone string) *Candidate {
	m := s.Meta
	c := &Candidate{Key: s.ID, Title: s.Title, Kind: "general", Status: "suggested", Confidence: .72}
	switch s.Kind {
	case "issue", "pull":
		if !m.Assigned && !m.Review && m.State != "closed" {
			return nil
		}
		c.Key = "github:" + strings.ToLower(m.Repository) + "#" + m.Number
		c.Project = m.Repository
		c.Kind = "coding"
		c.Confidence = .99
		if s.Kind == "pull" {
			c.Kind = "review"
		}
		if m.State == "closed" {
			c.Status = "completed"
		}
	case "mail":
		if m.SkipMailSuggestions || m.Answered && !m.Outbound {
			return nil
		}
		if m.Thread != "" {
			c.Key = "mail:" + m.Thread
		}
		body := ActionMailBody(s.Body)
		if optionalMailAction.MatchString(body) {
			return nil
		}
		commitment := mailPromise.FindStringSubmatch(body)
		ask := FirstMailRequest(body, s.Title)
		switch {
		case m.Outbound && commitment != nil:
			c.Title = commitment[1]
			c.Kind = "communication"
			c.Confidence = .85
		case !m.Outbound && ask != "":
			c.Title = ask
			c.Kind = "communication"
			if meeting.MatchString(c.Title) {
				c.Title = "Schedule: " + s.Title
				c.Kind = "scheduling"
				c.Confidence = .84
			}
		case m.Outbound && ask != "" && !m.Answered:
			c.Title = "Await reply: " + s.Title
			c.Kind = "communication"
			c.Status = "waiting"
		default:
			return nil
		}
		if ref := IssueReferenceRE.FindStringSubmatch(body); ref != nil {
			c.Key = "github:" + strings.ToLower(ref[1]) + "#" + ref[3]
			c.Project = ref[1]
		}
		switch {
		case m.Outbound && commitment != nil:
			c.Due = DueDate(commitment[1], s.At, zone)
		default:
			c.Due = DueDate(ask, s.At, zone)
		}
	default:
		return nil
	}
	c.Title = core.Truncate(c.Title, 220)
	return c
}

func ExplicitImportProjectStatus(body string) (string, bool) {
	project := ""
	matched := false
	for _, match := range ImportProjectRE.FindAllStringSubmatch(body, -1) {
		matched = true
		name := strings.TrimSpace(match[1])
		if !ProjectNameRE.MatchString(name) || project != "" && !strings.EqualFold(name, project) {
			return "", true
		}
		project = name
	}
	return project, matched && project == ""
}

func ExplicitImportProject(body string) string {
	project, _ := ExplicitImportProjectStatus(body)
	return project
}

func ImportEvidenceLines(body string) []string {
	var lines []string
	fence := ""
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if strings.HasPrefix(line, ">") {
			continue
		}
		if line = strings.TrimSpace(strings.TrimLeft(line, "-* ")); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func LinkImportProject(ctx context.Context, tx pgx.Tx, owner, sourceID, project, relationship string) error {
	kind := "project"
	if core.ValidRepo(project) {
		kind = "repository"
	}
	return LinkImportEntity(ctx, tx, owner, sourceID, kind, project, relationship)
}

func LinkImportEntity(ctx context.Context, tx pgx.Tx, owner, sourceID, kind, name, relationship string) error {
	_, err := tx.Exec(ctx, `WITH e AS(INSERT INTO entities(owner,kind,identifier,name) VALUES($1,$3,lower($4),$4)
 ON CONFLICT(owner,kind,identifier) DO UPDATE SET name=entities.name RETURNING id)
 INSERT INTO source_entities(owner,source,entity,relationship)
 SELECT s.owner,s.id,e.id,$5 FROM e CROSS JOIN sources s WHERE s.owner=$1 AND s.id=$2 AND NOT s.suppressed
 AND ($5<>'import' OR (NOT coalesce((s.metadata->>'ProjectReviewed')::boolean,false) AND NOT EXISTS(SELECT 1 FROM source_entities x WHERE (x.owner,x.source)=(s.owner,s.id)
 AND (x.relationship='confirmed' OR x.relationship='excluded' AND x.entity=e.id)))) ON CONFLICT DO NOTHING`,
		owner, sourceID, kind, name, relationship)
	return err
}

func Ingest(ctx context.Context, tx pgx.Tx, owner, connection, provider, zone string, s Source, filesIngester func(context.Context, pgx.Tx, string, string, Source) error) error {
	if s.ID == "" {
		return errors.New("source without identity")
	}
	if s.Deleted {
		return RemoveSources(ctx, tx, owner, connection, s.ID)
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
	s.Title = core.Truncate(s.Title, 500)
	s.Body = core.Truncate(s.Body, 24000)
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
	h := core.Digest(raw)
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
	if provider == "files" && filesIngester != nil {
		return filesIngester(ctx, tx, owner, id, s)
	}
	category, statement, provenance, confidence := "episodic", s.Title, "provider", float32(1)
	if s.Kind == "decision" || DecisionRE.MatchString(s.Body) {
		category, statement, provenance, confidence = "semantic", core.Truncate(s.Body, 1200), "observed_statement", .85
	}
	c := Discover(s, zone)
	if c != nil {
		category, statement, provenance, confidence = "operational", c.Title, "inference", c.Confidence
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
		if project := ExplicitImportProject(s.Body); project != "" {
			if err = LinkImportProject(ctx, tx, owner, id, project, "import"); err != nil {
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
			owner, id, c.Key, c.Title, s.Title, c.Kind, provider, c.Project, c.Status, c.Due, c.Confidence, reopened); err != nil {
			return err
		}
	}
	if provider == "gmail" && c != nil && (c.Status == "suggested" || c.Status == "waiting") {
		if _, err = tx.Exec(ctx, `UPDATE tasks SET title=$3,description=$4,kind=$5,project=$6,due_at=$7,confidence=$8,mail_actionable=true
 WHERE owner=$1 AND dedup_key=$2 AND origin='gmail' AND status=$9 AND NOT mail_actionable`,
			owner, c.Key, c.Title, s.Title, c.Kind, c.Project, c.Due, c.Confidence, c.Status); err != nil {
			return err
		}
	}
	if s.Kind == "mail" && s.Meta.Thread != "" && !s.Meta.Answered && !s.Meta.SkipMailSuggestions &&
		(s.Meta.Outbound || c != nil && c.Status == "suggested") {
		if _, err = tx.Exec(ctx, `WITH matches AS(SELECT t.id,t.status FROM tasks t WHERE t.owner=$1 AND t.dedup_key='mail:'||$3 AND t.kind='communication'
    AND CASE WHEN $4::boolean THEN t.status IN('open','suggested','in_progress') AND NOT `+core.UnqualifiedMailSuggestion+`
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
		return StoreVector(ctx, tx, owner, id, h, "demo-hash-v1", DemoVector(s.Title+" "+s.Body))
	}
	return nil
}

func RemoveSources(ctx context.Context, tx pgx.Tx, owner, conn, remote string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM sources WHERE owner=$1 AND connection=$2 AND NOT suppressed AND ($3='' OR remote_id=$3)`, owner, conn, remote); err != nil {
		return err
	}
	return Prune(ctx, tx, owner)
}

func Prune(ctx context.Context, tx pgx.Tx, owner string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM entities e WHERE owner=$1 AND NOT EXISTS(SELECT 1 FROM source_entities s WHERE (s.owner,s.entity)=(e.owner,e.id))`, owner); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM tasks t WHERE owner=$1 AND origin<>'manual' AND NOT EXISTS(SELECT 1 FROM task_evidence x WHERE (x.owner,x.task)=(t.owner,t.id))`, owner)
	return err
}

func DemoVector(text string) []float32 {
	v := make([]float32, 128)
	for _, w := range WordsRE.FindAllString(strings.ToLower(text), -1) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(w))
		v[h.Sum32()%128]++
	}
	return v
}

func VectorString(v []float32) string {
	b := make([]string, len(v))
	for i, n := range v {
		b[i] = strconv.FormatFloat(float64(n), 'g', -1, 32)
	}
	return "[" + strings.Join(b, ",") + "]"
}

func StoreVector(ctx context.Context, tx pgx.Tx, owner, id, hash, model string, v []float32) error {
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
		owner, id, hash, model, len(v), VectorString(v))
	return err
}

// MemoryProjectionVersion computes the projection digest checked under disclosure locks.
const MemoryProjectionVersion = `encode(sha256(convert_to(jsonb_build_array(
 (SELECT jsonb_agg(to_jsonb(x) ORDER BY x.entity,x.relationship) FROM source_entities x WHERE (x.owner,x.source)=(s.owner,s.id)),
 (SELECT jsonb_agg(jsonb_build_array(m.id,m.xmin::text,to_jsonb(d)) ORDER BY m.id)
 FROM memories m LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id) WHERE (m.owner,m.source)=(s.owner,s.id)))::text,'UTF8')),'hex')`

func CanEmbedConnection(owner string, c ConnectionView) bool {
	switch c.Provider {
	case "files":
		return c.Status == "connected" && (c.HostSync || core.FilesOwner(owner))
	case "chatgpt", "claude":
		return c.Status == "connected" || c.Status == "import"
	case "continuum", "codex", "claude-code", "cursor", "grok", "antigravity":
		return c.Status == "connected" || c.Status == "paused"
	default:
		return c.Status == "connected"
	}
}

func EmbeddableConnectionPredicate(filesOwnerParam string) string {
	return fmt.Sprintf(`(
   (c.provider='files' AND c.status='connected' AND (coalesce((c.config->>'hostSync')::boolean,false) OR %s::boolean))
   OR (c.provider IN ('chatgpt','claude') AND c.status IN ('connected','import'))
   OR (c.provider IN ('continuum','codex','claude-code','cursor','grok','antigravity') AND c.status IN ('connected','paused'))
   OR (c.provider NOT IN ('files','chatgpt','claude','continuum','codex','claude-code','cursor','grok','antigravity') AND c.status='connected')
 )`, filesOwnerParam)
}

func EmbeddableSourceContentPredicate() string {
	return `NOT s.suppressed
 AND btrim(s.title||' '||s.body, E' \t\r\n\f\v')<>''
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions x WHERE (x.owner,x.source)=(s.owner,s.id))`
}

func EmbeddableSourcePredicate(filesOwnerParam string) string {
	return EmbeddableSourceContentPredicate() + `
 AND ` + EmbeddableConnectionPredicate(filesOwnerParam)
}

func EnqueueConnectionEmbedJobTx(ctx context.Context, tx pgx.Tx, owner, connID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO jobs(owner,kind,target) VALUES($1,'embed',$2)
 ON CONFLICT(owner,kind,target) WHERE active DO UPDATE
 SET available_at=now(), attempts=0, error='', generation=jobs.generation+1`, owner, connID)
	return err
}

func EnqueueEmbedJobsTx(ctx context.Context, tx pgx.Tx, owner string) error {
	query := `INSERT INTO jobs(owner,kind,target)
 SELECT DISTINCT s.owner,'embed',s.connection
 FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.owner=$1 AND ` + EmbeddableSourcePredicate("$2") + `
 ON CONFLICT(owner,kind,target) WHERE active DO UPDATE
 SET available_at=now(), attempts=0, error='', generation=jobs.generation+1`
	_, err := tx.Exec(ctx, query, owner, core.FilesOwner(owner))
	return err
}

func (s *Service) EmbedConnection(ctx context.Context, owner, target string) error {
	c, err := s.deps.LoadConnection(ctx, owner, target)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !CanEmbedConnection(owner, c) {
		return nil
	}
	if err != nil {
		return err
	}
	config, err := s.deps.LoadSettings(ctx, owner)
	if err != nil || config.EmbeddingModel == "" {
		return err
	}
	return s.RebuildEmbeddings(ctx, owner, target, config.EmbeddingModel)
}

func (s *Service) RebuildEmbeddings(ctx context.Context, owner, conn, model string) error {
	modelID, expectedDim, err := s.deps.LocalModelIdentityWithDim(ctx, model)
	if err != nil {
		return fmt.Errorf("local embedding: %w", err)
	}
	if expectedDim == 0 {
		var hasStored bool
		if err := s.deps.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM embeddings WHERE owner=$1 AND model=$2)`, owner, modelID).Scan(&hasStored); err != nil {
			return err
		}
		if hasStored {
			probeVec, probeErr := s.deps.Embedding(ctx, model, "dimension probe")
			if probeErr != nil {
				return fmt.Errorf("local embedding: %w", probeErr)
			}
			expectedDim = len(probeVec)
		}
	}
	rows, err := s.deps.DB.Query(ctx, `SELECT s.id::text,s.content_hash,s.title||' '||s.body FROM sources s
 WHERE s.owner=$1 AND s.connection=$2 AND NOT s.suppressed
 AND btrim(s.title||' '||s.body, E' \t\r\n\f\v')<>''
 AND NOT EXISTS(SELECT 1 FROM memory_suppressions x WHERE (x.owner,x.source)=(s.owner,s.id))
 AND NOT EXISTS(SELECT 1 FROM embeddings e WHERE (e.owner,e.source,e.model,e.content_hash)=(s.owner,s.id,$3,s.content_hash) AND ($4::int=0 OR e.dimensions=$4))
 ORDER BY s.occurred_at DESC,s.id LIMIT 24`, owner, conn, modelID, expectedDim)
	if err != nil {
		return err
	}
	type entry struct{ id, hash, text string }
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entry, error) {
		var e entry
		err := row.Scan(&e.id, &e.hash, &e.text)
		return e, err
	})
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	texts := make([]string, len(entries))
	for i, e := range entries {
		texts[i] = e.text
	}
	var vectors [][]float32
	if s.deps.Embeddings != nil {
		vectors, err = s.deps.Embeddings(ctx, model, texts)
		if err != nil {
			return fmt.Errorf("local embedding: %w", err)
		}
	} else {
		vectors = make([][]float32, len(entries))
		for i, text := range texts {
			vec, singleErr := s.deps.Embedding(ctx, model, text)
			if singleErr != nil {
				return fmt.Errorf("local embedding: %w", singleErr)
			}
			vectors[i] = vec
		}
	}
	for _, vector := range vectors {
		if expectedDim == 0 {
			expectedDim = len(vector)
		} else if len(vector) != expectedDim {
			return fmt.Errorf("local embedding: inconsistent vector dimensions %d (expected %d)", len(vector), expectedDim)
		}
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
		return err
	}
	for i, e := range entries {
		if err = StoreVector(ctx, tx, owner, e.id, e.hash, modelID, vectors[i]); err != nil {
			return err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if len(entries) == 24 {
		return ContinueEmbedding
	}
	return nil
}
