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
	"strings"
	"time"
)

func codingOwner(owner string) bool { return owner == os.Getenv("CODING_OWNER_ID") }

func codingSpool() string { return os.Getenv("CODING_SPOOL") }
func codingRepos() []string {
	repos := []string{}
	for _, repo := range strings.Split(os.Getenv("CODING_REPOSITORIES"), ",") {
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

func (a *app) codingHandoffs(ctx context.Context, owner, repository, prompt string) (string, error) {
	var notes string
	err := a.db.QueryRow(ctx, `WITH candidates AS (
 (SELECT s.id,'source' origin,left(s.title,160) title,left(s.metadata#>>'{Handoff,summary}',360) summary,s.occurred_at
 FROM sources s WHERE s.owner=$1 AND s.kind='agent_handoff' AND NOT s.suppressed
 AND EXISTS(SELECT 1 FROM source_entities x JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity)
 WHERE (x.owner,x.source)=(s.owner,s.id) AND x.relationship='agent_reported'
 AND e.kind IN('project','repository') AND e.identifier=$2
 AND NOT EXISTS(SELECT 1 FROM source_entities excluded
 WHERE (excluded.owner,excluded.source,excluded.entity)=(x.owner,x.source,x.entity) AND excluded.relationship='excluded'))
 ORDER BY s.occurred_at DESC,s.id LIMIT 12)
 UNION ALL
 (SELECT id,'run',left(outcome->>'provider',40)||' report',left(outcome->>'summary',360),created_at
 FROM runs WHERE owner=$1 AND tool='coding.run' AND connection IS NULL AND state='observed'
 AND payload->>'repository'=$2 AND outcome->>'summary'<>'' AND outcome->>'provider' IN('codex','claude','grok','antigravity')
 ORDER BY created_at DESC,id LIMIT 12)
 ), prompt_terms AS (
 SELECT tsvector_to_array(to_tsvector('english',$3)) AS terms
 ), ranked AS (
 SELECT c.*, (SELECT count(*) FROM unnest(tsvector_to_array(to_tsvector('english',c.title||' '||c.summary))) word
 WHERE word=ANY(p.terms)) AS relevance
 FROM candidates c CROSS JOIN prompt_terms p
 ORDER BY relevance DESC,occurred_at DESC,id LIMIT 2
 ) SELECT coalesce(string_agg(title||' ['||origin||' '||id||']'||E'\n'||summary,E'\n\n'
 ORDER BY relevance DESC,occurred_at DESC,id),'') FROM ranked`, owner, repository, prompt).Scan(&notes)
	return notes, err
}

func (a *app) codingInfo(w http.ResponseWriter, r *http.Request) {
	_, codex := exec.LookPath("codex")
	_, claude := exec.LookPath("claude")
	repos := []string{}
	providers := []codingRunnerProvider{}
	available := false
	enabled := codingOwner(uid(r)) && codingSpool() != ""
	if enabled {
		repos = codingRepos()
		registry := loadCodingRegistry()
		available = !registry.UpdatedAt.IsZero()
		providers = append(providers, registry.Providers...)
	}
	encode(w, 200, map[string]any{"enabled": enabled, "available": available, "repositories": repos, "providers": providers, "codexCli": codex == nil, "claudeCli": claude == nil})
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
	if r.State == "cancelled" {
		if _, err := os.Stat(requestPath); errors.Is(err, os.ErrNotExist) {
			return effect{result: map[string]any{"summary": "Cancelled before runner dispatch"}}, "cancelled", nil
		} else if err != nil {
			return effect{}, "", err
		}
	}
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
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return effect{}, "", err
	}
	var started time.Time
	if err := a.db.QueryRow(ctx, `SELECT coalesce(started_at,now()) FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&started); err != nil {
		return effect{}, "", err
	}
	deadline := started.Add(time.Duration(r.Payload.Minutes) * time.Minute)
	payload, err := json.Marshal(map[string]any{"id": r.ID, "action": r.Payload, "deadline": deadline})
	if err != nil {
		return effect{}, "", err
	}
	if r.State != "cancelled" && time.Now().Before(deadline) {
		if err = atomicFile(requestPath, payload); err != nil {
			return effect{}, "", err
		}
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var seq int
	var stopBy time.Time
	if err = a.db.QueryRow(ctx, `SELECT count(*) FROM run_events WHERE owner=$1 AND run=$2 AND stage='provider'`, r.Owner, r.ID).Scan(&seq); err != nil {
		return effect{}, "", err
	}
	for {
		var state string
		if err := a.db.QueryRow(ctx, `SELECT state FROM runs WHERE owner=$1 AND id=$2`, r.Owner, r.ID).Scan(&state); err != nil {
			return effect{}, "", err
		}
		if stopBy.IsZero() && (state == "cancelled" || !time.Now().Before(deadline)) {
			if err = atomicFile(filepath.Join(dir, "cancel"), nil); err != nil {
				return effect{}, "", err
			}
			stopBy = time.Now().Add(20 * time.Second)
		}
		events, e := os.Open(filepath.Join(dir, "events.ndjson"))
		if e == nil {
			log, readErr := readBounded(events, 1<<20)
			_ = events.Close()
			if readErr != nil {
				return effect{}, "", readErr
			}
			lines := strings.Split(string(log), "\n")
			for _, line := range lines[min(seq, len(lines)-1) : len(lines)-1] {
				if !json.Valid([]byte(line)) {
					return effect{}, "", errors.New("invalid coding event")
				}
				if _, err = a.db.Exec(ctx, `INSERT INTO run_events(owner,run,stage,data) VALUES($1,$2,'provider',$3)`, r.Owner, r.ID, line); err != nil {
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
		result, e := os.Open(filepath.Join(dir, "result.json"))
		if e == nil {
			b, err := readBounded(result, 1<<20)
			_ = result.Close()
			if err != nil {
				return effect{}, "", err
			}
			var value struct {
				Status string
				Result map[string]any
			}
			if err = json.Unmarshal(b, &value); err != nil {
				return effect{}, "", errors.New("invalid coding result")
			}
			switch value.Status {
			case "observed", "failed", "uncertain", "cancelled":
				return effect{ref: r.ID, result: value.Result}, value.Status, nil
			}
			return effect{}, "", fmt.Errorf("invalid coding outcome")
		} else if !errors.Is(e, os.ErrNotExist) {
			return effect{}, "", e
		}
		select {
		case <-ctx.Done():
			return effect{}, "", ctx.Err()
		case <-ticker.C:
		}
	}
}
