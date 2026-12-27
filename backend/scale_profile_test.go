package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"continuum/internal/memory"
)

func percentileDuration(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	idx = max(0, min(len(sorted)-1, idx))
	return sorted[idx]
}

func explainQuery(t *testing.T, a *app, label, sqlText string, args ...any) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	rows, err := a.db.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+sqlText, args...)
	var lines []string
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var line string
			if scanErr := rows.Scan(&line); scanErr != nil {
				err = scanErr
				break
			}
			lines = append(lines, line)
		}
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		rows2, err2 := a.db.Query(t.Context(), "EXPLAIN (COSTS, VERBOSE) "+sqlText, args...)
		if err2 != nil {
			t.Fatalf("explain %s: analyze=%v fallback=%v", label, err, err2)
		}
		defer rows2.Close()
		lines = []string{fmt.Sprintf("(EXPLAIN ANALYZE aborted: %v; showing plan costs)", err)}
		for rows2.Next() {
			var line string
			if scanErr := rows2.Scan(&line); scanErr != nil {
				t.Fatalf("explain scan %s: %v", label, scanErr)
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines, "\n")
}

// syntheticScaleVector produces deterministic 384-dim embeddings aligned to topic buckets
// so pgvector similarity recall can be measured reproducibly without an external model.
func syntheticScaleVector(topic int, text string) []float32 {
	v := make([]float32, 384)
	base := (topic % 24) * 16
	for i := range 16 {
		v[base+i] = 1.0
	}
	h := demoVector(text)
	for i := range 128 {
		v[(i*3)%384] += h[i] * 0.05
	}
	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	inv := float32(1.0 / math.Sqrt(norm))
	for i := range v {
		v[i] *= inv
	}
	return v
}

type scaleFixture struct {
	user           *testClient
	other          *testClient
	largeProjectID string
	largeProject   string
	plantedQueries []struct {
		question   string
		entity     string
		relevantID string
		topic      int
	}
	connections map[string]string
}

func seedScaleCorpus(t *testing.T, a *app, totalSources int) scaleFixture {
	t.Helper()
	ctx := t.Context()
	user := register(t, a)
	other := register(t, a)
	const embedModel = "ollama:all-minilm:latest@sha256:scaleprofile0000000000000000000000000000000000000000000000000000"

	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	conns := map[string]string{}
	for _, prov := range []string{"files", "github", "gmail", "calendar", "chatgpt", "claude"} {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,$2,'scale@example.test','connected') RETURNING id`,
			user.owner, prov).Scan(&id); err != nil {
			t.Fatal(err)
		}
		conns[prov] = id
	}
	var otherConn string
	if err := tx.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'files','other@example.test','connected') RETURNING id`,
		other.owner).Scan(&otherConn); err != nil {
		t.Fatal(err)
	}

	// Create 20 projects/repositories + 60 people entities.
	projectIDs := make([]string, 20)
	projectSlugs := make([]string, 20)
	for i := range 20 {
		slug := fmt.Sprintf("org/project-%02d", i)
		name := fmt.Sprintf("Project %02d", i)
		projectSlugs[i] = slug
		if err := tx.QueryRow(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'repository',$2,$3) RETURNING id::text`,
			user.owner, slug, name).Scan(&projectIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	peopleIDs := make([]string, 60)
	for i := range 60 {
		email := fmt.Sprintf("person-%02d@example.test", i)
		if err := tx.QueryRow(ctx, `INSERT INTO entities(owner,kind,identifier,name) VALUES($1,'person',$2,$3) RETURNING id::text`,
			user.owner, email, fmt.Sprintf("Person %02d", i)).Scan(&peopleIDs[i]); err != nil {
			t.Fatal(err)
		}
	}

	providers := []string{"files", "github", "gmail", "calendar", "chatgpt", "claude"}
	kinds := []string{"local_file", "issue", "mail", "event", "ai_conversation", "ai_summary"}
	baseTime := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)

	// Bulk insert sources, memories, memory_decisions, source_entities, embeddings.
	// Project 0 gets ~600 sources so projectTimeline exercises a large project.
	sourceIDs := make([]string, totalSources)
	for i := range totalSources {
		projIdx := i % 20
		if i < 600 {
			projIdx = 0
		}
		provIdx := i % len(providers)
		prov := providers[provIdx]
		kind := kinds[provIdx]
		title := fmt.Sprintf("%s work item %04d", projectSlugs[projIdx], i)
		body := fmt.Sprintf("Project: %s\nRoutine engineering note %04d discussing queue checkpointing, latency metrics, and schema index checks.", projectSlugs[projIdx], i)
		if i%250 == 0 {
			body += fmt.Sprintf("\nAlias: AliasProject%02d", projIdx)
		}
		meta := map[string]any{"Repository": projectSlugs[projIdx], "Role": "user"}
		if kind == "local_file" {
			meta["FilePath"] = fmt.Sprintf("docs/project-%02d/note-%04d.md", projIdx, i)
			meta["FileSection"] = (i % 4) + 1
			meta["FileType"] = "markdown"
		} else if kind == "issue" {
			meta["State"] = "open"
			meta["Number"] = fmt.Sprintf("%d", i)
		}
		metaRaw, _ := json.Marshal(meta)
		hash := digest([]byte(fmt.Sprintf("scale:%d:%s", i, body)))
		at := baseTime.Add(time.Duration(i) * time.Minute)
		var sid string
		if err := tx.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id::text`,
			user.owner, conns[prov], fmt.Sprintf("scale-%05d", i), kind, title, body,
			fmt.Sprintf("/?view=memory&source=scale-%05d", i), at, metaRaw, hash).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		sourceIDs[i] = sid

		rel := "import"
		if i%5 == 0 {
			rel = "confirmed"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,$4)`,
			user.owner, sid, projectIDs[projIdx], rel); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'references')`,
			user.owner, sid, peopleIDs[i%len(peopleIDs)]); err != nil {
			t.Fatal(err)
		}

		factType := ""
		decisionState := ""
		factTopic := ""
		factProject := ""
		category := "semantic"
		stmt := fmt.Sprintf("Observation %04d for %s.", i, projectSlugs[projIdx])
		if i%7 == 0 {
			factType = "decision"
			decisionState = "approved"
			factTopic = "database"
			factProject = projectSlugs[projIdx]
			stmt = fmt.Sprintf("We decided to use configuration %d for %s.", i%5, projectSlugs[projIdx])
		} else if i%11 == 0 {
			stmt = fmt.Sprintf("Blocker: Waiting on benchmark validation %d for %s.", i, projectSlugs[projIdx])
		}
		if _, err := tx.Exec(ctx, `INSERT INTO memories(owner,source,category,statement,provenance,confidence,extractor,content_hash,fact_key,fact_type,fact_topic,fact_project,decision_state,fact_at)
 VALUES($1,$2,$3,$4,'observed_statement',0.85,'rules/1',$5,$6,$7,$8,$9,$10,$11)`,
			user.owner, sid, category, stmt, hash, digest([]byte(stmt)), factType, factTopic, factProject, decisionState, at); err != nil {
			t.Fatal(err)
		}

		vec := syntheticScaleVector(i%24, title+" "+body)
		if _, err := tx.Exec(ctx, `INSERT INTO embeddings(owner,source,content_hash,model,dimensions,value) VALUES($1,$2,$3,$4,384,$5::vector)`,
			user.owner, sid, hash, embedModel, vectorString(vec)); err != nil {
			t.Fatal(err)
		}
	}

	// Plant 10 distinct target records with unique topics for pgvector/hybrid recall checks.
	planted := make([]struct {
		question   string
		entity     string
		relevantID string
		topic      int
	}, 0, 10)
	for k := range 10 {
		projIdx := k % 5
		topic := 100 + k
		token := fmt.Sprintf("zirconiummarker%02d", k)
		title := fmt.Sprintf("Architecture milestone %s", token)
		body := fmt.Sprintf("Project: %s\nDecision: We agreed to adopt %s for durable ledger compaction.", projectSlugs[projIdx], token)
		metaRaw, _ := json.Marshal(map[string]any{"Repository": projectSlugs[projIdx], "Role": "user"})
		hash := digest([]byte(body))
		at := baseTime.Add(time.Duration(totalSources+k) * time.Minute)
		var sid string
		if err := tx.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,'local_file',$4,$5,$6,$7,$8,$9) RETURNING id::text`,
			user.owner, conns["files"], fmt.Sprintf("planted-%02d", k), title, body,
			fmt.Sprintf("/?view=memory&source=planted-%02d", k), at, metaRaw, hash).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO source_entities(owner,source,entity,relationship) VALUES($1,$2,$3,'confirmed')`,
			user.owner, sid, projectIDs[projIdx]); err != nil {
			t.Fatal(err)
		}
		vec := syntheticScaleVector(topic, title+" "+body)
		if _, err := tx.Exec(ctx, `INSERT INTO embeddings(owner,source,content_hash,model,dimensions,value) VALUES($1,$2,$3,$4,384,$5::vector)`,
			user.owner, sid, hash, embedModel, vectorString(vec)); err != nil {
			t.Fatal(err)
		}
		planted = append(planted, struct {
			question   string
			entity     string
			relevantID string
			topic      int
		}{
			question:   fmt.Sprintf("What did %s decide about %s compaction?", projectSlugs[projIdx], token),
			entity:     projectIDs[projIdx],
			relevantID: sid,
			topic:      topic,
		})
	}

	// Seed 1,500 tasks across statuses.
	statuses := []string{"open", "suggested", "in_progress", "completed"}
	for i := range 1500 {
		if _, err := tx.Exec(ctx, `INSERT INTO tasks(owner,dedup_key,title,kind,origin,project,status,priority)
 VALUES($1,$2,$3,'general','files',$4,$5,$6)`,
			user.owner, fmt.Sprintf("scale-task-%04d", i), fmt.Sprintf("Follow up on scale task %04d", i),
			projectSlugs[i%20], statuses[i%len(statuses)], (i%3)+1); err != nil {
			t.Fatal(err)
		}
	}

	// Seed a second owner with 500 sources so multi-tenant scans are realistic.
	for i := range 500 {
		hash := digest([]byte(fmt.Sprintf("other-%d", i)))
		if _, err := tx.Exec(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,'local_file',$4,'Other owner private body','/?view=memory',now(),'{}'::jsonb,$5)`,
			other.owner, otherConn, fmt.Sprintf("other-%04d", i), fmt.Sprintf("Other file %04d", i), hash); err != nil {
			t.Fatal(err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}

	return scaleFixture{
		user:           user,
		other:          other,
		largeProjectID: projectIDs[0],
		largeProject:   projectSlugs[0],
		plantedQueries: planted,
		connections:    conns,
	}
}

func TestScaleProfileAndRegression(t *testing.T) {
	if os.Getenv("RUN_SCALE_PROFILE") != "1" && testing.Short() {
		t.Skip("skipping owner-scale profile in -short mode")
	}
	a := fixtureApp(t)
	// Mock local Ollama for embedding queries and rebuilds without needing a live daemon.
	var embedHTTPCalls atomic.Int64
	const embedModelName = "all-minilm:latest"
	const embedDigest = "sha256:scaleprofile0000000000000000000000000000000000000000000000000000"
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, fmt.Sprintf(`{"models":[{"name":%q,"digest":%q,"size":46000000,"details":{"embedding_length":384,"family":"bert"}}]}`, embedModelName, embedDigest)), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/embed":
			embedHTTPCalls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Input any `json:"input"`
			}
			_ = json.Unmarshal(raw, &req)
			inputs := []string{}
			switch v := req.Input.(type) {
			case string:
				inputs = []string{v}
			case []any:
				for _, item := range v {
					if s, ok := item.(string); ok {
						inputs = append(inputs, s)
					}
				}
			}
			vecs := make([][]float32, 0, len(inputs))
			for _, text := range inputs {
				topic := 0
				for idx := range 10 {
					if strings.Contains(text, fmt.Sprintf("zirconiummarker%02d", idx)) {
						topic = 100 + idx
						break
					}
				}
				vecs = append(vecs, syntheticScaleVector(topic, text))
			}
			out, _ := json.Marshal(map[string]any{"embeddings": vecs})
			return respond(200, string(out)), nil
		default:
			return nil, fmt.Errorf("unexpected HTTP request in scale profile: %s %s", r.Method, r.URL.Path)
		}
	})

	totalSources := 2000
	if os.Getenv("SCALE_SOURCES") == "5000" {
		totalSources = 5000
	}
	fx := seedScaleCorpus(t, a, totalSources)
	ctx := t.Context()

	// Configure embedding model so hybrid retrieval exercises pgvector + status checks.
	cfg := defaults()
	cfg.Inference = "off"
	cfg.EmbeddingModel = embedModelName
	fx.user.call("PATCH", "settings", cfg, 200, nil)

	// 1. Measure table/index footprint.
	rows, err := a.db.Query(ctx, `SELECT relname, pg_total_relation_size(relid) FROM pg_stat_user_tables WHERE relname IN('sources','memories','embeddings','source_entities','tasks','import_evidence') ORDER BY relname`)
	if err != nil {
		t.Fatal(err)
	}
	var sizeReport []string
	for rows.Next() {
		var name string
		var bytes int64
		if err := rows.Scan(&name, &bytes); err != nil {
			t.Fatal(err)
		}
		sizeReport = append(sizeReport, fmt.Sprintf("%s=%.2fMB", name, float64(bytes)/(1024*1024)))
	}
	rows.Close()
	t.Logf("DB relation sizes (%d owner + 500 other sources): %s", totalSources, strings.Join(sizeReport, ", "))

	// 2. Profile resolveSearchContext.
	ctxSamples := make([]time.Duration, 0, 20)
	for i := range 20 {
		start := time.Now()
		scope, err := a.resolveSearchContext(ctx, fx.user.owner, fmt.Sprintf("What did Project %02d decide about latency?", i%20), "", "")
		if err != nil || len(scope.Projects) != 1 {
			t.Fatalf("resolveSearchContext failed: scope=%+v err=%v", scope, err)
		}
		ctxSamples = append(ctxSamples, time.Since(start))
	}
	t.Logf("resolveSearchContext (20 calls): p50=%s p95=%s", percentileDuration(ctxSamples, 0.50), percentileDuration(ctxSamples, 0.95))

	// 3. Profile hybrid search (POST /api/memory/search) + recall@8 on planted queries.
	// When PROFILE_QUERY_TIMEOUT_MS is set (e.g. baseline profiling), enforce a per-statement DB timeout
	// so pathological unindexed plans fail fast and report their bottleneck without hanging.
	if timeoutMS := os.Getenv("PROFILE_QUERY_TIMEOUT_MS"); timeoutMS != "" {
		if _, err := a.db.Exec(ctx, "ALTER DATABASE continuum_test SET statement_timeout = '"+timeoutMS+"ms'"); err != nil {
			t.Fatal(err)
		}
		// Reset pool connections so the new statement_timeout applies immediately.
		a.db.Reset()
	}
	searchSamples := make([]time.Duration, 0, 20)
	recallHits := 0
	searchLimit := 20
	if os.Getenv("PROFILE_QUERY_TIMEOUT_MS") != "" {
		searchLimit = 1
	}
	var coldDiagnostics, warmDiagnostics *struct {
		ContextUS    int64 `json:"context_us"`
		EmbeddingUS  int64 `json:"embedding_us"`
		RetrievalUS  int64 `json:"retrieval_us"`
		AssessmentUS int64 `json:"assessment_us"`
		TotalUS      int64 `json:"total_us"`
	}
	for i := 0; i < searchLimit; i++ {
		q := fx.plantedQueries[i%len(fx.plantedQueries)]
		var res struct {
			Results         []searchResult `json:"results"`
			RetrievalStatus string         `json:"retrieval_status"`
			Diagnostics     *struct {
				ContextUS    int64 `json:"context_us"`
				EmbeddingUS  int64 `json:"embedding_us"`
				RetrievalUS  int64 `json:"retrieval_us"`
				AssessmentUS int64 `json:"assessment_us"`
				TotalUS      int64 `json:"total_us"`
			} `json:"diagnostics"`
		}
		start := time.Now()
		if os.Getenv("PROFILE_QUERY_TIMEOUT_MS") != "" {
			reqBody, _ := json.Marshal(map[string]any{"question": q.question})
			req := httptest.NewRequest("POST", "http://localhost:3000/api/memory/search", strings.NewReader(string(reqBody)))
			req.Header.Set("Origin", "http://localhost:3000")
			req.AddCookie(&http.Cookie{Name: "continuum_session", Value: fx.user.cookie})
			rec := httptest.NewRecorder()
			fx.user.handler.ServeHTTP(rec, req)
			dur := time.Since(start)
			t.Logf("BASELINE POST /api/memory/search status=%d elapsed=%s", rec.Code, dur)
			break
		}
		fx.user.call("POST", "memory/search", map[string]any{"question": q.question, "diagnostics": true}, 200, &res)
		dur := time.Since(start)
		searchSamples = append(searchSamples, dur)
		if i == 0 {
			coldDiagnostics = res.Diagnostics
		} else if i == 1 {
			warmDiagnostics = res.Diagnostics
		}
		if res.RetrievalStatus != "hybrid" {
			t.Fatalf("expected hybrid retrieval, got %q", res.RetrievalStatus)
		}
		for _, hit := range res.Results[:min(8, len(res.Results))] {
			if hit.ID == q.relevantID {
				recallHits++
				break
			}
		}
		if i == 0 && dur > 2*time.Second {
			break
		}
		if i == 1 && dur > 350*time.Millisecond {
			searchLimit = 5
		}
	}
	if len(searchSamples) > 0 {
		t.Logf("POST /api/memory/search hybrid (%d calls): p50=%s p95=%s recall@8=%d/%d",
			len(searchSamples), percentileDuration(searchSamples, 0.50), percentileDuration(searchSamples, 0.95), recallHits, len(searchSamples))
		if coldDiagnostics != nil && warmDiagnostics != nil {
			t.Logf("POST /api/memory/search breakdown (cold vs warm µs): cold=[ctx=%d emb=%d ret=%d ass=%d tot=%d] warm=[ctx=%d emb=%d ret=%d ass=%d tot=%d]",
				coldDiagnostics.ContextUS, coldDiagnostics.EmbeddingUS, coldDiagnostics.RetrievalUS, coldDiagnostics.AssessmentUS, coldDiagnostics.TotalUS,
				warmDiagnostics.ContextUS, warmDiagnostics.EmbeddingUS, warmDiagnostics.RetrievalUS, warmDiagnostics.AssessmentUS, warmDiagnostics.TotalUS)
		}
		if recallHits != len(searchSamples) {
			t.Fatalf("recall regression: %d/%d", recallHits, len(searchSamples))
		}
	}

	// 4. Profile paginated & project queries.
	measureEndpoint := func(name, path string) {
		t.Helper()
		samples := make([]time.Duration, 0, 15)
		limit := 15
		if os.Getenv("PROFILE_QUERY_TIMEOUT_MS") != "" {
			limit = 3
		}
		for i := 0; i < limit; i++ {
			start := time.Now()
			if os.Getenv("PROFILE_QUERY_TIMEOUT_MS") != "" {
				req := httptest.NewRequest("GET", "http://localhost:3000/api/"+path, nil)
				req.Header.Set("Origin", "http://localhost:3000")
				req.AddCookie(&http.Cookie{Name: "continuum_session", Value: fx.user.cookie})
				rec := httptest.NewRecorder()
				fx.user.handler.ServeHTTP(rec, req)
				dur := time.Since(start)
				samples = append(samples, dur)
				if rec.Code != 200 {
					t.Logf("BASELINE GET /api/%s status=%d elapsed=%s", name, rec.Code, dur)
					return
				}
				continue
			}
			fx.user.call("GET", path, nil, 200, nil)
			dur := time.Since(start)
			samples = append(samples, dur)
			if i == 0 && dur > 2*time.Second {
				break
			}
			if i == 0 && dur > 250*time.Millisecond {
				limit = 3
			}
		}
		t.Logf("GET /api/%s (%d calls): p50=%s p95=%s", name, len(samples), percentileDuration(samples, 0.50), percentileDuration(samples, 0.95))
	}
	measureEndpoint("projects/{large}", "projects/"+fx.largeProjectID)
	measureEndpoint("projects/{large}?view=decisions", "projects/"+fx.largeProjectID+"?view=decisions")
	measureEndpoint("projects/{large}?view=files", "projects/"+fx.largeProjectID+"?view=files")
	measureEndpoint("memory?offset=0", "memory?offset=0")
	measureEndpoint("memory?view=decisions", "memory?view=decisions")
	measureEndpoint("memory?view=review", "memory?view=review")
	measureEndpoint("projects", "projects")
	measureEndpoint("entities", "entities")
	measureEndpoint("connections/files/indexed", "connections/files/indexed")
	measureEndpoint("tasks", "tasks")

	// 5. EXPLAIN key plans when RUN_SCALE_PROFILE=1.
	if os.Getenv("RUN_SCALE_PROFILE") == "1" {
		t.Log("EXPLAIN resolveSearchContext:\n" + explainQuery(t, a, "resolveSearchContext",
			`SELECT e.id::text,e.name,e.identifier,e.kind,aliases.body,aliases.source
 FROM entities e
 LEFT JOIN LATERAL (
  SELECT s.body,s.id::text AS source FROM source_entities x JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
  WHERE (x.owner,x.entity)=(e.owner,e.id) AND NOT s.suppressed AND `+activeRelationship+`
  AND (x.relationship='confirmed' OR s.metadata->>'Role'='user') AND s.body ~* '(^|\n)[[:blank:]]*(alias|formerly):'
  ORDER BY s.id LIMIT 20) aliases ON true
 WHERE e.owner=$1 AND (e.id::text=$2 OR e.kind IN ('project','repository') AND EXISTS(
  SELECT 1 FROM source_entities x JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
  WHERE (x.owner,x.entity)=(e.owner,e.id) AND NOT s.suppressed AND `+activeRelationship+`))
 ORDER BY e.id,aliases.source`, fx.user.owner, ""))
		t.Log("EXPLAIN search status check:\n" + explainQuery(t, a, "searchStatus",
			`SELECT count(*), count(e.source) FILTER(WHERE e.dimensions=$3), count(e.source) FILTER(WHERE e.dimensions<>$3),
 EXISTS(SELECT 1 FROM embeddings old JOIN sources s ON (s.owner,s.id)=(old.owner,old.source)
  JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
  WHERE old.owner=$1 AND old.model<>$2 AND old.dimensions<>$3 AND `+embeddableSourcePredicate("$4")+`),
 EXISTS(SELECT 1 FROM jobs j WHERE j.owner=$1 AND j.kind='embed' AND j.active)
 FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 LEFT JOIN embeddings e ON (e.owner,e.source,e.content_hash,e.model)=(s.owner,s.id,s.content_hash,$2)
 WHERE s.owner=$1 AND `+embeddableSourcePredicate("$4"),
			fx.user.owner, "ollama:"+embedModelName+"@"+embedDigest, 384, false))
		t.Log("EXPLAIN importProjects:\n" + explainQuery(t, a, "importProjects",
			`SELECT e.id,e.name,e.kind,count(DISTINCT s.id) evidence_count
 FROM entities e JOIN source_entities x ON (x.owner,x.entity)=(e.owner,e.id)
 JOIN sources s ON (s.owner,s.id)=(x.owner,x.source)
 WHERE e.owner=$1 AND e.kind IN ('repository','project') AND NOT s.suppressed AND `+activeRelationship+`
 GROUP BY e.id ORDER BY e.name,e.id LIMIT 100 OFFSET 0`, fx.user.owner))
		qVec := vectorString(syntheticScaleVector(100, "zirconiummarker00 compaction"))
		t.Log("EXPLAIN searchMemory hybrid:\n" + explainQuery(t, a, "searchMemory",
			`WITH q AS(SELECT to_tsquery('english',array_to_string($2::text[],' | ')) terms),
 ranked AS(SELECT s.id,s.title,s.body,s.url,s.kind,c.provider,s.occurred_at,
 (ts_rank_cd(s.search,q.terms)*2+CASE WHEN s.search@@q.terms THEN .12 ELSE 0 END+
  coalesce(ts_rank_cd(to_tsvector('english',correction.statement),q.terms)*3,0))+
  CASE WHEN e.dimensions=$5 AND $5>0 THEN coalesce(greatest(0,1-(e.value <=> $4::vector)),0) ELSE 0 END score,
  linked.ids projects, linked.project_ids, s.remote_id
  FROM sources s JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection) CROSS JOIN q LEFT JOIN embeddings e ON (e.owner,e.source,e.content_hash,e.model)=(s.owner,s.id,s.content_hash,$3)
  LEFT JOIN LATERAL(SELECT coalesce(array_agg(DISTINCT x.entity::text ORDER BY x.entity::text),'{}') ids,
  coalesce(array_agg(DISTINCT x.entity::text ORDER BY x.entity::text) FILTER (WHERE e.kind IN('project','repository')),'{}') project_ids
  FROM source_entities x LEFT JOIN entities e ON (e.owner,e.id)=(x.owner,x.entity) WHERE (x.owner,x.source)=(s.owner,s.id) AND `+activeRelationship+`) linked ON true
  LEFT JOIN LATERAL(SELECT statement FROM memories m WHERE (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL AND provenance='user' ORDER BY m.created_at DESC,m.id LIMIT 1) correction ON true
  LEFT JOIN LATERAL(SELECT string_agg(m.statement, E'\n') AS statement FROM memories m WHERE (m.owner,m.source)=(s.owner,s.id) AND m.invalidated_at IS NULL AND m.fact_type=ANY($6::text[])) imported ON true
  WHERE s.owner=$1 AND NOT s.suppressed)
 SELECT id,title,score FROM ranked WHERE score>.11 ORDER BY score DESC,occurred_at DESC NULLS LAST,provider,remote_id,id LIMIT 24`,
			fx.user.owner, []string{"zirconiummarker00", "compaction"}, "ollama:"+embedModelName+"@"+embedDigest, qVec, 384, []string{"decision"}))
		t.Log("EXPLAIN projectTimeline relatedSources:\n" + explainQuery(t, a, "projectTimeline",
			`WITH linked AS (`+memory.RelatedSourcesSQL+`),
 timeline AS (`+memory.TimelineFields+` FROM linked s `+memory.TimelineJoins+` LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id))
 SELECT count(*) FROM timeline`, fx.user.owner, fx.largeProjectID))
		t.Log("EXPLAIN memoryList:\n" + explainQuery(t, a, "memoryList",
			`WITH visible AS (
 SELECT m.*,s.title AS source_title,s.url,coalesce(m.fact_at,s.occurred_at,m.created_at) AS occurred_at,d.resolution,d.owner_confirmed,coalesce(d.replacement,m.superseded_by) AS replacement
 FROM memories m LEFT JOIN sources s ON (s.owner,s.id)=(m.owner,m.source) LEFT JOIN memory_decisions d ON (d.owner,d.id)=(m.owner,m.id)
 WHERE m.owner=$1 AND (s.id IS NULL OR NOT s.suppressed) AND m.invalidated_at IS NULL)
 SELECT count(*) FROM (SELECT * FROM visible ORDER BY occurred_at DESC,created_at DESC,id LIMIT 100 OFFSET 0) x`, fx.user.owner))
	}

	if os.Getenv("PROFILE_QUERY_TIMEOUT_MS") != "" {
		_, _ = a.db.Exec(ctx, "ALTER DATABASE continuum_test RESET statement_timeout")
		a.db.Reset()
	}

	// 5b. Measure import queue ingestion + rule/embedding enrichment throughput (40 conversations x 4 messages = 160 messages).
	const convRecord = `{"title":"Scale import chat","mapping":{"u1":{"message":{"id":"u1","author":{"role":"user"},"content":{"parts":["Project: org/project-00\nWe decided to use PostgreSQL for durable queue storage."]}}},"a1":{"parent":"u1","message":{"id":"a1","author":{"role":"assistant"},"content":{"parts":["Acknowledged. Queue storage will use PostgreSQL."]}}},"u2":{"parent":"a1","message":{"id":"u2","author":{"role":"user"},"content":{"parts":["I prefer concise benchmark tables in status reports."]}}},"a2":{"parent":"u2","message":{"id":"a2","author":{"role":"assistant"},"content":{"parts":["Noted."]}}}}}`
	exportJSON := []byte("[" + strings.Repeat(convRecord+",", 39) + convRecord + "]")
	importID := uploadFixture(t, fx.user, "chatgpt", "scale-export.json", exportJSON, 201, "")
	fx.user.call("POST", "imports/"+importID+"/start", importOptions{All: true, Extract: true}, 200, nil)
	embedHTTPCalls.Store(0)
	importStart := time.Now()
	drainImport(t, a, fx.user.owner, importID, "completed")
	t.Logf("workImport (40 convs / 160 msgs + embeddings): elapsed=%s embedHTTPCalls=%d", time.Since(importStart), embedHTTPCalls.Load())

	// 6. Measure embedding rebuild throughput (96 unembedded sources).
	var rebuildConn string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,account,status) VALUES($1,'demo','rebuild@example.test','connected') RETURNING id`, fx.user.owner).Scan(&rebuildConn); err != nil {
		t.Fatal(err)
	}
	for i := range 96 {
		body := fmt.Sprintf("Rebuild embedding target document %03d", i)
		if _, err := a.db.Exec(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,'note',$4,$5,'/?view=memory',now(),'{}'::jsonb,$6)`,
			fx.user.owner, rebuildConn, fmt.Sprintf("rb-%03d", i), fmt.Sprintf("Rebuild %03d", i), body, digest([]byte(body))); err != nil {
			t.Fatal(err)
		}
	}
	embedHTTPCalls.Store(0)
	rebuildStart := time.Now()
	for {
		err := a.rebuildEmbeddings(ctx, fx.user.owner, rebuildConn, embedModelName)
		if err == nil {
			break
		}
		if err != continueEmbedding {
			t.Fatalf("rebuildEmbeddings failed: %v", err)
		}
	}
	t.Logf("rebuildEmbeddings (96 sources): elapsed=%s embedHTTPCalls=%d", time.Since(rebuildStart), embedHTTPCalls.Load())

	// 7. Measure unchanged file scan on 500 files (~2,000 bytes each, matching BenchmarkUnchangedFileScan scale).
	root := t.TempDir()
	t.Setenv("CONTINUUM_FILES_OWNER", fx.user.owner)
	t.Setenv("CONTINUUM_FILES_PATH", root)
	docBody := []byte(strings.Repeat("Unchanged project documentation line for hashing benchmark.\n", 32))
	for i := range 500 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("doc-%04d.md", i)), docBody, 0600); err != nil {
			t.Fatal(err)
		}
	}
	connector := filesConnector{}
	firstBatch, err := connector.sync(ctx, connection{Owner: fx.user.owner}, "")
	if err != nil || len(firstBatch.Sources) != 500 {
		t.Fatalf("initial file scan: sources=%d err=%v", len(firstBatch.Sources), err)
	}
	scanStart := time.Now()
	unchangedBatch, err := connector.sync(ctx, connection{Owner: fx.user.owner, Cursor: firstBatch.Cursor}, "")
	if err != nil || len(unchangedBatch.Sources) != 0 {
		t.Fatalf("unchanged file scan: sources=%d err=%v", len(unchangedBatch.Sources), err)
	}
	t.Logf("filesConnector.sync unchanged (500 files, %.2f MB): elapsed=%s", float64(len(docBody)*500)/(1024*1024), time.Since(scanStart))

	// 8. Verify isolation: other owner gets zero hits for planted token.
	var otherRes struct {
		Results []searchResult `json:"results"`
	}
	fx.other.call("POST", "memory/search", map[string]any{"question": "zirconiummarker00"}, 200, &otherRes)
	if len(otherRes.Results) != 0 {
		t.Fatalf("cross-owner leakage in scale corpus: %+v", otherRes.Results)
	}

	// 9. Verify owner/source revision cache invalidation on direct source/embedding mutation.
	var cacheBefore, cacheAfter struct {
		RetrievalStatus string `json:"retrieval_status"`
		Warning         string `json:"warning"`
	}
	fx.user.call("POST", "memory/search", map[string]any{"question": "zirconiummarker00"}, 200, &cacheBefore)
	if cacheBefore.RetrievalStatus != "hybrid" {
		t.Fatalf("expected cached hybrid status before mutation, got %+v", cacheBefore)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'cache-inval-1','note','Cache Invalidation Check','Unembedded source triggers invalidation','/?view=memory',now(),'{}'::jsonb,'cache-inval-hash')`,
		fx.user.owner, fx.connections["files"]); err != nil {
		t.Fatal(err)
	}
	fx.user.call("POST", "memory/search", map[string]any{"question": "zirconiummarker00"}, 200, &cacheAfter)
	if cacheAfter.RetrievalStatus != "partial" {
		t.Fatalf("expected cache invalidation to detect new unembedded source (partial), got %+v", cacheAfter)
	}
}
