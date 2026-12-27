package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

var (
	SourceComparisonRE = regexp.MustCompile(`\b(?:across|both|disagree\w*|contradict\w*|conflict\w*|compare|versus)\b`)
	SixMonthPeriodRE   = regexp.MustCompile(`\b(?:last|past) (?:six|6) months\b`)
)

const MaxKnowledgeStatementBytes = 3000

func (s *Service) SearchMemory(ctx context.Context, owner string, mode RetrievalMode, p SearchInput) (SearchResponse, any, *core.ServiceError) {
	start := time.Now()
	metrics := SearchMetrics{}
	p.Question = strings.TrimSpace(p.Question)
	if p.Question == "" || len(p.Question) > 1000 {
		return SearchResponse{}, nil, core.SvcFail(400, "Enter a question of up to 1,000 bytes")
	}
	if p.Entity != "" && !core.UUIDRE.MatchString(p.Entity) || p.RecentEntity != "" && !core.UUIDRE.MatchString(p.RecentEntity) || p.From != nil && p.To != nil && !p.From.Before(*p.To) {
		return SearchResponse{}, nil, core.SvcFail(400, "Invalid search filters")
	}
	if len(p.Conversations) > 20 || slices.ContainsFunc(p.Conversations, func(id string) bool { return !core.UUIDRE.MatchString(id) }) {
		return SearchResponse{}, nil, core.SvcFail(400, "Select up to 20 valid conversation IDs")
	}
	if p.Conversations == nil {
		p.Conversations = []string{}
	}
	cfg, err := s.deps.LoadSettings(ctx, owner)
	if err != nil {
		return SearchResponse{}, nil, core.SvcInternal(err)
	}
	p.Entity, p.RecentEntity = strings.ToLower(p.Entity), strings.ToLower(p.RecentEntity)
	if p.Assistant && p.Kind == "" && p.Provider == "" && p.Entity == "" && p.From == nil && p.To == nil && len(p.Conversations) == 0 && s.deps.QuickAssistant != nil {
		reply, handled, err := s.deps.QuickAssistant(ctx, owner, p.Question, cfg.Timezone, start)
		if err != nil {
			return SearchResponse{}, nil, core.SvcInternal(err)
		}
		if handled {
			return SearchResponse{}, reply, nil
		}
	}
	stage := time.Now()
	if p.PriorProject != "" {
		p.RecentEntity = ""
	}
	scope := SearchContext{Method: "unresolved"}
	if !mode.NoResolution || p.Entity != "" {
		scope, err = s.ResolveSearchContext(ctx, owner, p.Question, p.Entity, p.RecentEntity)
		if err != nil {
			return SearchResponse{}, nil, core.SvcInternal(err)
		}
	}
	if p.PriorProject != "" && !p.PriorProjectOnlyRanks && len(scope.Projects) == 0 {
		if project, ok := scope.catalog[p.PriorProject]; ok {
			scope.Projects = []SearchEntity{project}
			scope.Method = "recent_context"
		}
	}
	metrics.ContextUS = time.Since(stage).Microseconds()
	question := strings.ToLower(p.Question)
	sixMonths := p.From == nil && p.To == nil && SixMonthPeriodRE.MatchString(question)
	terms := WordsRE.FindAllString(SixMonthPeriodRE.ReplaceAllString(question, ""), -1)
	stop := " what did i about the a an my was were happened who when where is how of do you know tell me last week month yesterday today chatgpt claude discuss discussed recommend recommended find conversation architectural decide decision decisions made search show whose have had has we with from to for and can which over worked on remember remembered save saved ask asked told captured "
	useful := []string{}
	for _, term := range terms {
		if !strings.Contains(stop, " "+term+" ") {
			useful = append(useful, term)
		}
	}
	model := "demo-hash-v1"
	vector := DemoVector(strings.Join(useful, " "))
	warning := ""
	retrievalStatus := "keyword_only"
	if mode.NoVector {
		model = ""
		vector = []float32{0}
	} else if cfg.EmbeddingModel != "" {
		stage = time.Now()
		model, err = s.deps.LocalModelIdentity(ctx, cfg.EmbeddingModel)
		if err == nil {
			vector, err = s.deps.Embedding(ctx, cfg.EmbeddingModel, p.Question)
		}
		metrics.EmbeddingUS = time.Since(stage).Microseconds()
		if err != nil {
			model = ""
			vector = []float32{0}
			switch {
			case errors.Is(err, core.ErrRemoteModelBlocked):
				retrievalStatus = "degraded_remote_blocked"
				warning = "Remote embedding models are blocked for private memory. Keyword retrieval continued."
			case errors.Is(err, core.ErrModelMissing):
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
			statusQuery := `SELECT
 count(*),
 count(e.source) FILTER(WHERE e.dimensions=$3),
 count(e.source) FILTER(WHERE e.dimensions<>$3),
 EXISTS(SELECT 1 FROM embeddings old
  JOIN sources s ON (s.owner,s.id)=(old.owner,old.source)
  JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
  WHERE old.owner=$1 AND old.model<>$2 AND old.dimensions<>$3 AND ` + EmbeddableSourcePredicate("$4") + `),
 EXISTS(SELECT 1 FROM jobs j WHERE j.owner=$1 AND j.kind='embed' AND j.active)
 FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN embeddings e ON (e.owner,e.source,e.content_hash,e.model)=(s.owner,s.id,s.content_hash,$2)
 WHERE s.owner=$1 AND ` + EmbeddableSourcePredicate("$4")
			if statusErr := s.deps.DB.QueryRow(ctx, statusQuery, owner, model, len(vector), core.FilesOwner(owner)).
				Scan(&totalEmbeddable, &matched, &mismatchedSameModel, &otherModelMismatch, &rebuilding); statusErr == nil {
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
	if err = DisambiguateScopeByWindow(ctx, s.deps.DB, owner, &scope, from, to); err != nil {
		return SearchResponse{}, nil, core.SvcInternal(err)
	}
	if p.Provider == "" && !SourceComparisonRE.MatchString(question) {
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
	discussion := ParseDatedDiscussion(p.Question, scope)
	var preferredProject string
	if p.PriorProjectOnlyRanks {
		preferredProject, p.PriorProject = p.PriorProject, ""
	}
	stage = time.Now()
	rows, err := s.deps.DB.Query(ctx, `WITH q AS(SELECT to_tsquery('english',array_to_string($2::text[],' | ')) terms),
 ranked AS(SELECT s.id,s.title,
 CASE WHEN correction.statement IS NULL THEN '' ELSE 'User correction: '||correction.statement||E'\n\n' END ||
 CASE WHEN imported.statement IS NULL THEN '' ELSE 'Structured evidence: '||imported.statement||E'\n\n' END || s.body body,
 s.url,s.kind,c.provider,CASE WHEN s.kind IN ('ai_conversation','ai_summary') AND s.metadata->>'Created' IS NULL THEN imported.fact_at ELSE s.occurred_at END AS occurred_at,
 (CASE WHEN $14 THEN 0 ELSE ts_rank_cd(s.search,q.terms)*2+CASE WHEN s.search@@q.terms THEN .12 ELSE 0 END+
 CASE WHEN $11::boolean AND imported.statement IS NOT NULL AND (cardinality($2::text[])=0 OR s.search@@q.terms OR $10<>'') THEN .18 ELSE 0 END+
 coalesce(ts_rank_cd(to_tsvector('english',correction.statement),q.terms)*3,0) END)+
 CASE WHEN $16 AND s.kind='issue' AND c.provider='github' AND s.metadata->>'State'='open' THEN .25 ELSE 0 END+
 CASE WHEN e.dimensions=$5 AND $5>0 THEN coalesce(greatest(0,1-(e.value <=> $4::vector)),0) ELSE 0 END score,
 CASE WHEN NOT $14 AND cardinality($2::text[])=0 AND ($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL OR $9<>'' OR $10<>'') THEN .1 ELSE 0 END time_match,
 coalesce(s.metadata->>'Role',CASE WHEN c.provider='gmail' AND s.metadata->>'Outbound'='true' THEN 'user' ELSE '' END) role,
 coalesce(s.metadata->>'State','') state, linked.ids projects, linked.project_ids, s.body raw_body,
 coalesce(correction.statement,'') correction, coalesce(imported.decisions,'{}'::jsonb) decisions, s.remote_id, s.xmin::text version
 FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection) CROSS JOIN q LEFT JOIN embeddings e ON (e.owner,e.source,e.content_hash,e.model)=(s.owner,s.id,s.content_hash,$3)
 LEFT JOIN LATERAL(SELECT coalesce(array_agg(DISTINCT x.entity::text ORDER BY x.entity::text),'{}') ids,
 coalesce(array_agg(DISTINCT x.entity::text ORDER BY x.entity::text) FILTER (WHERE e.kind IN('project','repository')),'{}') project_ids
 FROM source_entities x LEFT JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity) WHERE (x.owner,x.source)=(s.owner,s.id) AND `+core.ActiveRelationship+`) linked ON true
 LEFT JOIN LATERAL(SELECT statement FROM memories m WHERE (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL AND provenance='user'
  AND (s.kind<>'user_note' OR m.extractor='correction' OR EXISTS(SELECT 1 FROM memories prev WHERE (prev.owner,prev.source)=(m.owner,m.source) AND prev.superseded_by=m.id))
  ORDER BY m.created_at DESC,m.id LIMIT 1) correction ON true
 LEFT JOIN LATERAL(SELECT string_agg(m.statement||coalesce(' ('||d.resolution||')',''), E'\n' ORDER BY m.fact_at DESC NULLS LAST,m.id) AS statement,max(m.fact_at) fact_at,
 jsonb_object_agg(m.statement,CASE WHEN d.owner_confirmed AND d.resolution='current' THEN 'owner_confirmed' ELSE d.resolution END ORDER BY m.fact_at NULLS FIRST,m.id)
 FILTER(WHERE d.resolution IS NOT NULL) decisions
 FROM memories m LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id) WHERE (m.owner,m.source)=(s.owner,s.id)
 AND m.invalidated_at IS NULL AND (d.owner_confirmed OR m.owner_superseded_by IS NOT NULL OR m.fact_type=ANY($12::text[]) OR m.fact_at IS NOT NULL AND ($7::timestamptz IS NOT NULL OR $8::timestamptz IS NOT NULL))
 AND ($7::timestamptz IS NULL OR m.fact_at>=$7) AND ($8::timestamptz IS NULL OR m.fact_at<$8)) imported ON true
 WHERE s.owner=$1 AND NOT s.suppressed AND ($6='' OR s.kind=$6) AND ($9='' OR c.provider=$9)
 AND ($10='' OR $10=ANY(linked.ids))
 AND ($20='' OR $20=ANY(linked.ids) OR (
    NOT EXISTS(SELECT 1 FROM entities e WHERE e.owner=s.owner AND e.id::text=ANY(linked.ids) AND e.kind IN('project','repository'))
    AND NOT EXISTS(SELECT 1 FROM source_entities se WHERE (se.owner,se.source)=(s.owner,s.id)
    AND se.entity::text=$20 AND se.relationship='excluded')))
 AND (NOT $18 OR (s.kind IN ('ai_conversation','ai_summary') AND linked.ids && $15::text[]))
 AND (cardinality($17::text[])=0 OR EXISTS(SELECT 1 FROM import_evidence ie
 WHERE (ie.owner,ie.source)=(s.owner,s.id) AND ie.conversation=ANY(($17::text[])::uuid[])))
 AND (s.kind NOT IN ('ai_conversation','ai_summary') OR coalesce(s.metadata->>'Role','') NOT IN ('structure','system','tool','developer'))
 AND (imported.fact_at IS NOT NULL OR (
 ($7::timestamptz IS NULL AND $8::timestamptz IS NULL OR s.kind NOT IN ('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL)
 AND ($7::timestamptz IS NULL OR s.occurred_at>=$7) AND ($8::timestamptz IS NULL OR s.occurred_at<$8)))
 UNION ALL SELECT m.id,'Saved preference',m.statement,'','preference','manual',m.created_at,
 CASE WHEN $14 THEN 0 ELSE ts_rank_cd(setweight(to_tsvector('english',m.statement),'A'),q.terms)*3 END,0,'user','','{}'::text[],'{}'::text[],m.statement,'','{}'::jsonb,m.id::text,m.xmin::text FROM memories m CROSS JOIN q
 WHERE m.owner=$1 AND m.source IS NULL AND m.category='preference' AND m.invalidated_at IS NULL AND $7::timestamptz IS NULL AND $8::timestamptz IS NULL AND $9='' AND $10='' AND $6 IN('','preference') AND cardinality($17::text[])=0 AND NOT $18),
 ordered AS(SELECT *, score+CASE WHEN projects && $15::text[] THEN 2 WHEN $21=ANY(projects) THEN .02 ELSE 0 END relevance
 FROM ranked WHERE score>.11 OR time_match>.0 ORDER BY relevance DESC,occurred_at DESC NULLS LAST,provider,remote_id,id LIMIT 80),
 spread AS(SELECT *,row_number() OVER(PARTITION BY provider ORDER BY relevance DESC,occurred_at DESC NULLS LAST,provider,remote_id,id) position FROM ordered)
 SELECT spread.id,spread.title,left(spread.body,12000),spread.url,spread.kind,provider,spread.occurred_at,role,state,projects,project_ids,raw_body,correction,decisions,
 version || CASE WHEN $19 AND s.id IS NOT NULL THEN ':' || `+MemoryProjectionVersion+` ELSE '' END
 FROM spread LEFT JOIN sources s ON $19 AND (s.owner,s.id)=($1,spread.id)
 ORDER BY relevance-CASE WHEN $13::boolean THEN .08*(position-1) ELSE 0 END DESC,spread.occurred_at DESC NULLS LAST,provider,spread.remote_id,spread.id LIMIT 24`,
		owner, useful, model, VectorString(vector), len(vector), p.Kind, from, to, p.Provider, p.Entity, decisionQuery, RequestedFactTypes(question), p.Provider == "" && (sixMonths || SourceComparisonRE.MatchString(question)), mode.NoLexical, scope.IDs(), !mode.NoLexical && OpenIssueQuestion(p.Question), p.Conversations, discussion.Date != "", p.DisclosureVersions != nil || !mode.NoSynthesis && cfg.Inference == "cloud" && p.CloudApproval != "", p.PriorProject, preferredProject)
	if err != nil {
		return SearchResponse{}, nil, core.SvcInternal(err)
	}
	results, err := pgx.CollectRows(rows, ScanSearchResult)
	if err != nil {
		return SearchResponse{}, nil, core.SvcInternal(err)
	}
	metrics.RetrievalUS = time.Since(stage).Microseconds()
	stage = time.Now()
	if scope.Method == "recent_context" {
		unscoped := SearchContext{Method: "unresolved", catalog: scope.catalog}
		candidate := AssessSearchEvidence(p.Question, unscoped, results)
		unscoped.InferFromEvidence(p.Question, candidate.Citations)
		if unscoped.Method == "evidence_association" && unscoped.Projects[0].ID == scope.Projects[0].ID {
			scope.Ambiguous = false
		}
	}
	assessment := AssessSearchEvidence(p.Question, scope, results)
	if discussion.Date != "" {
		assessment = discussion.Assess(scope, results, cfg.Timezone)
	}
	scope.InferFromEvidence(p.Question, assessment.Citations)
	if scope.Ambiguous && assessment.Status != "ambiguous" {
		assessment = AssessSearchEvidence(p.Question, scope, results)
	}
	metrics.AssessmentUS = time.Since(stage).Microseconds()
	results = results[:min(8, len(results))]
	if results == nil {
		results = []SearchResult{}
	}
	for i := range results {
		results[i].Body = core.Truncate(results[i].Body, 2200)
	}
	for i := range assessment.Citations {
		assessment.Citations[i].Body = core.Truncate(assessment.Citations[i].Body, 2200)
	}
	var fallbackReason string
	var disclosure *core.MemoryDisclosure
	if !mode.NoSynthesis && cfg.Inference != "off" && cfg.Model != "" && (assessment.Status == "supported" || assessment.Status == "partial") && len(scope.Projects) <= 1 {
		registry := AnswerRegistry(p.Question, assessment.Citations)
		if len(registry) > 0 {
			if slices.ContainsFunc(registry[1:], func(e AnswerEvidence) bool {
				return !SameClaim(registry[0], e)
			}) {
				metrics.Model = &ModelAnswerMetrics{}
				claims, err := s.deps.Answer(ctx, owner, cfg, p.Question, assessment.Status, registry, metrics.Model, p.CloudApproval, &disclosure)
				if err == nil {
					assessment = RenderAnswer(p.Question, assessment, claims)
				} else if disclosure != nil {
					metrics.Model = nil
					warning = "Showing local excerpts. Review the exact request to use cloud synthesis."
				} else {
					fallbackReason = "model_setup_failed"
					var reason AnswerFailure
					if errors.As(err, &reason) {
						fallbackReason = string(reason)
					}
					metrics.Model.Failure = fallbackReason
					warning = "Showing assessed excerpts. The model did not return a grounded answer."
					switch fallbackReason {
					case "disclosure_already_used", "disclosure_settings_changed":
						warning = "Showing local excerpts. Search again to review a fresh cloud request."
					case "disclosure_evidence_changed":
						assessment = SearchEvidence{Status: "insufficient", Answer: "The evidence changed during this search. Search again for current excerpts."}
						results = []SearchResult{}
						warning = "The approved request was not sent."
					}
				}
			} else if len(registry) <= 8 {
				assessment = RenderAnswer(p.Question, assessment, [][]AnswerEvidence{registry})
			}
		}
	}
	metrics.TotalUS = time.Since(start).Microseconds()
	var diagnostics *SearchMetrics
	if p.Diagnostics {
		diagnostics = &metrics
		for i := range results {
			ids := slices.Clone(results[i].ProjectIDs)
			if ids == nil {
				ids = []string{}
			}
			results[i].Projects = &ids
		}
		for i := range assessment.Citations {
			ids := slices.Clone(assessment.Citations[i].ProjectIDs)
			if ids == nil {
				ids = []string{}
			}
			assessment.Citations[i].Projects = &ids
		}
	}
	if p.DisclosureVersions != nil {
		for _, sources := range [][]SearchResult{results, assessment.Citations} {
			for _, source := range sources {
				if prior, seen := p.DisclosureVersions[source.ID]; !seen || prior == source.Version {
					p.DisclosureVersions[source.ID] = source.Version
				} else {
					p.DisclosureVersions[source.ID] = ""
				}
			}
		}
	}
	if fallbackReason == "" && (strings.HasPrefix(retrievalStatus, "degraded_") || retrievalStatus == "rebuilding") {
		fallbackReason = retrievalStatus
	}
	return SearchResponse{
		SearchEvidence:  assessment,
		Results:         results,
		Context:         scope,
		Warning:         warning,
		FallbackReason:  fallbackReason,
		RetrievalStatus: retrievalStatus,
		Diagnostics:     diagnostics,
		Disclosure:      disclosure,
	}, nil, nil
}

func RequestedFactTypes(question string) []string {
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

func (s *Service) MemoryList(w http.ResponseWriter, r *http.Request, owner string) {
	core.QueryJSON(r.Context(), s.deps.DB, w, `WITH visible AS (
 SELECT m.*,s.title AS source_title,s.url,coalesce(m.fact_at,s.occurred_at,m.created_at) AS occurred_at,d.resolution,d.owner_confirmed,coalesce(d.replacement,m.superseded_by) AS replacement
 FROM memories m LEFT JOIN sources s ON (s.owner,s.id)=(m.owner,m.source) LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE m.owner=$1 AND (s.id IS NULL OR NOT s.suppressed) AND (m.invalidated_at IS NULL OR $3::boolean) AND ($2='' OR m.category=$2)
 AND (NOT $4::boolean OR (d.resolution='needs_review' AND m.fact_project<>'' AND m.fact_topic<>''))
 AND (NOT $5::boolean OR m.fact_type='decision')
 ), items AS (
 SELECT * FROM visible WHERE NOT $4::boolean UNION ALL
 SELECT * FROM (SELECT DISTINCT ON (fact_project,fact_topic) * FROM visible WHERE $4::boolean
 ORDER BY fact_project,fact_topic,occurred_at DESC,id) conflicts
 )
 SELECT coalesce(jsonb_agg(to_jsonb(x)-'owner'),'[]') FROM (
 SELECT * FROM items ORDER BY occurred_at DESC,created_at DESC,id LIMIT 100 OFFSET $6)x`, owner,
		r.URL.Query().Get("category"), r.URL.Query().Get("history") == "true",
		r.URL.Query().Get("view") == "review", r.URL.Query().Get("view") == "decisions", core.QueryOffset(r))
}

func (s *Service) Entities(w http.ResponseWriter, r *http.Request, owner string) {
	core.QueryJSON(r.Context(), s.deps.DB, w, `SELECT coalesce(jsonb_agg(to_jsonb(e)-'owner'),'[]') FROM (SELECT ent.*, count(DISTINCT x.source) evidence_count FROM entities ent JOIN source_entities x ON (x.owner,x.entity)=(ent.owner,ent.id) JOIN sources src ON (src.owner,src.id)=(x.owner,x.source) WHERE ent.owner=$1 AND NOT src.suppressed AND `+core.ActiveRelationship+` GROUP BY ent.id ORDER BY ent.kind,ent.name LIMIT 100)e`, owner)
}

func (s *Service) CaptureUserKnowledge(ctx context.Context, owner string, in KnowledgeCaptureInput) (CapturedKnowledge, int, error) {
	in.Statement = strings.TrimSpace(in.Statement)
	in.Title = strings.TrimSpace(in.Title)
	in.Category = strings.ToLower(strings.TrimSpace(in.Category))
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	in.Project = strings.TrimSpace(in.Project)
	if in.Statement == "" || len(in.Statement) > MaxKnowledgeStatementBytes || strings.ContainsRune(in.Statement, 0) ||
		len(in.Title) > 240 || strings.ContainsRune(in.Title, 0) ||
		len(in.Project) > 240 || strings.ContainsRune(in.Project, 0) {
		return CapturedKnowledge{}, 400, errors.New("Enter a statement of up to 3,000 bytes")
	}
	switch in.Category {
	case "", "preference", "semantic", "operational", "episodic":
	default:
		return CapturedKnowledge{}, 400, errors.New("Choose a valid memory category")
	}
	switch in.Kind {
	case "", "note", "preference", "decision", "fact", "commitment":
	default:
		return CapturedKnowledge{}, 400, errors.New("Choose a valid memory type")
	}
	role := in.Role
	if role == "" {
		role = "user"
	}
	if role != "user" && role != "assistant" {
		return CapturedKnowledge{}, 400, errors.New("Invalid knowledge role")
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
		title = core.Truncate(in.Title, 160)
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

	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return CapturedKnowledge{}, 500, err
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
		return CapturedKnowledge{}, 500, err
	}
	var projectID, projectLabel, projectIdentifier string
	if in.Project != "" {
		if core.UUIDRE.MatchString(in.Project) {
			err = tx.QueryRow(ctx, `SELECT id::text,name,identifier FROM entities WHERE owner=$1 AND id=$2::uuid AND kind IN('project','repository')`, owner, in.Project).
				Scan(&projectID, &projectLabel, &projectIdentifier)
			if errors.Is(err, pgx.ErrNoRows) {
				return CapturedKnowledge{}, 404, errors.New("Project not found")
			}
			if err != nil {
				return CapturedKnowledge{}, 500, err
			}
		} else {
			scope, scopeErr := ResolveSearchContext(ctx, tx, owner, in.Project, "", "")
			if scopeErr != nil {
				return CapturedKnowledge{}, 500, scopeErr
			}
			if len(scope.Projects) > 1 {
				return CapturedKnowledge{}, 409, errors.New("Multiple projects match that name; specify which project")
			}
			if len(scope.Projects) == 1 && !scope.Ambiguous {
				projectID = scope.Projects[0].ID
				if err = tx.QueryRow(ctx, `SELECT name,identifier FROM entities WHERE owner=$1 AND id=$2::uuid`, owner, projectID).
					Scan(&projectLabel, &projectIdentifier); err != nil {
					return CapturedKnowledge{}, 500, err
				}
			} else if ProjectNameRE.MatchString(in.Project) {
				projectLabel = in.Project
				projectIdentifier = strings.ToLower(in.Project)
				kind := "project"
				if core.ValidRepo(in.Project) {
					kind = "repository"
				}
				if err = tx.QueryRow(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,$2,$3,$4)
 ON CONFLICT(owner,kind,identifier) DO UPDATE SET name=entities.name RETURNING id::text,name,identifier`,
					owner, kind, projectIdentifier, projectLabel).Scan(&projectID, &projectLabel, &projectIdentifier); err != nil {
					return CapturedKnowledge{}, 500, err
				}
			} else {
				return CapturedKnowledge{}, 400, errors.New("Enter a valid project name")
			}
		}
	}

	var factType string
	if in.Kind == "decision" {
		factType = "decision"
	}

	var out CapturedKnowledge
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
				return CapturedKnowledge{}, 500, commitErr
			}
			return out, 200, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return CapturedKnowledge{}, 500, err
		}
	}

	if _, err = tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'continuum','Continuum','paused') ON CONFLICT(owner,provider) DO NOTHING`, owner); err != nil {
		return CapturedKnowledge{}, 500, err
	}
	var connID string
	if err = tx.QueryRow(ctx, `SELECT id::text FROM connections WHERE owner=$1 AND provider='continuum'`, owner).Scan(&connID); err != nil {
		return CapturedKnowledge{}, 500, err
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
	contentHash := core.Digest([]byte(sourceKind + "\x00" + title + "\x00" + in.Statement + "\x00" + string(metaRaw)))
	var srcID, srcURL string
	if err = tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3||':'||id::text,$4,$5,$6,'/?view=memory&source='||id::text,$7,$8::jsonb,$9
 FROM (SELECT gen_random_uuid() id) fresh RETURNING id::text,url`,
		owner, connID, origin, sourceKind, title, in.Statement, now, metaRaw, contentHash).Scan(&srcID, &srcURL); err != nil {
		return CapturedKnowledge{}, 500, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO source_events(owner,source,content_hash) VALUES($1,$2,$3)`, owner, srcID, contentHash); err != nil {
		return CapturedKnowledge{}, 500, err
	}
	if projectID != "" {
		if _, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'confirmed') ON CONFLICT DO NOTHING`,
			owner, srcID, projectID); err != nil {
			return CapturedKnowledge{}, 500, err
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
		if DatabaseTopicRE.MatchString(in.Statement) {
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
		return CapturedKnowledge{}, 500, err
	}
	if err = tx.Commit(ctx); err != nil {
		return CapturedKnowledge{}, 500, err
	}
	out.ProjectID, out.ProjectName = projectID, projectLabel
	s.EmbedCapturedSource(ctx, owner, srcID, contentHash, title+" "+in.Statement)
	return out, 200, nil
}

func (s *Service) EmbedCapturedSource(ctx context.Context, owner, sourceID, contentHash, text string) {
	cfg, err := s.deps.LoadSettings(ctx, owner)
	if err != nil {
		return
	}
	model := "demo-hash-v1"
	vector := DemoVector(text)
	if cfg.EmbeddingModel != "" {
		embedCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		id, idErr := s.deps.LocalModelIdentity(embedCtx, cfg.EmbeddingModel)
		if idErr != nil {
			return
		}
		v, vecErr := s.deps.Embedding(embedCtx, cfg.EmbeddingModel, text)
		if vecErr != nil {
			return
		}
		model, vector = id, v
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if StoreVector(ctx, tx, owner, sourceID, contentHash, model, vector) == nil {
		_ = tx.Commit(ctx)
	}
}

func (s *Service) CreatePreference(w http.ResponseWriter, r *http.Request, owner string) {
	var p struct {
		Statement string `json:"statement"`
		Title     string `json:"title,omitempty"`
		Category  string `json:"category,omitempty"`
		Kind      string `json:"kind,omitempty"`
		Project   string `json:"project,omitempty"`
	}
	if !core.Decode(w, r, &p) {
		return
	}
	if strings.TrimSpace(p.Statement) == "" || len(p.Statement) > MaxKnowledgeStatementBytes {
		core.Fail(w, 400, "Enter a preference or note")
		return
	}
	out, status, err := s.CaptureUserKnowledge(r.Context(), owner, KnowledgeCaptureInput{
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
			core.Internal(w, err)
			return
		}
		core.Fail(w, status, err.Error())
		return
	}
	core.Encode(w, 200, out.Raw)
}

func (s *Service) CorrectMemory(w http.ResponseWriter, r *http.Request, owner, id string) {
	var p struct{ Statement string }
	if !core.Decode(w, r, &p) {
		return
	}
	if strings.TrimSpace(p.Statement) == "" || len(p.Statement) > 3000 {
		core.Fail(w, 400, "Enter a corrected statement")
		return
	}
	ctx := r.Context()
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Record not found")
		return
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := core.LockOwner(ctx, tx, owner); err != nil {
		core.Internal(w, err)
		return
	}
	var newID string
	var result json.RawMessage
	err = tx.QueryRow(ctx, `WITH old AS(UPDATE memories SET invalidated_at=now() WHERE owner=$1 AND id=$2 AND invalidated_at IS NULL RETURNING *),
 inserted AS(INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at,owner_superseded_by)
 SELECT owner,source,category,$3,'user',1,'correction',content_hash,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at,owner_superseded_by FROM old RETURNING *)
 SELECT id, to_jsonb(inserted)-'owner' FROM inserted`, owner, id, p.Statement).Scan(&newID, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		core.Fail(w, 404, "Record not found")
		return
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE memories SET superseded_by=$3 WHERE owner=$1 AND id=$2`, owner, id, newID); err != nil {
		core.Internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE memories SET owner_superseded_by=$3 WHERE owner=$1 AND owner_superseded_by=$2`, owner, id, newID); err != nil {
		core.Internal(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, result)
}

func ForgetMemoryTx(ctx context.Context, tx pgx.Tx, owner, id string) (int64, error) {
	if !core.UUIDRE.MatchString(id) {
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
			if err = Prune(ctx, tx, owner); err != nil {
				return 0, err
			}
		}
	}
	return count, nil
}

func (s *Service) DeleteMemory(w http.ResponseWriter, r *http.Request, owner, id string) {
	ctx := r.Context()
	if !core.UUIDRE.MatchString(id) {
		core.Fail(w, 404, "Record not found")
		return
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := core.LockOwner(ctx, tx, owner); err != nil {
		core.Internal(w, err)
		return
	}
	count, err := ForgetMemoryTx(ctx, tx, owner, id)
	if err != nil {
		core.Internal(w, err)
		return
	}
	if count == 0 {
		core.Fail(w, 404, "Record not found")
		return
	}
	if err = tx.Commit(ctx); err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, count)
}

func (s *Service) DeleteSource(w http.ResponseWriter, r *http.Request, owner, id string) {
	ctx := r.Context()
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		core.Internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = core.LockOwner(ctx, tx, owner); err != nil {
		core.Internal(w, err)
		return
	}
	var active bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE owner=$1 AND source=$2 AND state='executing')`, owner, id).Scan(&active); err != nil {
		core.Internal(w, err)
		return
	}
	if active {
		core.Fail(w, 409, "An action using this source is executing")
		return
	}
	if _, err = tx.Exec(ctx, `DELETE FROM workflows WHERE owner=$1 AND source=$2`, owner, id); err != nil {
		core.Internal(w, err)
		return
	}
	if _, err = tx.Exec(ctx, `DELETE FROM runs WHERE owner=$1 AND source=$2`, owner, id); err != nil {
		core.Internal(w, err)
		return
	}
	tag, err := tx.Exec(ctx, `UPDATE sources SET suppressed=true,title='',body='',url='',metadata='{}',content_hash='',prior_schedule='',schedule_changed_at=NULL WHERE owner=$1 AND id=$2`, owner, id)
	if err == nil && tag.RowsAffected() == 0 {
		core.Fail(w, 404, "Source not found")
		return
	}
	for _, table := range []string{"task_evidence", "source_entities", "embeddings", "memories", "source_events"} {
		if err != nil {
			break
		}
		_, err = tx.Exec(ctx, "DELETE FROM "+table+" WHERE owner=$1 AND source=$2", owner, id)
	}
	if err == nil {
		err = Prune(ctx, tx, owner)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		core.Internal(w, err)
		return
	}
	core.Encode(w, 200, true)
}
