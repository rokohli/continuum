package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

func codingOwner(owner string) bool { return owner == os.Getenv("CODING_OWNER_ID") }

func codingSpool() string { return os.Getenv("CODING_SPOOL") }
func codingRepos() []string {
	raw := strings.TrimSpace(os.Getenv("CODING_REPOSITORIES"))
	if raw == "" || raw == "*" {
		registry := loadCodingRegistry()
		repos := make([]string, 0, len(registry.Repositories))
		for repo := range registry.Repositories {
			repo = strings.ToLower(strings.TrimSpace(repo))
			if validRepo(repo) {
				repos = append(repos, repo)
			}
		}
		slices.Sort(repos)
		return repos
	}
	repos := []string{}
	for _, repo := range strings.Split(raw, ",") {
		repo = strings.ToLower(strings.TrimSpace(repo))
		if validRepo(repo) {
			repos = append(repos, repo)
		}
	}
	return repos
}
func allowedCodingRepo(repo string) bool { return containsFold(codingRepos(), repo) }

type codingRunnerProvider struct {
	Agent          string   `json:"agent"`
	Model          string   `json:"model"`
	WireModel      string   `json:"wireModel,omitempty"`
	Intents        []string `json:"intents"`
	Experimental   bool     `json:"experimental,omitempty"`
	QuotaRemaining *int64   `json:"quotaRemaining"`
}

type codingRegistry struct {
	UpdatedAt    time.Time              `json:"updatedAt"`
	Repositories map[string]string      `json:"repositories"`
	Providers    []codingRunnerProvider `json:"providers"`
}

var codingModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:./_-]{0,159}$`)

func sealedCodingSnapshot(base, agent, model, wireModel string) bool {
	return shaRE.MatchString(base) && codingProvider(agent) && codingModelName.MatchString(model) &&
		(agent != "antigravity" || codingModelName.MatchString(wireModel))
}

func sealedCodingApplySnapshot(p action) bool {
	return validRepo(p.Repository) && uuidRE.MatchString(p.SourceRunID) && shaRE.MatchString(p.Base) &&
		sha256RE.MatchString(p.ArtifactDigest) && p.ArtifactBytes > 0 && p.ArtifactBytes < 500000 && len(p.ArtifactFiles) > 0
}

type codingArtifact struct {
	Kind          string   `json:"kind"`
	RunID         string   `json:"runId,omitempty"`
	Repository    string   `json:"repository,omitempty"`
	Base          string   `json:"base,omitempty"`
	Status        string   `json:"status"`
	Digest        string   `json:"digest,omitempty"`
	Bytes         int      `json:"bytes"`
	Files         []string `json:"files,omitempty"`
	OmittedReason string   `json:"omittedReason,omitempty"`
}

var patchHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

func unquoteGitPath(raw string) (string, bool) {
	if !strings.HasPrefix(raw, `"`) {
		return raw, true
	}
	if len(raw) < 2 || !strings.HasSuffix(raw, `"`) {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	out := make([]byte, 0, len(inner))
	escapes := map[byte]byte{'a': '\a', 'b': '\b', 't': '\t', 'n': '\n', 'v': '\v', 'f': '\f', 'r': '\r', '"': '"', '\\': '\\'}
	for i := 0; i < len(inner); i++ {
		if inner[i] != '\\' {
			out = append(out, inner[i])
			continue
		}
		i++
		if i >= len(inner) {
			return "", false
		}
		if b, ok := escapes[inner[i]]; ok {
			out = append(out, b)
		} else if i+3 <= len(inner) {
			v, err := strconv.ParseUint(inner[i:i+3], 8, 8)
			if err != nil {
				return "", false
			}
			out = append(out, byte(v))
			i += 2
		} else {
			return "", false
		}
	}
	if !utf8.Valid(out) {
		return "", false
	}
	return string(out), true
}

func parseDiffGitPaths(rest string) (string, string, bool) {
	aPrefixes := []string{"a/baseline/", "a/base/", "a/workspace/", "a/work/"}
	bPrefixes := []string{"b/workspace/", "b/work/", "b/baseline/", "b/base/"}
	if strings.HasPrefix(rest, `"`) {
		end := 1
		for end < len(rest) {
			if rest[end] == '\\' {
				end += 2
				continue
			}
			if rest[end] == '"' {
				break
			}
			end++
		}
		if end >= len(rest)-2 || rest[end] != '"' || rest[end+1] != ' ' {
			return "", "", false
		}
		return rest[:end+1], rest[end+2:], true
	}
	for _, aPrefix := range aPrefixes {
		if !strings.HasPrefix(rest, aPrefix) {
			continue
		}
		var fallback [2]string
		hasFallback := false
		for i := len(aPrefix); i < len(rest)-1; i++ {
			if rest[i] != ' ' {
				continue
			}
			rightRaw := rest[i+1:]
			rightDecoded, ok := unquoteGitPath(rightRaw)
			if !ok {
				continue
			}
			for _, bPrefix := range bPrefixes {
				if !strings.HasPrefix(rightDecoded, bPrefix) {
					continue
				}
				leftRaw := rest[:i]
				if leftRaw[len(aPrefix):] == rightDecoded[len(bPrefix):] {
					return leftRaw, rightRaw, true
				}
				if !hasFallback {
					fallback = [2]string{leftRaw, rightRaw}
					hasFallback = true
				}
				break
			}
		}
		if hasFallback {
			return fallback[0], fallback[1], true
		}
		break
	}
	quotedMid := strings.Index(rest, ` "b/`)
	plainMid := strings.Index(rest, " b/")
	mid := plainMid
	if quotedMid > 0 && (plainMid < 0 || quotedMid < plainMid) {
		mid = quotedMid
	}
	if mid <= 0 {
		return "", "", false
	}
	return rest[:mid], rest[mid+1:], true
}

func patchFilesFromDiff(diff string) []string {
	var files []string
	add := func(raw string, prefixes []string) {
		decoded, ok := unquoteGitPath(raw)
		if !ok || decoded == "" || strings.ContainsAny(decoded, "\x00\r\n") {
			return
		}
		for _, p := range prefixes {
			if rel, ok := strings.CutPrefix(decoded, p); ok {
				if rel != "" && !slices.Contains(files, rel) {
					files = append(files, rel)
				}
				return
			}
		}
	}
	aPrefixes := []string{"a/baseline/", "a/base/", "a/workspace/", "a/work/"}
	bPrefixes := []string{"b/workspace/", "b/work/", "b/baseline/", "b/base/"}
	oldRemaining, newRemaining := 0, 0
	inBinary := false
	for _, line := range strings.Split(diff, "\n") {
		if inBinary {
			if !strings.HasPrefix(line, "diff --git ") {
				continue
			}
			inBinary = false
		}
		if oldRemaining > 0 || newRemaining > 0 {
			switch {
			case strings.HasPrefix(line, "-"):
				oldRemaining = max(0, oldRemaining-1)
			case strings.HasPrefix(line, "+"):
				newRemaining = max(0, newRemaining-1)
			case line == "" || strings.HasPrefix(line, " "):
				oldRemaining = max(0, oldRemaining-1)
				newRemaining = max(0, newRemaining-1)
			}
			continue
		}
		if m := patchHunkHeader.FindStringSubmatch(line); m != nil {
			oldCount := 1
			if m[2] != "" {
				fmt.Sscan(m[2], &oldCount)
			}
			newCount := 1
			if m[4] != "" {
				fmt.Sscan(m[4], &newCount)
			}
			oldRemaining, newRemaining = oldCount, newCount
			continue
		}
		if line == "GIT binary patch" {
			inBinary = true
			continue
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			if left, right, ok := parseDiffGitPaths(strings.TrimPrefix(line, "diff --git ")); ok {
				add(left, aPrefixes)
				add(right, bPrefixes)
			}
		case strings.HasPrefix(line, "--- ") && line != "--- /dev/null":
			add(strings.TrimSuffix(strings.TrimPrefix(line, "--- "), "\t"), aPrefixes)
		case strings.HasPrefix(line, "+++ ") && line != "+++ /dev/null":
			add(strings.TrimSuffix(strings.TrimPrefix(line, "+++ "), "\t"), bPrefixes)
		case strings.HasPrefix(line, "rename from ") || strings.HasPrefix(line, "copy from "):
			if idx := strings.Index(line, "from "); idx >= 0 {
				if p, ok := unquoteGitPath(line[idx+5:]); ok {
					add("a/"+p, aPrefixes)
				}
			}
		case strings.HasPrefix(line, "rename to ") || strings.HasPrefix(line, "copy to "):
			if idx := strings.Index(line, "to "); idx >= 0 {
				if p, ok := unquoteGitPath(line[idx+3:]); ok {
					add("b/"+p, bPrefixes)
				}
			}
		}
	}
	return files
}

func verifyCodingOutcomeArtifact(runID, repo, expectedBase string, result map[string]any) (codingArtifact, string, error) {
	diff, hasDiff := result["diff"].(string)
	if hasDiff && len(diff) >= 500000 {
		return codingArtifact{}, "", errors.New("Coding patch exceeds the size limit")
	}
	files := stringFieldList(result["files"], max(300, len(diff)))
	if rawArtifact, ok := result["artifact"]; ok && rawArtifact != nil {
		encoded, err := json.Marshal(rawArtifact)
		if err != nil {
			return codingArtifact{}, "", errors.New("Invalid runner artifact manifest")
		}
		var art codingArtifact
		if err := json.Unmarshal(encoded, &art); err != nil || art.Kind != "patch" {
			return codingArtifact{}, "", errors.New("Invalid runner artifact manifest")
		}
		switch art.Status {
		case "omitted", "none":
			if hasDiff && diff != "" || art.Digest != "" {
				return codingArtifact{}, "", errors.New("Omitted or empty runner artifact cannot include patch bytes or digest")
			}
			return art, "", nil
		case "ready":
			if !hasDiff || diff == "" || !sha256RE.MatchString(art.Digest) ||
				art.Digest != digest([]byte(diff)) || art.Bytes != len(diff) ||
				(expectedBase != "" && art.Base != "" && art.Base != expectedBase) ||
				(repo != "" && art.Repository != "" && !strings.EqualFold(art.Repository, repo)) {
				return codingArtifact{}, "", errors.New("Runner artifact manifest did not match the collected patch digest or snapshot")
			}
			if len(art.Files) == 0 {
				art.Files = files
			}
			if len(art.Files) == 0 {
				art.Files = patchFilesFromDiff(diff)
			}
			return art, diff, nil
		default:
			return codingArtifact{}, "", errors.New("Invalid runner artifact status")
		}
	}
	if hasDiff && diff != "" {
		if len(files) == 0 {
			files = patchFilesFromDiff(diff)
		}
		art := codingArtifact{
			Kind: "patch", RunID: runID, Repository: repo, Base: expectedBase,
			Status: "ready", Digest: digest([]byte(diff)), Bytes: len(diff), Files: files,
		}
		result["artifact"] = art
		return art, diff, nil
	}
	if omitted, _ := result["patchUnavailable"].(string); omitted != "" {
		art := codingArtifact{
			Kind: "patch", RunID: runID, Repository: repo, Base: expectedBase,
			Status: "omitted", OmittedReason: omitted, Files: files,
		}
		result["artifact"] = art
		return art, "", nil
	}
	art := codingArtifact{Kind: "patch", RunID: runID, Repository: repo, Base: expectedBase, Status: "none"}
	result["artifact"] = art
	return art, "", nil
}

func (a *app) loadVerifiedCodingArtifact(ctx context.Context, owner, sourceRunID, expectedRepo string) (string, string, string, codingArtifact, []string, error) {
	if !uuidRE.MatchString(sourceRunID) {
		return "", "", "", codingArtifact{}, nil, errors.New("Specify a valid source coding run")
	}
	var repo, base string
	var rawOutcome []byte
	err := a.db.QueryRow(ctx, `SELECT coalesce(payload->>'repository',''),coalesce(nullif(outcome->>'base',''),payload->>'base',''),outcome
 FROM runs WHERE owner=$1 AND id=$2 AND tool='coding.run' AND state='observed'`, owner, sourceRunID).Scan(&repo, &base, &rawOutcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", codingArtifact{}, nil, errors.New("Referenced coding run was not found or has no observed report")
	}
	if err != nil {
		return "", "", "", codingArtifact{}, nil, err
	}
	if expectedRepo != "" && !strings.EqualFold(repo, expectedRepo) {
		return "", "", "", codingArtifact{}, nil, errors.New("Referenced coding artifact belongs to a different repository")
	}
	var outcome map[string]any
	if err := json.Unmarshal(rawOutcome, &outcome); err != nil {
		return "", "", "", codingArtifact{}, nil, errors.New("Referenced coding run outcome is unreadable")
	}
	art, diff, err := verifyCodingOutcomeArtifact(sourceRunID, repo, base, outcome)
	if err != nil {
		return "", "", "", codingArtifact{}, nil, err
	}
	if art.Status != "ready" || diff == "" {
		return "", "", "", codingArtifact{}, nil, errors.New("The referenced coding artifact is unavailable or was omitted")
	}
	if art.Base != "" {
		base = art.Base
	}
	tests := append(stringFieldList(outcome["tests"], 10), stringFieldList(outcome["commands"], 10)...)
	return repo, base, diff, art, tests, nil
}

func loadCodingRegistry() codingRegistry {
	path := env("CODING_REGISTRY", filepath.Join(codingSpool(), "registry", "status.json"))
	f, err := os.Open(path)
	if err != nil {
		return codingRegistry{}
	}
	defer f.Close()
	b, err := readBounded(f, 32<<10)
	var registry codingRegistry
	now := time.Now()
	if err != nil || json.Unmarshal(b, &registry) != nil || registry.UpdatedAt.After(now.Add(5*time.Second)) ||
		now.Sub(registry.UpdatedAt) > 2*time.Minute {
		return codingRegistry{}
	}
	return registry
}

func bindCodingSnapshot(p *action, registry codingRegistry, history map[[2]string]codingProviderStatus) error {
	if registry.UpdatedAt.IsZero() {
		return errors.New("Start the isolated coding runner to prepare a live run")
	}
	current := registry.Repositories[p.Repository]
	if !shaRE.MatchString(current) {
		return errors.New("The runner has no commit for this repository")
	}
	if p.Base == "" {
		p.Base = current
	}
	var candidates []codingProviderStatus
	providers := map[string]codingRunnerProvider{}
	for _, provider := range registry.Providers {
		if !codingProvider(provider.Agent) || !codingModelName.MatchString(provider.Model) || providers[provider.Agent].Agent != "" ||
			provider.Agent == "antigravity" && !codingModelName.MatchString(provider.WireModel) ||
			p.Agent == "auto" && (provider.Experimental || provider.Agent == "grok" || provider.Agent == "antigravity") {
			continue
		}
		status := history[[2]string{provider.Agent, provider.Model}]
		status.Agent, status.Ready, status.Intents = provider.Agent, true, provider.Intents
		status.QuotaRemaining = provider.QuotaRemaining
		candidates = append(candidates, status)
		providers[provider.Agent] = provider
	}
	selected, err := chooseCodingProvider(p.Intent, p.Agent, candidates)
	if err != nil {
		return err
	}
	if p.Agent == "auto" {
		p.FallbackAgent, _ = chooseCodingFallback(p.Intent, selected, true, candidates)
		p.FallbackModel = providers[p.FallbackAgent].Model
	}
	p.Agent, p.Model, p.WireModel = selected, providers[selected].Model, providers[selected].WireModel
	return nil
}

func (a *app) codingHistory(ctx context.Context, owner, intent string) (map[[2]string]codingProviderStatus, error) {
	rows, err := a.db.Query(ctx, `WITH recent AS (
 SELECT outcome->>'provider' provider,outcome->>'model' model,state,
 (outcome->>'elapsedMs')::numeric latency,
 CASE WHEN jsonb_typeof(outcome#>'{usage,costUSD}')='number' THEN (outcome#>>'{usage,costUSD}')::numeric*100 END cost,
 CASE WHEN jsonb_typeof(outcome#>'{usage,totalTokens}')='number' THEN (outcome#>>'{usage,totalTokens}')::numeric END tokens
 FROM runs WHERE owner=$1 AND tool='coding.run' AND connection IS NULL
 AND payload->>'intent'=$2 AND state IN('observed','failed')
 AND created_at>=now()-interval '90 days'
 AND jsonb_typeof(outcome->'elapsedMs')='number'
 ORDER BY created_at DESC,id LIMIT 100
 ) SELECT provider,model,avg((state='observed')::int)::double precision,round(avg(latency))::bigint,
 CASE WHEN count(cost)=count(*) THEN avg(cost)::double precision END,
 CASE WHEN count(tokens)=count(*) AND min(tokens)>=0 AND max(tokens)<=9007199254740991 THEN round(avg(tokens))::bigint END
 FROM recent WHERE provider IS NOT NULL AND model IS NOT NULL
 GROUP BY provider,model HAVING count(*)>=3`, owner, intent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := make(map[[2]string]codingProviderStatus)
	for rows.Next() {
		var key [2]string
		var status codingProviderStatus
		if err := rows.Scan(&key[0], &key[1], &status.Reliability, &status.LatencyMS, &status.CostCents, &status.TotalTokens); err != nil {
			return nil, err
		}
		history[key] = status
	}
	return history, rows.Err()
}

func codingAgentInfo(agent string) (provider, label string, ok bool) {
	switch agent {
	case "codex":
		return "codex", "Codex", true
	case "claude", "claude-code":
		return "claude-code", "Claude Code", true
	case "grok":
		return "grok", "Grok Build", true
	case "antigravity":
		return "antigravity", "Google Antigravity", true
	default:
		return "", "", false
	}
}

func stringFieldList(raw any, limit int) []string {
	items, ok := raw.([]any)
	if !ok {
		if strs, ok := raw.([]string); ok {
			out := make([]string, 0, min(limit, len(strs)))
			for _, s := range strs {
				if s = strings.TrimSpace(s); s != "" && len(out) < limit {
					out = append(out, truncate(s, 240))
				}
			}
			return out
		}
		return nil
	}
	out := make([]string, 0, min(limit, len(items)))
	for _, item := range items {
		if len(out) >= limit {
			break
		}
		switch v := item.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				out = append(out, truncate(s, 240))
			}
		case map[string]any:
			cmd, _ := v["command"].(string)
			cmd = strings.TrimSpace(cmd)
			if cmd == "" {
				continue
			}
			if code, ok := v["exitCode"].(float64); ok {
				cmd = fmt.Sprintf("%s (exit %d)", cmd, int(code))
			}
			out = append(out, truncate(cmd, 240))
		}
	}
	return out
}

func (a *app) recordCodingRunHandoff(ctx context.Context, tx pgx.Tx, r runRecord, result map[string]any) error {
	if r.Connection != "" || r.Payload.Repository == "" || len(result) == 0 {
		return nil
	}
	summary, _ := result["summary"].(string)
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return nil
	}
	providerName, _ := result["provider"].(string)
	if providerName == "" {
		providerName = r.Payload.Agent
	}
	provider, label, ok := codingAgentInfo(providerName)
	if !ok {
		return nil
	}
	repoID := strings.ToLower(strings.TrimSpace(r.Payload.Repository))
	if !validRepo(repoID) {
		return nil
	}
	var connectionID, projectID string
	if _, err := tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,$2,$3,'paused') ON CONFLICT(owner,provider) DO NOTHING`, r.Owner, provider, label); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider=$2`, r.Owner, provider).Scan(&connectionID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'repository',$2,$3) ON CONFLICT(owner,kind,identifier) DO NOTHING`, r.Owner, repoID, r.Payload.Repository); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier=$2`, r.Owner, repoID).Scan(&projectID); err != nil {
		return err
	}

	session, _ := result["session"].(string)
	session = strings.TrimSpace(session)
	if session == "" {
		session = "coding-run-" + r.ID
	}
	model, _ := result["model"].(string)
	if model == "" {
		model = r.Payload.Model
	}
	var refs []string
	refs = append(refs, "run:"+r.ID)
	if r.Payload.Base != "" {
		refs = append(refs, "base:"+r.Payload.Base)
	}
	if model != "" {
		refs = append(refs, "model:"+model)
	}
	if art, ok := result["artifact"].(codingArtifact); ok && art.Status == "ready" && art.Digest != "" {
		refs = append(refs, fmt.Sprintf("artifact:%s (%d bytes)", art.Digest, art.Bytes))
	} else if artMap, ok := result["artifact"].(map[string]any); ok {
		if status, _ := artMap["status"].(string); status == "ready" {
			if dig, _ := artMap["digest"].(string); dig != "" {
				refs = append(refs, "artifact:"+dig)
			}
		}
	}
	title := strings.TrimSpace(strings.SplitN(r.Payload.Prompt, "\n", 2)[0])
	if title == "" {
		title = r.Payload.Repository + " " + r.Payload.Intent
	}
	handoff := agentHandoff{
		Title:     truncate(title, 200),
		Summary:   truncate(summary, 3500),
		Goal:      truncate(strings.TrimSpace(r.Payload.Prompt), 1000),
		Artifacts: stringFieldList(result["files"], 20),
		Tests:     append(stringFieldList(result["tests"], 10), stringFieldList(result["commands"], 10)...),
		Refs:      refs,
	}
	if len(handoff.Tests) > 20 {
		handoff.Tests = handoff.Tests[:20]
	}
	meta, _ := json.Marshal(map[string]any{
		"Role":    "assistant",
		"State":   "agent_reported",
		"Session": truncate(session, 120),
		"RunID":   r.ID,
		"Handoff": handoff,
	})
	bodyParts := []string{label + " coding run (agent-reported)", handoff.Goal, handoff.Summary}
	for _, list := range [][]string{handoff.Artifacts, handoff.Tests, handoff.Refs} {
		if len(list) > 0 {
			bodyParts = append(bodyParts, strings.Join(list, "\n"))
		}
	}
	bodyText := strings.Join(bodyParts, "\n")
	hash := digest([]byte(bodyText))
	remote := "coding-run:" + r.ID
	var sourceID string
	err := tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3,'agent_handoff',$4,$5,'/?view=memory&source='||id,now(),$6,$7 FROM (SELECT gen_random_uuid() id) fresh
 ON CONFLICT(owner,connection,remote_id) DO NOTHING RETURNING id`,
		r.Owner, connectionID, remote, handoff.Title, bodyText, meta, hash).Scan(&sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'agent_reported') ON CONFLICT DO NOTHING`, r.Owner, sourceID, projectID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, r.Owner, label+" coding run recorded agent_handoff "+sourceID+" for "+projectID)
	return err
}

func (a *app) codingHandoffs(ctx context.Context, owner, repository, prompt string) (string, error) {
	var notes string
	err := a.db.QueryRow(ctx, `WITH candidates AS (
 (SELECT s.id,'source' origin,left(s.title,160) title,
 left(concat_ws(E'\n',
  nullif(s.metadata#>>'{Handoff,summary}',''),
  CASE WHEN coalesce(s.metadata#>>'{Handoff,remaining}','')<>'' THEN 'Remaining: '||left(s.metadata#>>'{Handoff,remaining}',180) END,
  CASE WHEN coalesce(s.metadata#>>'{Handoff,next_action}','')<>'' THEN 'Next: '||left(s.metadata#>>'{Handoff,next_action}',180) END
 ),520) summary,
 s.occurred_at,
 CASE WHEN s.kind='agent_decision' AND s.metadata->>'State'='approved' THEN 1 ELSE 0 END AS priority
 FROM sources s WHERE s.owner=$1 AND s.kind IN('agent_handoff','agent_decision') AND NOT s.suppressed
 AND coalesce(s.metadata->>'State','')<>'rejected'
 AND EXISTS(SELECT 1 FROM source_entities x JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity)
 WHERE (x.owner,x.source)=(s.owner,s.id) AND x.relationship IN('agent_reported','confirmed')
 AND e.kind IN('project','repository') AND lower(e.identifier)=lower($2)
 AND NOT EXISTS(SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity) AND excluded.relationship='excluded'))
 ORDER BY s.occurred_at DESC,s.id LIMIT 12)
 UNION ALL
 (SELECT id,'run',left(outcome->>'provider',40)||' report',left(outcome->>'summary',360),created_at,0 AS priority
 FROM runs WHERE owner=$1 AND tool='coding.run' AND connection IS NULL AND state='observed'
 AND lower(payload->>'repository')=lower($2) AND outcome->>'summary'<>'' AND outcome->>'provider' IN('codex','claude','grok','antigravity')
 AND NOT EXISTS(SELECT 1 FROM sources s2 WHERE s2.owner=runs.owner AND s2.remote_id='coding-run:'||runs.id::text)
 ORDER BY created_at DESC,id LIMIT 12)
 ), prompt_terms AS (
 SELECT tsvector_to_array(to_tsvector('english',$3)) AS terms
 ), scored AS (
 SELECT c.*, (SELECT count(*) FROM unnest(tsvector_to_array(to_tsvector('english',c.title||' '||c.summary))) word
 WHERE word=ANY(p.terms)) AS relevance
 FROM candidates c CROSS JOIN prompt_terms p
 ), ranked AS (
 SELECT * FROM scored
 ORDER BY (relevance>0) DESC, relevance DESC, priority DESC, occurred_at DESC, id LIMIT 3
 ) SELECT left(coalesce(string_agg(title||' ['||origin||' '||id||']'||E'\n'||summary,E'\n\n'
 ORDER BY (relevance>0) DESC, relevance DESC, priority DESC, occurred_at DESC, id),''),2200) FROM ranked`, owner, repository, prompt).Scan(&notes)
	return notes, err
}

func (a *app) sealCodingAction(ctx context.Context, owner string, p *action, demo bool) (int, error) {
	p.Model, p.WireModel, p.FallbackAgent, p.FallbackModel, p.ProjectContext = "", "", "", "", ""
	p.ArtifactDigest, p.ArtifactBytes, p.ArtifactFiles = "", 0, nil
	var upstreamNote string
	if p.SourceRunID != "" {
		_, _, _, art, _, err := a.loadVerifiedCodingArtifact(ctx, owner, p.SourceRunID, p.Repository)
		if err != nil {
			return 409, err
		}
		p.ArtifactDigest, p.ArtifactBytes, p.ArtifactFiles = art.Digest, art.Bytes, art.Files
		upstreamNote = fmt.Sprintf("Verified upstream artifact [run %s, sha256:%s, %d bytes, files: %s]",
			p.SourceRunID, art.Digest[:min(12, len(art.Digest))], art.Bytes, strings.Join(art.Files, ", "))
	}
	if demo {
		if p.Agent == "auto" {
			p.Agent = "codex"
		}
		if upstreamNote != "" {
			p.ProjectContext = truncate(upstreamNote, 2400)
		}
		return 0, nil
	}
	if codingSpool() == "" {
		return 409, errors.New("Enable the isolated runner before requesting a live run")
	}
	if !codingOwner(owner) {
		return 403, errors.New("Repository is outside the configured coding allowlist")
	}
	rawRepos := strings.TrimSpace(os.Getenv("CODING_REPOSITORIES"))
	if rawRepos != "" && rawRepos != "*" && !allowedCodingRepo(p.Repository) {
		return 403, errors.New("Repository is outside the configured coding allowlist")
	}
	var history map[[2]string]codingProviderStatus
	var err error
	if p.Agent == "auto" {
		history, err = a.codingHistory(ctx, owner, p.Intent)
		if err != nil {
			return 500, err
		}
	}
	if err := bindCodingSnapshot(p, loadCodingRegistry(), history); err != nil {
		return 409, err
	}
	if !allowedCodingRepo(p.Repository) {
		return 403, errors.New("Repository is outside the configured coding allowlist")
	}
	handoffs, err := a.codingHandoffs(ctx, owner, p.Repository, p.Prompt)
	if err != nil {
		return 500, err
	}
	if upstreamNote != "" {
		if handoffs != "" {
			p.ProjectContext = truncate(upstreamNote+"\n\n"+handoffs, 2400)
		} else {
			p.ProjectContext = truncate(upstreamNote, 2400)
		}
	} else {
		p.ProjectContext = handoffs
	}
	return 0, nil
}

func (a *app) sealCodingApplyAction(ctx context.Context, owner string, p *action, demo bool) (int, error) {
	repo, base, _, art, _, err := a.loadVerifiedCodingArtifact(ctx, owner, p.SourceRunID, p.Repository)
	if err != nil {
		return 409, err
	}
	p.Repository = strings.ToLower(repo)
	if p.Base != "" && p.Base != base {
		return 409, errors.New("Patch apply base commit did not match the verified coding run")
	}
	if base != "" {
		p.Base = base
	}
	p.ArtifactDigest, p.ArtifactBytes, p.ArtifactFiles = art.Digest, art.Bytes, art.Files
	if strings.TrimSpace(p.Title) == "" {
		p.Title = "Apply verified patch to " + p.Repository
	}
	if demo {
		if p.Base == "" {
			p.Base = strings.Repeat("0", 40)
		}
		return 0, nil
	}
	if codingSpool() == "" {
		return 409, errors.New("Enable the isolated runner before requesting a patch apply")
	}
	if !codingOwner(owner) {
		return 403, errors.New("Repository is outside the configured coding allowlist")
	}
	rawRepos := strings.TrimSpace(os.Getenv("CODING_REPOSITORIES"))
	if rawRepos != "" && rawRepos != "*" && !allowedCodingRepo(p.Repository) {
		return 403, errors.New("Repository is outside the configured coding allowlist")
	}
	registry := loadCodingRegistry()
	if registry.UpdatedAt.IsZero() {
		return 409, errors.New("Start the isolated coding runner to prepare a patch apply")
	}
	current := registry.Repositories[p.Repository]
	if !shaRE.MatchString(current) {
		return 409, errors.New("The runner has no commit for this repository")
	}
	if !allowedCodingRepo(p.Repository) {
		return 403, errors.New("Repository is outside the configured coding allowlist")
	}
	if current != p.Base {
		return 409, errors.New("Target repository HEAD drifted from the patch base commit; prepare a fresh coding run")
	}
	return 0, nil
}

func codingPlanError(w http.ResponseWriter, status int, err error) {
	if status == 500 {
		internal(w, err)
	} else {
		fail(w, status, err.Error())
	}
}

// The caller holds the owner lock so simultaneous standalone and workflow approvals cannot overlap.
func codingApprovalOverlaps(ctx context.Context, tx pgx.Tx, owner, id string, workflow bool) (bool, error) {
	var overlaps bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM runs candidate JOIN runs active ON active.owner=candidate.owner AND active.id<>candidate.id
 WHERE candidate.owner=$1 AND candidate.tool IN('coding.run','coding.apply') AND candidate.connection IS NULL
 AND CASE WHEN $3 THEN candidate.workflow=$2 ELSE candidate.id=$2 AND candidate.workflow IS NULL END
 AND active.tool=candidate.tool AND active.connection IS NULL
 AND (candidate.workflow IS NULL OR active.workflow IS DISTINCT FROM candidate.workflow)
 AND ((candidate.tool='coding.apply' AND lower(active.payload->>'repository')=lower(candidate.payload->>'repository'))
   OR (candidate.tool='coding.run' AND ARRAY[active.payload->>'repository',active.payload->>'base',active.payload->>'intent',btrim(active.payload->>'prompt'),
            active.payload->>'agent',active.payload->>'model',active.payload->>'wireModel']
     = ARRAY[candidate.payload->>'repository',candidate.payload->>'base',candidate.payload->>'intent',btrim(candidate.payload->>'prompt'),
             candidate.payload->>'agent',candidate.payload->>'model',candidate.payload->>'wireModel']))
 AND (active.state='executing' OR active.state='queued' AND active.execute_until>now()
   OR active.state='cancelled' AND active.started_at IS NOT NULL AND active.outcome='{}'::jsonb
   OR active.state='approval' AND EXISTS(
     SELECT 1 FROM workflows w JOIN workflow_status s USING(owner,id)
     WHERE (w.owner,w.id)=(active.owner,active.workflow) AND w.expires_at>now() AND s.state IN('running','waiting'))))`,
		owner, id, workflow).Scan(&overlaps)
	return overlaps, err
}

func (a *app) codingInfo(w http.ResponseWriter, r *http.Request) {
	_, codex := exec.LookPath("codex")
	_, claude := exec.LookPath("claude")
	repos := []string{}
	providers := []codingRunnerProvider{}
	available := false
	var updatedAt *time.Time
	enabled := codingOwner(uid(r)) && codingSpool() != ""
	if enabled {
		repos = codingRepos()
		registry := loadCodingRegistry()
		available = !registry.UpdatedAt.IsZero()
		if available {
			ts := registry.UpdatedAt
			updatedAt = &ts
		}
		providers = append(providers, registry.Providers...)
	}
	encode(w, 200, map[string]any{"enabled": enabled, "available": available, "updatedAt": updatedAt, "repositories": repos, "providers": providers, "codexCli": codex == nil, "claudeCli": claude == nil})
}

func atomicFile(path string, payload []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".publish-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(payload); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
func (a *app) executeCoding(ctx context.Context, j job, r runRecord) (effect, string, error) {
	spool := codingSpool()
	if spool == "" || !codingOwner(r.Owner) || !allowedCodingRepo(r.Payload.Repository) {
		if r.State == "cancelled" {
			return effect{result: map[string]any{"error": "Runner unavailable to confirm that the sandbox stopped"}}, "uncertain", nil
		}
		return effect{result: map[string]any{"error": "Coding runner or repository unavailable"}}, "failed", nil
	}
	dir := filepath.Join(spool, r.ID)
	requestPath := filepath.Join(dir, "request.json")
	if !sealedCodingSnapshot(r.Payload.Base, r.Payload.Agent, r.Payload.Model, r.Payload.WireModel) {
		if r.State == "executing" || r.State == "cancelled" {
			if _, err := os.Stat(dir); err == nil {
				if err = atomicFile(filepath.Join(dir, "cancel"), nil); err != nil {
					return effect{}, "", err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return effect{}, "", err
			}
		}
		return effect{result: map[string]any{"error": "Prepare a fresh coding proposal with an exact commit and model"}},
			stageFor(r.State == "executing" || r.State == "cancelled"), nil
	}
	var upstream map[string]any
	if r.Payload.SourceRunID != "" {
		_, _, diff, art, _, err := a.loadVerifiedCodingArtifact(ctx, r.Owner, r.Payload.SourceRunID, r.Payload.Repository)
		if err != nil || art.Digest != r.Payload.ArtifactDigest || art.Bytes != r.Payload.ArtifactBytes {
			return effect{result: map[string]any{"error": "Approved upstream artifact failed digest verification before dispatch"}},
				stageFor(r.State == "executing" || r.State == "cancelled"), nil
		}
		upstream = map[string]any{"sourceRunId": r.Payload.SourceRunID, "digest": art.Digest, "bytes": art.Bytes, "patch": diff}
	}
	envelope := map[string]any{"id": r.ID, "action": r.Payload}
	if upstream != nil {
		envelope["artifact"] = upstream
	}
	deadline, state, err := a.dispatchCodingRequest(ctx, j, r, requestPath, envelope)
	if errors.Is(err, errAutomaticApprovalChanged) {
		return effect{result: map[string]any{"error": err.Error(), "retryable": false}}, "failed", nil
	}
	if err != nil || state == "" {
		return effect{}, "", err
	}
	return a.pollCodingSpool(ctx, r, dir, requestPath, deadline, state, readCodingReceipt)
}

func (a *app) executeCodingApply(ctx context.Context, j job, r runRecord) (effect, string, error) {
	spool := codingSpool()
	if spool == "" || !codingOwner(r.Owner) || !allowedCodingRepo(r.Payload.Repository) {
		if r.State == "cancelled" {
			return effect{result: map[string]any{"error": "Runner unavailable to confirm that the patch apply stopped"}}, "uncertain", nil
		}
		return effect{result: map[string]any{"error": "Coding runner or repository unavailable"}}, "failed", nil
	}
	dir := filepath.Join(spool, r.ID)
	requestPath := filepath.Join(dir, "request.json")
	if !sealedCodingApplySnapshot(r.Payload) {
		return effect{result: map[string]any{"error": "Prepare a fresh patch apply proposal with an exact commit and artifact digest"}},
			stageFor(r.State == "executing" || r.State == "cancelled"), nil
	}
	_, _, diff, art, tests, err := a.loadVerifiedCodingArtifact(ctx, r.Owner, r.Payload.SourceRunID, r.Payload.Repository)
	if err != nil || art.Digest != r.Payload.ArtifactDigest || art.Bytes != r.Payload.ArtifactBytes {
		return effect{result: map[string]any{"error": "Approved patch artifact failed digest verification before apply"}},
			stageFor(r.State == "executing" || r.State == "cancelled"), nil
	}
	deadline, state, err := a.dispatchCodingRequest(ctx, j, r, requestPath, map[string]any{"id": r.ID, "kind": "apply", "action": r.Payload, "patch": diff, "tests": tests})
	if err != nil || state == "" {
		return effect{}, "", err
	}
	return a.pollCodingSpool(ctx, r, dir, requestPath, deadline, state, readCodingApplyReceipt)
}

func (a *app) pollCodingSpool(ctx context.Context, r runRecord, dir, requestPath string, deadline time.Time, state string, readReceipt func(string, runRecord) (effect, string, error)) (effect, string, error) {
	if _, err := os.Stat(requestPath); errors.Is(err, os.ErrNotExist) {
		if state == "cancelled" {
			return effect{result: map[string]any{"summary": "Cancelled before runner dispatch"}}, "cancelled", nil
		}
		return effect{result: map[string]any{"error": "The approved time limit elapsed before runner dispatch"}}, "expired", nil
	} else if err != nil {
		return effect{}, "", err
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var seq int
	var stopBy time.Time
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM run_events WHERE owner=$1 AND run=$2 AND stage='provider'`, r.Owner, r.ID).Scan(&seq); err != nil {
		return effect{}, "", err
	}
	for {
		var currentState string
		if err := a.db.QueryRow(ctx, `SELECT state FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&currentState); err != nil {
			return effect{}, "", err
		}
		if stopBy.IsZero() && (currentState == "cancelled" || !time.Now().Before(deadline)) {
			if err := atomicFile(filepath.Join(dir, "cancel"), nil); err != nil {
				return effect{}, "", err
			}
			stopBy = time.Now().Add(20 * time.Second)
		}
		// The runner publishes its receipt after closing the milestone stream.
		result, receiptState, receiptErr := readReceipt(dir, r)
		events, e := os.Open(filepath.Join(dir, "events.ndjson"))
		if e == nil {
			log, readErr := readBounded(events, 1<<20)
			_ = events.Close()
			if readErr != nil {
				return effect{}, "", readErr
			}
			lines := strings.Split(string(log), "\n")
			for _, line := range lines[min(seq, len(lines)-1) : len(lines)-1] {
				event, parseErr := normalizeCodingEvent(line)
				if parseErr != nil {
					return effect{}, "", parseErr
				}
				if _, err := a.db.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data) VALUES($1,$2,'provider',$3)`, r.Owner, r.ID, event); err != nil {
					return effect{}, "", err
				}
				seq++
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return effect{}, "", e
		}
		if !stopBy.IsZero() && !time.Now().Before(stopBy) {
			return effect{result: map[string]any{"error": "Runner did not confirm that the sandbox stopped"}}, "uncertain", nil
		}
		if !errors.Is(receiptErr, os.ErrNotExist) {
			return result, receiptState, receiptErr
		}
		select {
		case <-ctx.Done():
			return effect{}, "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func (a *app) dispatchCoding(ctx context.Context, j job, r runRecord, path string) (time.Time, string, error) {
	return a.dispatchCodingRequest(ctx, j, r, path, map[string]any{"id": r.ID, "action": r.Payload})
}

func (a *app) dispatchCodingRequest(ctx context.Context, j job, r runRecord, path string, envelope map[string]any) (time.Time, string, error) {
	var deadline, started time.Time
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return deadline, "", err
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, r.Owner); err != nil {
		return deadline, "", err
	}
	var state string
	err = tx.QueryRow(ctx, `SELECT r.state,coalesce(r.started_at,now()) FROM runs r JOIN jobs j ON (j.owner,j.target)=(r.owner,r.id)
 WHERE r.owner=$1 AND r.id=$2 AND r.state IN('executing','cancelled')
 AND j.id=$3 AND j.lease_token=$4 AND j.active AND j.lease_until>clock_timestamp() FOR UPDATE OF j`,
		r.Owner, r.ID, j.id, j.lease).Scan(&state, &started)
	if errors.Is(err, pgx.ErrNoRows) {
		return deadline, "", nil
	}
	if err != nil {
		return deadline, "", err
	}
	deadline = started.Add(time.Duration(r.Payload.Minutes) * time.Minute)
	if r.Workflow != "" && r.Expires.Before(deadline) {
		deadline = r.Expires
	}
	// Publish while holding the same owner lock as cancellation.
	if state == "executing" && time.Now().Before(deadline) {
		if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if r.Automatic {
				policy, err := currentApprovalPolicy(ctx, tx, r.Owner)
				if err != nil {
					return deadline, "", err
				}
				if !policyAllowsStep(policy, r.Tool) {
					return deadline, "", errAutomaticApprovalChanged
				}
			}
			if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return deadline, "", err
			}
			envelope["deadline"] = deadline
			if art, ok := envelope["artifact"].(map[string]any); envelope["artifact"] == nil || (ok && art == nil) {
				delete(envelope, "artifact")
			}
			payload, err := json.Marshal(envelope)
			if err != nil {
				return deadline, "", err
			}
			if err = atomicFile(path, payload); err != nil {
				return deadline, "", err
			}
		} else if err != nil {
			return deadline, "", err
		}
	}
	return deadline, state, tx.Commit(ctx)
}

func readCodingReceipt(dir string, r runRecord) (effect, string, error) {
	file, err := os.Open(filepath.Join(dir, "result.json"))
	if err != nil {
		return effect{}, "", err
	}
	defer file.Close()
	b, err := readBounded(file, 1<<20)
	if err != nil {
		return effect{}, "", err
	}
	var value struct {
		Status string
		Result map[string]any
	}
	if err = json.Unmarshal(b, &value); err != nil || len(value.Result) == 0 {
		return effect{}, "", errors.New("invalid coding result")
	}
	switch value.Status {
	case "observed", "failed", "uncertain", "cancelled":
	default:
		return effect{}, "", fmt.Errorf("invalid coding outcome")
	}
	if value.Status == "observed" {
		base, _ := value.Result["base"].(string)
		if _, _, err := verifyCodingOutcomeArtifact(r.ID, r.Payload.Repository, base, value.Result); err != nil {
			return effect{ref: r.ID, result: map[string]any{"error": err.Error()}}, "uncertain", nil
		}
	}
	if r.Workflow != "" && value.Status == "observed" {
		report, _ := value.Result["summary"].(string)
		provider, model := value.Result["provider"], value.Result["model"]
		p := r.Payload
		if strings.TrimSpace(report) == "" || value.Result["base"] != p.Base ||
			!(provider == p.Agent && model == p.Model || p.FallbackAgent != "" && provider == p.FallbackAgent && model == p.FallbackModel) {
			return effect{ref: r.ID, result: map[string]any{"error": "The runner report was incomplete or did not match the approved snapshot and provider"}}, "uncertain", nil
		}
	}
	return effect{ref: r.ID, result: value.Result}, value.Status, nil
}

func readCodingApplyReceipt(dir string, r runRecord) (effect, string, error) {
	file, err := os.Open(filepath.Join(dir, "result.json"))
	if err != nil {
		return effect{}, "", err
	}
	defer file.Close()
	b, err := readBounded(file, 1<<20)
	if err != nil {
		return effect{}, "", err
	}
	var value struct {
		Status string
		Result map[string]any
	}
	if err = json.Unmarshal(b, &value); err != nil || len(value.Result) == 0 {
		return effect{}, "", errors.New("invalid patch apply result")
	}
	switch value.Status {
	case "verified", "failed", "uncertain", "cancelled":
	default:
		return effect{}, "", fmt.Errorf("invalid patch apply outcome")
	}
	if value.Status == "verified" {
		bytesVal, _ := value.Result["artifactBytes"].(float64)
		verified, _ := value.Result["diffVerified"].(bool)
		if !verified || value.Result["base"] != r.Payload.Base ||
			value.Result["artifactDigest"] != r.Payload.ArtifactDigest ||
			int(bytesVal) != r.Payload.ArtifactBytes {
			return effect{ref: r.ID, result: map[string]any{"error": "Patch apply receipt did not match the approved base commit or artifact digest"}}, "uncertain", nil
		}
	}
	return effect{ref: r.ID, result: value.Result}, value.Status, nil
}

func (a *app) recordCodingApplyMemory(ctx context.Context, tx pgx.Tx, r runRecord, result map[string]any) error {
	repoID := strings.ToLower(strings.TrimSpace(r.Payload.Repository))
	if !validRepo(repoID) {
		return nil
	}
	var connectionID, projectID string
	if _, err := tx.Exec(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'continuum','Continuum','paused') ON CONFLICT(owner,provider) DO NOTHING`, r.Owner); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM connections WHERE owner=$1 AND provider='continuum'`, r.Owner).Scan(&connectionID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'repository',$2,$3) ON CONFLICT(owner,kind,identifier) DO NOTHING`, r.Owner, repoID, r.Payload.Repository); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM entities WHERE owner=$1 AND kind='repository' AND identifier=$2`, r.Owner, repoID).Scan(&projectID); err != nil {
		return err
	}
	files := stringFieldList(result["files"], 20)
	tests := stringFieldList(result["tests"], 20)
	title := "Applied verified patch to " + r.Payload.Repository
	summary := fmt.Sprintf("Verified patch from run %s (sha256:%s, %d bytes) applied to %s at base %s.",
		r.Payload.SourceRunID, r.Payload.ArtifactDigest[:min(12, len(r.Payload.ArtifactDigest))], r.Payload.ArtifactBytes, r.Payload.Repository, r.Payload.Base)
	handoff := agentHandoff{
		Title:     title,
		Summary:   summary,
		Goal:      truncate(strings.TrimSpace(r.Payload.Title), 240),
		Artifacts: files,
		Tests:     tests,
		Refs: []string{
			"apply_run:" + r.ID,
			"source_run:" + r.Payload.SourceRunID,
			"base:" + r.Payload.Base,
			"artifact_digest:" + r.Payload.ArtifactDigest,
		},
	}
	meta, _ := json.Marshal(map[string]any{
		"Role":    "user",
		"State":   "verified",
		"Session": "coding-apply-" + r.ID,
		"RunID":   r.ID,
		"Handoff": handoff,
	})
	bodyParts := []string{summary}
	if len(files) > 0 {
		bodyParts = append(bodyParts, "Files: "+strings.Join(files, ", "))
	}
	if len(tests) > 0 {
		bodyParts = append(bodyParts, "Tests: "+strings.Join(tests, "; "))
	}
	bodyParts = append(bodyParts, strings.Join(handoff.Refs, "\n"))
	bodyText := strings.Join(bodyParts, "\n")
	hash := digest([]byte(bodyText))
	remote := "coding-apply:" + r.ID
	var sourceID string
	err := tx.QueryRow(ctx, `INSERT INTO sources(id,owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 SELECT id,$1,$2,$3,'agent_handoff',$4,$5,'/?view=memory&source='||id,now(),$6,$7 FROM (SELECT gen_random_uuid() id) fresh
 ON CONFLICT(owner,connection,remote_id) DO NOTHING RETURNING id`,
		r.Owner, connectionID, remote, title, bodyText, meta, hash).Scan(&sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'confirmed') ON CONFLICT DO NOTHING`, r.Owner, sourceID, projectID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash,fact_key,fact_type,fact_project,fact_at)
 VALUES($1,$2,'episodic',$3,'user',1,'coding.apply',$4,md5($3),'event',lower($5),now())`,
		r.Owner, sourceID, summary, hash, repoID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,$2)`, r.Owner, "Verified coding.apply "+r.ID+" recorded "+sourceID+" for "+projectID)
	return err
}
