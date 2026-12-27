package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalModelDiscoveryAndRemoteGuard(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")
	t.Setenv("OLLAMA_MAX_MODEL_BYTES", "3500000000")
	t.Setenv("CLOUD_MODEL_NAME", "fixture-cloud")
	t.Setenv("CLOUD_MODEL_KEY", "synthetic-secret")
	t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")

	var mu sync.Mutex
	cloudHits := 0
	ollamaDown := false
	remoteAlias := false

	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cloud.example.test" {
			mu.Lock()
			cloudHits++
			mu.Unlock()
			return nil, errors.New("unexpected silent cloud request")
		}
		if ollamaDown {
			return nil, errors.New("dial tcp 127.0.0.1:11434: connection refused")
		}
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[
				{"name":"all-minilm:latest","size":45960996,"digest":"1b226e2802dbb772b5fc32a58f103ca1804ef7501331012de126ab22f67475ef","capabilities":["embedding"],"details":{"parameter_size":"23M","family":"bert","quantization_level":"F16","context_length":512,"embedding_length":384}},
				{"name":"nomic-embed-text:latest","size":274302450,"digest":"0a109f422b47e3a30ba2b10eca18548e944e8a23073ee3f3e947efcf3c45599f","capabilities":["embedding"],"details":{"parameter_size":"137M","family":"nomic-bert","quantization_level":"F16","context_length":8192,"embedding_length":768}},
				{"name":"qwen3:4b","size":2497293931,"digest":"359d7dd4bcdaabc1234567890abcdef1234567890abcdef1234567890abcdef","capabilities":["completion","tools","thinking"],"details":{"parameter_size":"4.0B","family":"qwen3","quantization_level":"Q4_K_M","context_length":262144}},
				{"name":"qwen3:8b","size":5200000000,"digest":"459d7dd4bcdaabc1234567890abcdef1234567890abcdef1234567890abcdef","capabilities":["completion"],"details":{"parameter_size":"8.0B","family":"qwen3","quantization_level":"Q4_K_M"}},
				{"name":"gpt-oss:120b-cloud","size":0,"digest":"559d7dd4bcdaabc1234567890abcdef1234567890abcdef1234567890abcdef","capabilities":["completion"]},
				{"name":"proxy-local:latest","size":1024,"digest":"659d7dd4bcdaabc1234567890abcdef1234567890abcdef1234567890abcdef","remote_host":"https://remote.example.test"}
			]}`), nil
		case "/api/show":
			var req struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			if remoteAlias || strings.Contains(req.Model, "proxy") {
				return respond(200, `{"remote_host":"https://remote.example.test","remote_model":"cloud-upstream"}`), nil
			}
			if req.Model == "missing:7b" {
				return respond(404, `{"error":"model not found"}`), nil
			}
			return respond(200, `{}`), nil
		default:
			return respond(404, `{}`), nil
		}
	})

	// Reject cloud-proxied model names on save.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "gpt-oss:120b-cloud"}, 400, nil)
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed:cloud"}, 400, nil)

	type settingsLifecycleResp struct {
		settings
		Lifecycle *modelLifecycle `json:"lifecycle"`
	}
	var resp settingsLifecycleResp
	owner.call("GET", "settings?lifecycle=1", nil, 200, &resp)
	if resp.Lifecycle == nil {
		t.Fatal("expected lifecycle payload when lifecycle=1")
	}
	lc := resp.Lifecycle
	if !lc.OllamaReachable || lc.RecommendedModel != "qwen3:4b" {
		t.Fatalf("unexpected discovery state: %+v", lc)
	}
	if len(lc.ChatModels) != 2 || len(lc.EmbeddingModels) != 2 {
		t.Fatalf("expected 2 local chat models and 2 local embedding models (excluding cloud/remote), got chat=%+v embed=%+v", lc.ChatModels, lc.EmbeddingModels)
	}
	for _, m := range lc.ChatModels {
		if m.Name == "qwen3:4b" && (!m.FitsMemoryBudget || !m.Recommended) {
			t.Fatalf("expected qwen3:4b to fit budget and be recommended: %+v", m)
		}
		if m.Name == "qwen3:8b" && m.FitsMemoryBudget {
			t.Fatalf("expected qwen3:8b (5.2GB) to exceed 3.5GB budget: %+v", m)
		}
	}
	if lc.SelectedModel.Status != "auto" || lc.SelectedModel.Effective != "qwen3:4b" {
		t.Fatalf("expected auto-selected qwen3:4b, got %+v", lc.SelectedModel)
	}
	if lc.Embedding.Status != "none" {
		t.Fatalf("expected embedding status none, got %+v", lc.Embedding)
	}

	// Missing configured model is explicitly reported.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "missing:7b", "embeddingModel": "missing-embed"}, 200, nil)
	owner.call("GET", "settings?lifecycle=1", nil, 200, &resp)
	if resp.Lifecycle.SelectedModel.Status != "missing" || resp.Lifecycle.Embedding.Status != "missing" {
		t.Fatalf("expected missing status for unpulled models, got chat=%+v embed=%+v", resp.Lifecycle.SelectedModel, resp.Lifecycle.Embedding)
	}

	// Remote proxy via /api/show is blocked even if model name looks local.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": "qwen3:4b", "embeddingModel": "all-minilm"}, 200, nil)
	remoteAlias = true
	owner.call("GET", "settings?lifecycle=1", nil, 200, &resp)
	if resp.Lifecycle.SelectedModel.Status != "remote_blocked" || resp.Lifecycle.Embedding.Status != "remote_blocked" {
		t.Fatalf("expected remote_blocked when /api/show returns remote_host, got chat=%+v embed=%+v", resp.Lifecycle.SelectedModel, resp.Lifecycle.Embedding)
	}
	remoteAlias = false

	// Unreachable Ollama reports unreachable without falling back to cloud.
	ollamaDown = true
	owner.call("GET", "settings?lifecycle=1", nil, 200, &resp)
	if resp.Lifecycle.OllamaReachable || resp.Lifecycle.SelectedModel.Status != "unreachable" || resp.Lifecycle.Embedding.Status != "unreachable" {
		t.Fatalf("expected unreachable status when Ollama is down, got %+v", resp.Lifecycle)
	}

	// Non-local OLLAMA_URL is blocked.
	ollamaDown = false
	t.Setenv("OLLAMA_URL", "https://remote-ollama.example.test:11434")
	owner.call("GET", "settings?lifecycle=1", nil, 200, &resp)
	if resp.Lifecycle.OllamaReachable || !strings.Contains(resp.Lifecycle.OllamaError, "local endpoint") {
		t.Fatalf("expected non-local OLLAMA_URL to be blocked, got %+v", resp.Lifecycle)
	}

	if cloudHits != 0 {
		t.Fatalf("expected 0 cloud requests during local discovery/lifecycle checks, got %d", cloudHits)
	}
}

func TestEmbeddingModelSwitchReindexAndDimensionIsolation(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	other := register(t, a)
	ctx := t.Context()
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")
	t.Setenv("CLOUD_MODEL_NAME", "fixture-cloud")
	t.Setenv("CLOUD_MODEL_KEY", "synthetic-secret")
	t.Setenv("CLOUD_MODEL_URL", "https://cloud.example.test/chat")
	t.Setenv("CLOUD_MODEL_CENTS_PER_CALL", "2")

	// Seed 3 active sources across heterogeneous connections (gmail connected, files connected, continuum paused) + 1 suppressed source.
	var gmailConn, filesConn, continuumConn, suppressedSrc string
	err := a.db.QueryRow(ctx, `WITH
 g AS (INSERT INTO connections(owner,provider,status) VALUES($1,'gmail','connected') RETURNING id),
 f AS (INSERT INTO connections(owner,provider,status,config) VALUES($1,'files','connected','{"hostSync":true}') RETURNING id),
 c AS (INSERT INTO connections(owner,provider,status) VALUES($1,'continuum','paused') RETURNING id),
 s1 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,g.id,'mail-1','mail','Phoenix Battery Vendor','Meridian Power supplies the Phoenix rover battery pack.','',now(),'{}','h1' FROM g),
 s2 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,f.id,'file-1','local_file','Telemetry Protocol','Atlas uses protobuf telemetry frames over UART.','',now(),'{}','h2' FROM f),
 s3 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,c.id,'note-1','user_note','Deployment Window','Freeze production releases every Friday at noon.','',now(),'{}','h3' FROM c),
 s4 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash,suppressed)
   SELECT $1,g.id,'mail-sup','mail','Suppressed Note','Hidden secret suppressed note.','',now(),'{}','h4',true FROM g RETURNING id)
 SELECT g.id,f.id,c.id,s4.id FROM g,f,c,s4`, owner.owner).Scan(&gmailConn, &filesConn, &continuumConn, &suppressedSrc)
	if err != nil {
		t.Fatal(err)
	}
	_ = gmailConn
	_ = filesConn
	_ = continuumConn
	_ = suppressedSrc

	var mu sync.Mutex
	ollamaDown := false
	cloudHits := 0
	overrideDim := map[string]int{} // allows simulating in-place dimension change on same digest

	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cloud.example.test" {
			mu.Lock()
			cloudHits++
			mu.Unlock()
			return nil, errors.New("unexpected cloud call")
		}
		if ollamaDown {
			return nil, errors.New("connection refused")
		}
		switch r.URL.Path {
		case "/api/tags":
			largeDim := 8
			mu.Lock()
			if d, ok := overrideDim["embed-large"]; ok {
				largeDim = d
			}
			mu.Unlock()
			return respond(200, fmt.Sprintf(`{"models":[
				{"name":"embed-small:latest","size":45000000,"digest":"1111111111111111111111111111111111111111","capabilities":["embedding"],"details":{"embedding_length":4}},
				{"name":"embed-large:latest","size":274000000,"digest":"2222222222222222222222222222222222222222","capabilities":["embedding"],"details":{"embedding_length":%d}}
			]}`, largeDim)), nil
		case "/api/show":
			var req struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			if strings.Contains(req.Model, "missing") {
				return respond(404, `{"error":"not found"}`), nil
			}
			return respond(200, `{}`), nil
		case "/api/embed":
			var req struct {
				Model string `json:"model"`
				Input string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			dim := 4
			if strings.Contains(req.Model, "large") {
				dim = 8
			}
			mu.Lock()
			if d, ok := overrideDim[req.Model]; ok {
				dim = d
			}
			mu.Unlock()
			vec := make([]float32, dim)
			lower := strings.ToLower(req.Input)
			if strings.Contains(lower, "battery") || strings.Contains(lower, "meridian") {
				vec[0] = 1
			} else if strings.Contains(lower, "telemetry") || strings.Contains(lower, "protobuf") {
				vec[1] = 1
			} else {
				vec[2] = 1
			}
			raw, _ := json.Marshal(map[string]any{"embeddings": [][]float32{vec}})
			return respond(200, string(raw)), nil
		default:
			return respond(404, `{}`), nil
		}
	})

	// 1. Configure embed-small (4-dim). saveSettings must automatically enqueue embed jobs for all 3 connections.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed-small"}, 200, nil)

	type lifecycleResp struct {
		Lifecycle *modelLifecycle `json:"lifecycle"`
	}
	var lc lifecycleResp
	owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
	if lc.Lifecycle.Embedding.Status != "rebuilding" || lc.Lifecycle.Embedding.TotalSources != 3 || lc.Lifecycle.Embedding.IndexedSources != 0 || lc.Lifecycle.Embedding.ActiveJobs != 3 {
		t.Fatalf("expected rebuilding 0/3 with 3 active embed jobs, got %+v", lc.Lifecycle.Embedding)
	}

	// Owner isolation: other user must not see owner's jobs or sources.
	var otherLC lifecycleResp
	other.call("GET", "settings?lifecycle=1", nil, 200, &otherLC)
	if otherLC.Lifecycle.Embedding.TotalSources != 0 || otherLC.Lifecycle.Embedding.ActiveJobs != 0 || len(otherLC.Lifecycle.Embedding.StoredGroups) != 0 {
		t.Fatalf("lifecycle leaked cross-owner data: %+v", otherLC.Lifecycle.Embedding)
	}

	// While embeddings are rebuilding (0/3), search stays usable via BM25 keyword fallback and explicitly marks rebuilding.
	type searchResp struct {
		Status          string         `json:"status"`
		Answer          string         `json:"answer"`
		Warning         string         `json:"warning"`
		FallbackReason  string         `json:"fallback_reason"`
		RetrievalStatus string         `json:"retrieval_status"`
		Results         []searchResult `json:"results"`
	}
	var duringRebuild searchResp
	owner.call("POST", "memory/search", map[string]string{"question": "Who supplies the Phoenix rover battery?"}, 200, &duringRebuild)
	if len(duringRebuild.Results) == 0 || !strings.Contains(duringRebuild.Results[0].Body, "Meridian Power") {
		t.Fatalf("expected keyword fallback during rebuild to return Meridian Power: %+v", duringRebuild)
	}
	if duringRebuild.RetrievalStatus != "rebuilding" || !strings.Contains(duringRebuild.Warning, "0/3") {
		t.Fatalf("expected explicit rebuilding status and 0/3 warning, got status=%q warning=%q", duringRebuild.RetrievalStatus, duringRebuild.Warning)
	}

	// Process 1 embed job (partial progress: 1/3).
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
	if lc.Lifecycle.Embedding.Status != "rebuilding" || lc.Lifecycle.Embedding.IndexedSources != 1 || lc.Lifecycle.Embedding.ActiveJobs != 2 {
		t.Fatalf("expected partial rebuilding 1/3 with 2 active jobs, got %+v", lc.Lifecycle.Embedding)
	}

	// Process remaining 2 embed jobs.
	for i := 0; i < 4; i++ {
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
	if lc.Lifecycle.Embedding.Status != "ready" || lc.Lifecycle.Embedding.IndexedSources != 3 || lc.Lifecycle.Embedding.Dimension != 4 || lc.Lifecycle.Embedding.Percent != 100 {
		t.Fatalf("expected ready 3/3 4-dim after worker finishes, got %+v", lc.Lifecycle.Embedding)
	}

	// Search is now healthy hybrid with empty warning.
	var healthy searchResp
	owner.call("POST", "memory/search", map[string]string{"question": "Who supplies the Phoenix rover battery?"}, 200, &healthy)
	if healthy.RetrievalStatus != "hybrid" || healthy.Warning != "" || len(healthy.Results) == 0 {
		t.Fatalf("expected healthy hybrid search with no warning, got %+v", healthy)
	}

	// 2. Switch to embed-large (8-dim). Incompatible 4-dim vectors remain isolated and never crash pgvector.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed-large"}, 200, nil)
	owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
	if lc.Lifecycle.Embedding.Status != "rebuilding" || lc.Lifecycle.Embedding.Dimension != 8 || lc.Lifecycle.Embedding.IndexedSources != 0 {
		t.Fatalf("expected rebuilding for 8-dim embed-large, got %+v", lc.Lifecycle.Embedding)
	}

	// Search during 4-dim -> 8-dim transition must NOT mix dimensions and must return keyword results + rebuilding warning.
	var switching searchResp
	owner.call("POST", "memory/search", map[string]string{"question": "What telemetry protocol does Atlas use?"}, 200, &switching)
	if len(switching.Results) == 0 || !strings.Contains(switching.Results[0].Body, "protobuf") {
		t.Fatalf("expected keyword fallback during dimension transition, got %+v", switching)
	}
	if switching.RetrievalStatus != "rebuilding" || !strings.Contains(switching.Warning, "without mixing prior dimensions") {
		t.Fatalf("expected dimension-safe rebuilding warning, got status=%q warning=%q", switching.RetrievalStatus, switching.Warning)
	}

	// Finish building 8-dim embeddings.
	for i := 0; i < 4; i++ {
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
	if lc.Lifecycle.Embedding.Status != "ready" || lc.Lifecycle.Embedding.Dimension != 8 || lc.Lifecycle.Embedding.IndexedSources != 3 || len(lc.Lifecycle.Embedding.StoredGroups) != 2 {
		t.Fatalf("expected ready 8-dim and 2 isolated storedGroups (4-dim and 8-dim), got %+v", lc.Lifecycle.Embedding)
	}

	// 3. Simulate same-model stored dimension mismatch (e.g. embed-large now returns 12 dims while DB holds 8 dims under same digest).
	mu.Lock()
	overrideDim["embed-large"] = 12
	mu.Unlock()
	var mismatch searchResp
	owner.call("POST", "memory/search", map[string]string{"question": "When is the production freeze?"}, 200, &mismatch)
	if len(mismatch.Results) == 0 || !strings.Contains(mismatch.Results[0].Body, "Friday") {
		t.Fatalf("expected keyword fallback on dimension mismatch, got %+v", mismatch)
	}
	if mismatch.RetrievalStatus != "degraded_dimension_mismatch" || !strings.Contains(mismatch.Warning, "different dimension") {
		t.Fatalf("expected degraded_dimension_mismatch warning, got %+v", mismatch)
	}

	// Explicit reindex recovers mismatched vectors cleanly.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed-large", "reindex": true}, 200, nil)
	for i := 0; i < 4; i++ {
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var repaired searchResp
	owner.call("POST", "memory/search", map[string]string{"question": "When is the production freeze?"}, 200, &repaired)
	if repaired.RetrievalStatus != "hybrid" || repaired.Warning != "" {
		t.Fatalf("expected reindex to repair dimension mismatch to hybrid, got %+v", repaired)
	}

	// 4. Missing embedding model and unreachable Ollama keep retrieval usable via BM25 without cloud leaks.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "missing-embed"}, 200, nil)
	var missingEmbed searchResp
	owner.call("POST", "memory/search", map[string]string{"question": "Meridian Power battery"}, 200, &missingEmbed)
	if missingEmbed.RetrievalStatus != "degraded_model_unavailable" || len(missingEmbed.Results) == 0 {
		t.Fatalf("expected degraded_model_unavailable with keyword hits, got %+v", missingEmbed)
	}

	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed-large"}, 200, nil)
	ollamaDown = true
	var offline searchResp
	owner.call("POST", "memory/search", map[string]string{"question": "Meridian Power battery"}, 200, &offline)
	if offline.RetrievalStatus != "degraded_unavailable" || len(offline.Results) == 0 {
		t.Fatalf("expected degraded_unavailable with keyword hits when Ollama is down, got %+v", offline)
	}

	if cloudHits != 0 {
		t.Fatalf("unexpected silent cloud fallback calls: %d", cloudHits)
	}
}

func TestRebuildEmbeddingsMultiBatchPagination(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	ctx := t.Context()
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")

	var connID string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,status) VALUES($1,'gmail','connected') RETURNING id`, owner.owner).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		if _, err := a.db.Exec(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,'mail',$4,$5,'',now(),'{}',$6)`,
			owner.owner, connID, fmt.Sprintf("r-%d", i), fmt.Sprintf("Source %d", i), fmt.Sprintf("Body content %d", i), fmt.Sprintf("h-%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"all-minilm:latest","digest":"1111111111111111111111111111111111111111","capabilities":["embedding"],"details":{"embedding_length":4}}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/embed":
			return respond(200, `{"embeddings":[[0.5,0.5,0.5,0.5]]}`), nil
		default:
			return respond(404, `{}`), nil
		}
	})

	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "all-minilm"}, 200, nil)
	// First worker pass indexes 24 sources and reschedules with continueEmbedding; second pass finishes remaining 6.
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	var indexed int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE owner=$1`, owner.owner).Scan(&indexed); err != nil || indexed != 24 {
		t.Fatalf("expected 24 embeddings after first batch, got %d (%v)", indexed, err)
	}
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE owner=$1`, owner.owner).Scan(&indexed); err != nil || indexed != 30 {
		t.Fatalf("expected 30 embeddings after second batch, got %d (%v)", indexed, err)
	}
}

func TestRebuildEmbeddingsPreservesReindexWhenJobRunning(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	ctx := t.Context()
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")

	var connID string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,status) VALUES($1,'gmail','connected') RETURNING id`, owner.owner).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := a.db.Exec(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,'mail',$4,$5,'',now(),'{}',$6)`,
			owner.owner, connID, fmt.Sprintf("r-%d", i), fmt.Sprintf("Source %d", i), fmt.Sprintf("Body content %d", i), fmt.Sprintf("h-%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	var inFlight, maxInFlight, embedACalls, embedBCalls atomic.Int32
	firstStarted := make(chan struct{})
	var firstOnce sync.Once
	releaseFirst := make(chan struct{})

	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[
				{"name":"embed-a:latest","digest":"1111111111111111111111111111111111111111","capabilities":["embedding"],"details":{"embedding_length":4}},
				{"name":"embed-b:latest","digest":"2222222222222222222222222222222222222222","capabilities":["embedding"],"details":{"embedding_length":4}}
			]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/embed":
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)

			var req struct {
				Model string `json:"model"`
				Input any    `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			count := 1
			if arr, ok := req.Input.([]any); ok && len(arr) > 0 {
				count = len(arr)
			}
			if strings.Contains(req.Model, "embed-a") {
				embedACalls.Add(1)
				firstOnce.Do(func() {
					close(firstStarted)
					select {
					case <-releaseFirst:
					case <-time.After(5 * time.Second):
					}
				})
			} else if strings.Contains(req.Model, "embed-b") {
				embedBCalls.Add(1)
			}
			vecs := make([][]float32, count)
			for i := range vecs {
				vecs[i] = []float32{0.5, 0.5, 0.5, 0.5}
			}
			raw, _ := json.Marshal(map[string]any{"embeddings": vecs})
			return respond(200, string(raw)), nil
		default:
			return respond(404, `{}`), nil
		}
	})

	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed-a"}, 200, nil)

	// Start Worker 1 via workOne and pause it mid-batch inside /api/embed for embed-a.
	worker1Err := make(chan error, 1)
	go func() {
		worker1Err <- a.workOne(ctx)
	}()
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Worker 1 to enter /api/embed")
	}

	// While Worker 1 is mid-batch, switch to embed-b and then request an explicit reindex.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed-b"}, 200, nil)
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "embed-b", "reindex": true}, 200, nil)

	// Lease must remain held by Worker 1 with incremented generation so no sibling worker runs concurrently.
	var leased bool
	var gen int64
	if err := a.db.QueryRow(ctx, `SELECT lease_token IS NOT NULL AND lease_until > now(), generation
 FROM jobs WHERE owner=$1 AND kind='embed' AND target=$2 AND active`, owner.owner, connID).Scan(&leased, &gen); err != nil {
		t.Fatal(err)
	}
	if !leased || gen != 2 {
		t.Fatalf("expected active lease to remain intact with generation=2, got leased=%v gen=%d", leased, gen)
	}

	// Competing workers in the pool must not claim the leased job while Worker 1 is still mid-batch.
	for i := 0; i < 2; i++ {
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("expected no duplicate concurrent embed execution, maxInFlight=%d", got)
	}
	if got := embedBCalls.Load(); got != 0 {
		t.Fatalf("expected no embed-b calls before Worker 1 released lease, got %d", got)
	}

	// Release Worker 1 so embedConnection and finishJob complete; job must stay active and re-queued immediately.
	close(releaseFirst)
	if err := <-worker1Err; err != nil {
		t.Fatal(err)
	}
	var active, hasLease bool
	var attempts int
	if err := a.db.QueryRow(ctx, `SELECT active, lease_token IS NOT NULL, attempts FROM jobs WHERE owner=$1 AND kind='embed' AND target=$2`,
		owner.owner, connID).Scan(&active, &hasLease, &attempts); err != nil {
		t.Fatal(err)
	}
	if !active || hasLease || attempts != 0 {
		t.Fatalf("expected re-queued embed job after mid-flight reindex, got active=%v hasLease=%v attempts=%d", active, hasLease, attempts)
	}

	// Next worker pass picks up the re-queued job and indexes all sources with embed-b.
	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	var indexedB int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM embeddings WHERE owner=$1 AND model='ollama:embed-b:latest@2222222222222222222222222222222222222222'`, owner.owner).Scan(&indexedB); err != nil || indexedB != 3 {
		t.Fatalf("expected 3 embeddings for embed-b after reindex pass, got %d (%v)", indexedB, err)
	}
	if err := a.db.QueryRow(ctx, `SELECT active FROM jobs WHERE owner=$1 AND kind='embed' AND target=$2`, owner.owner, connID).Scan(&active); err != nil || active {
		t.Fatalf("expected embed job to deactivate after converging on embed-b, active=%v err=%v", active, err)
	}
	if maxInFlight.Load() != 1 || embedACalls.Load() == 0 || embedBCalls.Load() != 1 {
		t.Fatalf("unexpected concurrency/call counts: maxInFlight=%d embedA=%d embedB=%d", maxInFlight.Load(), embedACalls.Load(), embedBCalls.Load())
	}
}

func TestEmbeddingDenominatorsAndResolvedErrorLifecycle(t *testing.T) {
	a := fixtureApp(t)
	owner := register(t, a)
	ctx := t.Context()
	t.Setenv("OLLAMA_URL", "http://127.0.0.1:11434")

	var gmailConn, disconnectedConn, filesNoHostSync string
	if err := a.db.QueryRow(ctx, `WITH
 g AS (INSERT INTO connections(owner,provider,status) VALUES($1,'gmail','connected') RETURNING id),
 d AS (INSERT INTO connections(owner,provider,status) VALUES($1,'github','disconnected') RETURNING id),
 f AS (INSERT INTO connections(owner,provider,status,config) VALUES($1,'files','connected','{}') RETURNING id),
 s1 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,g.id,'mail-1','mail','Alpha Battery','Meridian Power supplies the Alpha battery pack.','',now(),'{}','h1' FROM g),
 s2 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,g.id,'mail-2','mail','Beta Telemetry','Protobuf frames travel over UART.','',now(),'{}','h2' FROM g),
 s3 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,g.id,'mail-empty','mail','   ',E'\n\t ','',now(),'{}','h3' FROM g),
 s4 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,d.id,'mail-disc','mail','Disconnected Source','Unembeddable disconnected connection body.','',now(),'{}','h4' FROM d),
 s5 AS (INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
   SELECT $1,f.id,'file-local','local_file','Local File','Unembeddable files connection without hostSync.','',now(),'{}','h5' FROM f)
 SELECT g.id,d.id,f.id FROM g,d,f`, owner.owner).Scan(&gmailConn, &disconnectedConn, &filesNoHostSync); err != nil {
		t.Fatal(err)
	}
	_ = filesNoHostSync

	var failEmbed atomic.Bool
	a.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tags":
			return respond(200, `{"models":[{"name":"all-minilm:latest","digest":"1111111111111111111111111111111111111111","capabilities":["embedding"],"details":{"embedding_length":4}}]}`), nil
		case "/api/show":
			return respond(200, `{}`), nil
		case "/api/embed":
			if failEmbed.Load() {
				return respond(500, `{"error":"temporary embed failure"}`), nil
			}
			return respond(200, `{"embeddings":[[0.5,0.5,0.5,0.5]]}`), nil
		default:
			return respond(404, `{}`), nil
		}
	})

	// 1. Only the 2 non-empty sources on the embeddable connection count toward TotalSources and ActiveJobs.
	failEmbed.Store(true)
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "all-minilm"}, 200, nil)

	type lifecycleResp struct {
		Lifecycle *modelLifecycle `json:"lifecycle"`
	}
	getEmbeddingLifecycle := func() embeddingLifecycleStatus {
		var lc lifecycleResp
		owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
		return lc.Lifecycle.Embedding
	}
	emb := getEmbeddingLifecycle()
	if emb.TotalSources != 2 || emb.ActiveJobs != 1 || emb.PendingSources != 2 {
		t.Fatalf("expected 2 embeddable sources and 1 active job, got %+v", emb)
	}

	// 2. Drive the embed job through 5 failures so a historical failed job exists.
	for i := 0; i < 5; i++ {
		if _, err := a.db.Exec(ctx, `UPDATE jobs SET available_at=now() WHERE owner=$1 AND kind='embed' AND active`, owner.owner); err != nil {
			t.Fatal(err)
		}
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	emb = getEmbeddingLifecycle()
	if emb.Status != "partial" || emb.FailedJobs != 1 || emb.LastError == "" {
		t.Fatalf("expected partial status with 1 failed job and lastError, got %+v", emb)
	}

	// Also insert an old failed job for the disconnected connection AND a connected sourceless connection
	// to verify neither pollutes FailedJobs/LastError during rebuilding/none.
	var sourcelessConn string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,status) VALUES($1,'calendar','connected') RETURNING id`, owner.owner).Scan(&sourcelessConn); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO jobs(owner,kind,target,active,error,created_at) VALUES
 ($1,'embed',$2,false,'old disconnected failure',now()-interval '1 hour'),
 ($1,'embed',$3,false,'sourceless connection failure',now()-interval '30 minutes')`,
		owner.owner, disconnectedConn, sourcelessConn); err != nil {
		t.Fatal(err)
	}

	// Insert incompatible 8-dim embeddings on the disconnected source and a memory-suppressed source;
	// neither may pollute StoredGroups or trigger dimension_mismatch.
	var suppressedSrc string
	if err := a.db.QueryRow(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,'mail-suppressed','mail','Suppressed','Suppressed body','',now(),'{}','hs') RETURNING id`, owner.owner, gmailConn).Scan(&suppressedSrc); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO memory_suppressions(owner,source) VALUES($1,$2)`, owner.owner, suppressedSrc); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO embeddings(owner,source,model,content_hash,dimensions,value)
 SELECT $1,id,'ollama:old-8d:latest@3333333333333333333333333333333333333333',content_hash,8,'[1,0,0,0,0,0,0,0]'::vector
 FROM sources WHERE owner=$1 AND remote_id IN('mail-disc','mail-suppressed')`, owner.owner); err != nil {
		t.Fatal(err)
	}

	// 3. Recover Ollama and trigger reindex; active reindex supersedes prior error, and ready leaves zero failedJobs/lastError.
	failEmbed.Store(false)
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "all-minilm", "reindex": true}, 200, nil)
	emb = getEmbeddingLifecycle()
	if emb.Status != "rebuilding" || emb.FailedJobs != 0 || emb.LastError != "" || len(emb.StoredGroups) != 0 {
		t.Fatalf("expected rebuilding with cleared lastError and no unembeddable storedGroups after reindex queued, got %+v", emb)
	}
	var unindexedSearch struct {
		RetrievalStatus string `json:"retrieval_status"`
	}
	// Even with active job temporarily inactive, incompatible vectors on unembeddable sources must not report degraded_dimension_mismatch.
	if _, err := a.db.Exec(ctx, `UPDATE jobs SET active=false WHERE owner=$1 AND kind='embed' AND active`, owner.owner); err != nil {
		t.Fatal(err)
	}
	owner.call("POST", "memory/search", map[string]string{"question": "Alpha battery pack"}, 200, &unindexedSearch)
	if unindexedSearch.RetrievalStatus != "degraded_not_indexed" {
		t.Fatalf("expected degraded_not_indexed instead of dimension mismatch from suppressed/disconnected sources, got %+v", unindexedSearch)
	}
	emb = getEmbeddingLifecycle()
	if emb.Status != "partial" {
		t.Fatalf("expected partial status (not dimension_mismatch) when incompatible embeddings belong only to unembeddable sources, got %+v", emb)
	}
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": "all-minilm", "reindex": true}, 200, nil)

	if err := a.workOne(ctx); err != nil {
		t.Fatal(err)
	}
	emb = getEmbeddingLifecycle()
	if emb.Status != "ready" || emb.TotalSources != 2 || emb.IndexedSources != 2 ||
		emb.PendingSources != 0 || emb.Percent != 100 ||
		emb.FailedJobs != 0 || emb.LastError != "" {
		t.Fatalf("expected ready 2/2 with 0 failedJobs and empty lastError, got %+v", emb)
	}

	// 4. Hybrid search reports clean "hybrid" without partial/degraded warning despite empty-body and non-embeddable sources.
	var searchOut struct {
		RetrievalStatus string         `json:"retrieval_status"`
		Warning         string         `json:"warning"`
		Results         []searchResult `json:"results"`
	}
	owner.call("POST", "memory/search", map[string]string{"question": "Alpha battery pack"}, 200, &searchOut)
	if searchOut.RetrievalStatus != "hybrid" || searchOut.Warning != "" || len(searchOut.Results) == 0 {
		t.Fatalf("expected clean hybrid status with results, got %+v", searchOut)
	}

	// 5. Clearing embeddingModel reports status="none" with cleared FailedJobs/LastError,
	//    and enqueueConnectionEmbedJobTx resets backoff/attempts/error while bumping generation.
	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "embeddingModel": ""}, 200, nil)
	emb = getEmbeddingLifecycle()
	if emb.Status != "none" || emb.FailedJobs != 0 || emb.LastError != "" {
		t.Fatalf("expected status none with cleared error metadata, got %+v", emb)
	}
	if _, err := a.db.Exec(ctx, `INSERT INTO jobs(owner,kind,target,active,available_at,attempts,error,generation)
 VALUES($1,'embed',$2,true,now()+interval '5 minutes',4,'backoff error',1)`, owner.owner, gmailConn); err != nil {
		t.Fatal(err)
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueConnectionEmbedJobTx(ctx, tx, owner.owner, gmailConn); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var readyNow bool
	var attempts int
	var jobErr string
	var gen int64
	if err := a.db.QueryRow(ctx, `SELECT available_at<=now(), attempts, error, generation FROM jobs WHERE owner=$1 AND kind='embed' AND target=$2 AND active`,
		owner.owner, gmailConn).Scan(&readyNow, &attempts, &jobErr, &gen); err != nil {
		t.Fatal(err)
	}
	if !readyNow || attempts != 0 || jobErr != "" || gen != 2 {
		t.Fatalf("expected enqueueConnectionEmbedJobTx to reset backoff and bump generation, got ready=%v attempts=%d err=%q gen=%d", readyNow, attempts, jobErr, gen)
	}
}

func TestLocalModelAndEmbeddingLifecycleLive(t *testing.T) {
	base := strings.TrimSpace(os.Getenv("P212_BENCH_OLLAMA"))
	if base == "" {
		base = strings.TrimSpace(os.Getenv("HOME_TEST_OLLAMA"))
	}
	if base == "" {
		t.Skip("P212_BENCH_OLLAMA / HOME_TEST_OLLAMA is unset")
	}
	t.Setenv("OLLAMA_URL", base)

	a := fixtureApp(t)
	a.client.Timeout = 60 * time.Second
	a.client.Transport = http.DefaultTransport
	owner := register(t, a)
	ctx := t.Context()

	// 1. Measure live model discovery latency & catalog.
	tStart := time.Now()
	type lifecycleResp struct {
		Lifecycle *modelLifecycle `json:"lifecycle"`
	}
	var lc lifecycleResp
	owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
	discoveryMs := time.Since(tStart).Milliseconds()
	if lc.Lifecycle == nil || !lc.Lifecycle.OllamaReachable || len(lc.Lifecycle.EmbeddingModels) == 0 || len(lc.Lifecycle.ChatModels) == 0 {
		t.Fatalf("expected live Ollama chat and embedding models at %s: %+v", base, lc.Lifecycle)
	}
	embedModel := lc.Lifecycle.EmbeddingModels[0].Name
	t.Logf("discovery_ms=%d chat_models=%d embedding_models=%d selected_embed=%s recommended_chat=%s",
		discoveryMs, len(lc.Lifecycle.ChatModels), len(lc.Lifecycle.EmbeddingModels), embedModel, lc.Lifecycle.RecommendedModel)

	// Seed 25 realistic sources for embedding throughput & memory measurement.
	var connID string
	if err := a.db.QueryRow(ctx, `INSERT INTO connections(owner,provider,status,config) VALUES($1,'files','connected','{"hostSync":true}') RETURNING id`, owner.owner).Scan(&connID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		title := fmt.Sprintf("Design note %02d", i)
		body := fmt.Sprintf("Project: Atlas\nModule %d uses local SQLite/Postgres storage with pgvector hybrid retrieval and deterministic validation checks.", i)
		if i == 17 {
			title = "Battery Vendor Decision"
			body = "Project: Atlas\nWe selected Meridian Power as the primary battery pack supplier after thermal testing."
		}
		if _, err := a.db.Exec(ctx, `INSERT INTO sources(owner,connection,remote_id,kind,title,body,url,occurred_at,metadata,content_hash)
 VALUES($1,$2,$3,'local_file',$4,$5,'',now(),'{}',$6)`,
			owner.owner, connID, fmt.Sprintf("doc-%02d", i), title, body, fmt.Sprintf("hash-%02d", i)); err != nil {
			t.Fatal(err)
		}
	}

	// Measure Go heap before & after indexing 25 sources + Ollama /api/ps footprint.
	runtime.GC()
	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	owner.call("PATCH", "settings", map[string]any{"inference": "ollama", "model": lc.Lifecycle.RecommendedModel, "embeddingModel": embedModel}, 200, nil)
	indexStart := time.Now()
	for i := 0; i < 4; i++ {
		if err := a.workOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	indexElapsed := time.Since(indexStart)
	runtime.ReadMemStats(&memAfter)

	owner.call("GET", "settings?lifecycle=1", nil, 200, &lc)
	if lc.Lifecycle.Embedding.Status != "ready" || lc.Lifecycle.Embedding.IndexedSources != 25 || lc.Lifecycle.Embedding.Dimension == 0 {
		t.Fatalf("expected ready 25/25 live embeddings, got %+v", lc.Lifecycle.Embedding)
	}

	// Query Ollama /api/ps for loaded embedding model memory footprint.
	readOllamaPS := func() string {
		req, _ := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(base, "/")+"/api/ps", nil)
		res, err := a.client.Do(req)
		if err != nil {
			return "err"
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return strings.TrimSpace(string(b))
	}
	embedPS := readOllamaPS()

	// Measure hybrid retrieval latency across 10 queries.
	latencies := make([]time.Duration, 0, 10)
	for i := 0; i < 10; i++ {
		qStart := time.Now()
		var out struct {
			RetrievalStatus string         `json:"retrieval_status"`
			Warning         string         `json:"warning"`
			Results         []searchResult `json:"results"`
		}
		owner.call("POST", "memory/search", map[string]string{"question": "Who supplies the Atlas battery pack?"}, 200, &out)
		latencies = append(latencies, time.Since(qStart))
		if out.RetrievalStatus != "hybrid" || out.Warning != "" || len(out.Results) == 0 {
			t.Fatalf("expected clean live hybrid search, got %+v", out)
		}
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p50 := latencies[len(latencies)/2]
	p95 := latencies[(len(latencies)*95)/100]

	// Measure chat model footprint (/api/ps) and token throughput for installed chat models.
	for _, cm := range lc.Lifecycle.ChatModels {
		if strings.Contains(strings.ToLower(cm.Name), "vl") {
			continue
		}
		payload, _ := json.Marshal(map[string]any{
			"model": cm.Name,
			"messages": []map[string]string{
				{"role": "user", "content": "Reply with one sentence summarizing why local embeddings should not mix vector dimensions."},
			},
			"stream":  false,
			"think":   false,
			"options": map[string]int{"num_predict": 64, "temperature": 0},
		})
		cStart := time.Now()
		req, _ := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(base, "/")+"/api/chat", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		res, err := a.client.Do(req)
		if err != nil {
			t.Fatalf("chat benchmark %s: %v", cm.Name, err)
		}
		var chatOut struct {
			PromptEvalCount    int   `json:"prompt_eval_count"`
			EvalCount          int   `json:"eval_count"`
			EvalDuration       int64 `json:"eval_duration"`
			PromptEvalDuration int64 `json:"prompt_eval_duration"`
			TotalDuration      int64 `json:"total_duration"`
		}
		_ = json.NewDecoder(res.Body).Decode(&chatOut)
		res.Body.Close()
		wall := time.Since(cStart)
		tokPerSec := 0.0
		if chatOut.EvalDuration > 0 {
			tokPerSec = float64(chatOut.EvalCount) / (float64(chatOut.EvalDuration) / 1e9)
		}
		t.Logf("chat_bench model=%s disk_bytes=%d wall_ms=%d prompt_tok=%d eval_tok=%d eval_tok_s=%.1f ps=%s",
			cm.Name, cm.SizeBytes, wall.Milliseconds(), chatOut.PromptEvalCount, chatOut.EvalCount, tokPerSec, readOllamaPS())
	}

	_ = slices.Clone(latencies)
	t.Logf("embed_bench model=%s dim=%d sources=25 total_ms=%d throughput_src_s=%.2f go_total_alloc_delta_kb=%d search_p50_ms=%.2f search_p95_ms=%.2f ps=%s",
		embedModel, lc.Lifecycle.Embedding.Dimension, indexElapsed.Milliseconds(),
		25.0/indexElapsed.Seconds(), (memAfter.TotalAlloc-memBefore.TotalAlloc)/1024,
		float64(p50.Microseconds())/1000.0, float64(p95.Microseconds())/1000.0, embedPS)
}
