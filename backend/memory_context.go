package main

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type searchEntity struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Match  string `json:"match,omitempty"`
	Source string `json:"source,omitempty"`
}

type searchContext struct {
	Method    string         `json:"method"`
	Projects  []searchEntity `json:"projects,omitempty"`
	Ambiguous bool           `json:"ambiguous,omitempty"`
	terms     []string
	catalog   map[string]searchEntity
}

type entityAlias struct {
	entity searchEntity
	label  string
	method string
}

func (a *app) resolveSearchContext(ctx context.Context, owner, question, selected, recent string) (searchContext, error) {
	return resolveSearchContext(ctx, a.db, owner, question, selected, recent)
}

func resolveSearchContext(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, owner, question, selected, recent string) (searchContext, error) {
	rows, err := db.Query(ctx, `WITH scoped_entities AS MATERIALIZED (
 SELECT e.id,e.name,e.identifier,e.kind FROM entities e
 WHERE e.owner=$1 AND (e.id::text=$2 OR e.kind IN ('project','repository') AND EXISTS(
  SELECT 1 FROM source_entities x JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
  WHERE (x.owner,x.entity)=(e.owner,e.id) AND NOT s.suppressed AND `+activeRelationship+`))
), entity_aliases AS (
 SELECT x.entity,s.body,s.id::text AS source,
  row_number() OVER (PARTITION BY x.entity ORDER BY s.id) AS rn
 FROM scoped_entities e
 JOIN source_entities x ON (x.owner,x.entity)=($1,e.id)
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE s.owner=$1 AND NOT s.suppressed AND `+activeRelationship+`
  AND (x.relationship='confirmed' OR s.metadata->>'Role'='user')
  AND s.body ~* '(^|\n)[[:blank:]]*(alias|formerly):'
)
SELECT e.id::text,e.name,e.identifier,e.kind,a.body,a.source
FROM scoped_entities e
LEFT JOIN entity_aliases a ON a.entity=e.id AND a.rn<=20
ORDER BY e.id,a.source`, owner, selected)
	if err != nil {
		return searchContext{}, err
	}
	defer rows.Close()
	aliases := []entityAlias{}
	entities := map[string]searchEntity{}
	projects := map[string]searchEntity{}
	for rows.Next() {
		var e searchEntity
		var identifier, kind string
		var body, source *string
		if err = rows.Scan(&e.ID, &e.Name, &identifier, &kind, &body, &source); err != nil {
			return searchContext{}, err
		}
		if _, found := entities[e.ID]; !found {
			entities[e.ID] = e
			if kind == "project" || kind == "repository" {
				projects[e.ID] = e
			}
			aliases = append(aliases, entityAlias{e, e.Name, "name"})
			if identifier != strings.ToLower(e.Name) {
				aliases = append(aliases, entityAlias{e, identifier, "identifier"})
			}
			if kind == "repository" {
				if _, slug, ok := strings.Cut(identifier, "/"); ok {
					aliases = append(aliases, entityAlias{e, slug, "repository_alias"})
				}
			}
		}
		if body != nil {
			for _, line := range importEvidenceLines(*body) {
				prefix, label, ok := strings.Cut(line, ":")
				label = strings.TrimSpace(label)
				if ok && (strings.EqualFold(prefix, "alias") || strings.EqualFold(prefix, "formerly")) && projectName.MatchString(label) {
					e.Source = *source
					aliases = append(aliases, entityAlias{e, label, "documented_alias"})
				}
			}
		}
	}
	if err = rows.Err(); err != nil {
		return searchContext{}, err
	}
	scope := matchSearchEntities(question, aliases)
	scope.catalog = projects
	if selected != "" {
		e := entities[selected]
		e.ID = selected
		containsSelected := slices.ContainsFunc(scope.Projects, func(p searchEntity) bool { return p.ID == selected })
		conflict := len(scope.Projects) > 0 && (!containsSelected || len(scope.Projects) > 1 && !scope.Ambiguous)
		scope.Projects, scope.Method, scope.Ambiguous = []searchEntity{e}, "explicit", conflict
		for _, alias := range aliases {
			if alias.entity.ID == selected {
				scope.terms = append(scope.terms, tokens(alias.label)...)
			}
		}
	} else if len(scope.Projects) == 0 && recent != "" {
		// Earlier context is a suggestion. A short follow-up can have changed subjects.
		normalized := " " + strings.Join(tokens(question), " ") + " "
		if e, ok := entities[recent]; ok && (strings.Contains(normalized, " this project ") || strings.Contains(normalized, " that project ")) {
			scope.Method, scope.Projects, scope.Ambiguous = "recent_context", []searchEntity{e}, true
		}
	}
	return scope, nil
}

func tokens(s string) []string {
	return words.FindAllString(strings.ToLower(s), -1)
}

func matchSearchEntities(question string, aliases []entityAlias) searchContext {
	type occurrence struct {
		entityAlias
		start, end int
	}
	terms := tokens(question)
	matches := []occurrence{}
	for _, alias := range aliases {
		name := tokens(alias.label)
		if len(name) == 0 {
			continue
		}
		for i := 0; i+len(name) <= len(terms); i++ {
			if slices.Equal(terms[i:i+len(name)], name) {
				matches = append(matches, occurrence{alias, i, i + len(name)})
			}
		}
	}
	scope := searchContext{Method: "unresolved"}
	spans := map[[2]int]string{}
	for _, hit := range matches {
		if slices.ContainsFunc(matches, func(other occurrence) bool {
			return other.start <= hit.start && other.end >= hit.end && other.end-other.start > hit.end-hit.start
		}) {
			continue
		}
		span := [2]int{hit.start, hit.end}
		if previous := spans[span]; previous != "" && previous != hit.entity.ID {
			scope.Ambiguous = true
		}
		spans[span] = hit.entity.ID
		scope.terms = append(scope.terms, terms[hit.start:hit.end]...)
		if !slices.ContainsFunc(scope.Projects, func(e searchEntity) bool { return e.ID == hit.entity.ID }) {
			e := hit.entity
			e.Match = hit.label
			scope.Projects = append(scope.Projects, e)
			scope.Method = hit.method
		}
	}
	if scope.Ambiguous {
		scope.Method = "ambiguous"
	} else if len(scope.Projects) > 1 {
		scope.Method = "multiple"
	}
	return scope
}

func (s searchContext) ids() []string {
	ids := make([]string, 0, len(s.Projects))
	for _, e := range s.Projects {
		ids = append(ids, e.ID)
	}
	return ids
}

func scanSearchResult(row pgx.CollectableRow) (searchResult, error) {
	var s searchResult
	err := row.Scan(&s.ID, &s.Title, &s.Body, &s.URL, &s.Kind, &s.Provider, &s.At, &s.role, &s.state, &s.projects, &s.projectIDs, &s.rawBody, &s.correction, &s.decisions, &s.version)
	return s, err
}

// Linked evidence can suggest context for an unnamed question without narrowing retrieval.
func (s *searchContext) inferFromEvidence(question string, citations []searchResult) {
	if s.Method != "unresolved" || !decisionIntent.MatchString(question) && !strings.Contains(strings.ToLower(question), " project") {
		return
	}
	var common []string
	for _, citation := range citations {
		if !slices.ContainsFunc(citation.Evidence, func(span evidenceSpan) bool { return span.Category == "direct" || span.Category == "conflicting" }) {
			continue
		}
		var ids []string
		for _, id := range citation.projects {
			if _, ok := s.catalog[id]; ok {
				ids = append(ids, id)
				if !slices.ContainsFunc(s.Projects, func(e searchEntity) bool { return e.ID == id }) {
					e := s.catalog[id]
					e.Source = citation.ID
					s.Projects = append(s.Projects, e)
				}
			}
		}
		if len(ids) > 0 {
			if common == nil {
				common = ids
			} else {
				common = slices.DeleteFunc(common, func(id string) bool { return !slices.Contains(ids, id) })
			}
		}
	}
	if len(common) == 1 {
		s.Projects = slices.DeleteFunc(s.Projects, func(e searchEntity) bool { return e.ID != common[0] })
		s.Method = "evidence_association"
	} else if len(s.Projects) > 0 {
		s.Method = "evidence_candidates"
		s.Ambiguous = len(common) == 0 && !sourceComparison.MatchString(strings.ToLower(question))
	}
}

func disambiguateScopeByWindow(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, owner string, scope *searchContext, from, to *time.Time) error {
	if !scope.Ambiguous || scope.Method != "ambiguous" || len(scope.Projects) < 2 || (from == nil && to == nil) {
		return nil
	}
	rows, err := db.Query(ctx, `SELECT DISTINCT x.entity::text
 FROM source_entities x
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE x.owner=$1 AND x.entity::text=ANY($2::text[]) AND NOT s.suppressed AND `+activeRelationship+`
 AND (
   EXISTS(SELECT 1 FROM memories m WHERE (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL
     AND m.fact_at IS NOT NULL AND ($3::timestamptz IS NULL OR m.fact_at>=$3) AND ($4::timestamptz IS NULL OR m.fact_at<$4))
   OR ((s.kind NOT IN ('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL)
     AND ($3::timestamptz IS NULL OR s.occurred_at>=$3) AND ($4::timestamptz IS NULL OR s.occurred_at<$4))
 )`, owner, scope.ids(), from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	matched := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		matched = append(matched, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(matched) == 1 {
		scope.Projects = slices.DeleteFunc(scope.Projects, func(e searchEntity) bool { return e.ID != matched[0] })
		scope.Ambiguous = false
		scope.Method = "temporal_disambiguation"
	}
	return nil
}
