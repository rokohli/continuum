package memory

import (
	"context"
	"slices"
	"strings"
	"time"

	"continuum/internal/core"

	"github.com/jackc/pgx/v5"
)

type entityAlias struct {
	entity SearchEntity
	label  string
	method string
}

func (s *Service) ResolveSearchContext(ctx context.Context, owner, question, selected, recent string) (SearchContext, error) {
	return ResolveSearchContext(ctx, s.deps.DB, owner, question, selected, recent)
}

func ResolveSearchContext(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, owner, question, selected, recent string) (SearchContext, error) {
	rows, err := db.Query(ctx, `WITH scoped_entities AS MATERIALIZED (
 SELECT e.id,e.name,e.identifier,e.kind FROM entities e
 WHERE e.owner=$1 AND (e.id::text=$2 OR e.kind IN ('project','repository') AND EXISTS(
  SELECT 1 FROM source_entities x JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
  WHERE (x.owner,x.entity)=(e.owner,e.id) AND NOT s.suppressed AND `+core.ActiveRelationship+`))
), entity_aliases AS (
 SELECT x.entity,s.body,s.id::text AS source,
  row_number() OVER (PARTITION BY x.entity ORDER BY s.id) AS rn
 FROM scoped_entities e
 JOIN source_entities x ON (x.owner,x.entity)=($1,e.id)
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE s.owner=$1 AND NOT s.suppressed AND `+core.ActiveRelationship+`
  AND (x.relationship='confirmed' OR s.metadata->>'Role'='user')
  AND s.body ~* '(^|\n)[[:blank:]]*(alias|formerly):'
)
SELECT e.id::text,e.name,e.identifier,e.kind,a.body,a.source
FROM scoped_entities e
LEFT JOIN entity_aliases a ON a.entity=e.id AND a.rn<=20
ORDER BY e.id,a.source`, owner, selected)
	if err != nil {
		return SearchContext{}, err
	}
	defer rows.Close()
	aliases := []entityAlias{}
	entities := map[string]SearchEntity{}
	projects := map[string]SearchEntity{}
	for rows.Next() {
		var e SearchEntity
		var identifier, kind string
		var body, source *string
		if err = rows.Scan(&e.ID, &e.Name, &identifier, &kind, &body, &source); err != nil {
			return SearchContext{}, err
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
			for _, line := range ImportEvidenceLines(*body) {
				prefix, label, ok := strings.Cut(line, ":")
				label = strings.TrimSpace(label)
				if ok && (strings.EqualFold(prefix, "alias") || strings.EqualFold(prefix, "formerly")) && ProjectNameRE.MatchString(label) {
					e.Source = *source
					aliases = append(aliases, entityAlias{e, label, "documented_alias"})
				}
			}
		}
	}
	if err = rows.Err(); err != nil {
		return SearchContext{}, err
	}
	scope := matchSearchEntities(question, aliases)
	scope.catalog = projects
	if selected != "" {
		e := entities[selected]
		e.ID = selected
		containsSelected := slices.ContainsFunc(scope.Projects, func(p SearchEntity) bool { return p.ID == selected })
		conflict := len(scope.Projects) > 0 && (!containsSelected || len(scope.Projects) > 1 && !scope.Ambiguous)
		scope.Projects, scope.Method, scope.Ambiguous = []SearchEntity{e}, "explicit", conflict
		for _, alias := range aliases {
			if alias.entity.ID == selected {
				scope.terms = append(scope.terms, Tokens(alias.label)...)
			}
		}
	} else if len(scope.Projects) == 0 && recent != "" {
		// Earlier context is a suggestion. A short follow-up can have changed subjects.
		normalized := " " + strings.Join(Tokens(question), " ") + " "
		if e, ok := entities[recent]; ok && (strings.Contains(normalized, " this project ") || strings.Contains(normalized, " that project ")) {
			scope.Method, scope.Projects, scope.Ambiguous = "recent_context", []SearchEntity{e}, true
		}
	}
	return scope, nil
}

func Tokens(s string) []string {
	return WordsRE.FindAllString(strings.ToLower(s), -1)
}

func matchSearchEntities(question string, aliases []entityAlias) SearchContext {
	type occurrence struct {
		entityAlias
		start, end int
	}
	terms := Tokens(question)
	matches := []occurrence{}
	for _, alias := range aliases {
		name := Tokens(alias.label)
		if len(name) == 0 {
			continue
		}
		for i := 0; i+len(name) <= len(terms); i++ {
			if slices.Equal(terms[i:i+len(name)], name) {
				matches = append(matches, occurrence{alias, i, i + len(name)})
			}
		}
	}
	scope := SearchContext{Method: "unresolved"}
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
		if !slices.ContainsFunc(scope.Projects, func(e SearchEntity) bool { return e.ID == hit.entity.ID }) {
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

func ScanSearchResult(row pgx.CollectableRow) (SearchResult, error) {
	var s SearchResult
	err := row.Scan(&s.ID, &s.Title, &s.Body, &s.URL, &s.Kind, &s.Provider, &s.At, &s.Role, &s.State, &s.ProjectTags, &s.ProjectIDs, &s.RawBody, &s.Correction, &s.Decisions, &s.Version)
	return s, err
}

// InferFromEvidence can suggest context for an unnamed question without narrowing retrieval.
func (s *SearchContext) InferFromEvidence(question string, citations []SearchResult) {
	if s.Method != "unresolved" || !DecisionIntentRE.MatchString(question) && !strings.Contains(strings.ToLower(question), " project") {
		return
	}
	var common []string
	for _, citation := range citations {
		if !slices.ContainsFunc(citation.Evidence, func(span EvidenceSpan) bool { return span.Category == "direct" || span.Category == "conflicting" }) {
			continue
		}
		var ids []string
		for _, id := range citation.ProjectTags {
			if _, ok := s.catalog[id]; ok {
				ids = append(ids, id)
				if !slices.ContainsFunc(s.Projects, func(e SearchEntity) bool { return e.ID == id }) {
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
		s.Projects = slices.DeleteFunc(s.Projects, func(e SearchEntity) bool { return e.ID != common[0] })
		s.Method = "evidence_association"
	} else if len(s.Projects) > 0 {
		s.Method = "evidence_candidates"
		s.Ambiguous = len(common) == 0 && !SourceComparisonRE.MatchString(strings.ToLower(question))
	}
}

func DisambiguateScopeByWindow(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, owner string, scope *SearchContext, from, to *time.Time) error {
	if !scope.Ambiguous || scope.Method != "ambiguous" || len(scope.Projects) < 2 || (from == nil && to == nil) {
		return nil
	}
	rows, err := db.Query(ctx, `SELECT DISTINCT x.entity::text
 FROM source_entities x
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE x.owner=$1 AND x.entity::text=ANY($2::text[]) AND NOT s.suppressed AND `+core.ActiveRelationship+`
 AND (
   EXISTS(SELECT 1 FROM memories m WHERE (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL
     AND m.fact_at IS NOT NULL AND ($3::timestamptz IS NULL OR m.fact_at>=$3) AND ($4::timestamptz IS NULL OR m.fact_at<$4))
   OR ((s.kind NOT IN ('ai_conversation','ai_summary') OR s.metadata->>'Created' IS NOT NULL)
     AND ($3::timestamptz IS NULL OR s.occurred_at>=$3) AND ($4::timestamptz IS NULL OR s.occurred_at<$4))
 )`, owner, scope.IDs(), from, to)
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
		scope.Projects = slices.DeleteFunc(scope.Projects, func(e SearchEntity) bool { return e.ID != matched[0] })
		scope.Ambiguous = false
		scope.Method = "temporal_disambiguation"
	}
	return nil
}
