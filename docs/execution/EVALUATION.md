# Cross-phase evaluation

The initial checkout was `85fa738`. Historical evidence is in [Phase 5.5](../phase-5.5-acceptance.md) and [Phase 6A](../phase-6a-observation.md). The December 2 verification reused the same labeled fixtures in disposable databases and synthetic browser accounts.

| Slice | Evidence |
| --- | --- |
| Phase 6A trial | Eight of eight expected observations surfaced. Five scans inspected 22 revisions and 916 title and body bytes, averaged 3.8 ms and took at most 8 ms in a race-detector run. Replay and lease recovery did not publish another observation. Model use was zero. |
| Unchanged file scan | Three iterations on 500 synthetic files averaged 17.9 ms, with 4.9 MB of allocations per scan. This is allocation volume and a short benchmark, not resident or sustained memory use. |
| Retrieval | Lexical retrieval without resolution found 62 of 70 labeled passages at five results. Installed all-minilm hybrid retrieval with project resolution found 70 of 70, with p95 35.1 ms, 50 embeddings and 700 embedding tokens across the 50-query set. |
| Local answer model | Installed Qwen3 4B returned 30 of 30 expected positive outcomes, 15 of 15 abstentions, 5 of 5 conflicts and 70 of 70 labeled citations. Ten calls across 50 queries used 2,473 input and 365 output tokens. Request p95 was 1.14 seconds. The expanded no-model corpus retains two known gaps around distant paraphrase and implicit confirmation. |
| Local planning | Qwen3 4B produced one verified synthetic file workflow in 1.76 seconds of planning, one call and 307 reported tokens. The project-review provider simulator produced one verified file edit and one Calendar read-back. |
| Shared memory | Real authenticated Codex sessions transferred one synthetic handoff across independent processes. See [agent memory acceptance](AGENT_MEMORY.md). |
| Final Chromium suite | All 14 journeys passed on a disposable stack in 1.6 minutes. Coverage included a writable fixture, exact Home review, file revocation, vault links and backlinks, restored observation ratings, a project download and browser Back preserving the Home conversation. |
| Final build and backend | The integrated Go race suite with pgvector took 111.7 seconds. Go vet, formatting, frontend and runner TypeScript, the standard Linux production web build, three Python launcher cases and the isolated runner smoke checks passed. |
| Phase 9 routing | Automatic selection found an eligible provider for 7 of 7 constructed cases, compared with 4 for fixed Codex. The API and Docker fixtures verified approval binding, pre-start fallback, post-launch failure handling, cancellation, repository isolation and reported usage. These cases measure route availability and semantics. Live provider quality, cost and latency comparisons remain open. |
| Phase 9 regression | The Go race suite took 104.4 seconds with disposable pgvector. All 14 Chromium journeys passed in 1.5 minutes. The 12 adapter and gateway tests, packaged two-adapter fixture, three Python launcher tests, TypeScript, Go vet and Linux production builds passed. |

Current live file health was measured read-only. Live authorization flows, real provider writes from this Home revision, sustained trial CPU and memory, user relevance ratings, and provider billing remain unevaluated.

## December 3 follow-through

The installed stack verified the exact DecisionCore checklist and Test 1 Calendar workflow. Separate disposable suites verified one-click Google connection, first-run navigation and Memory correction at the follow-through baseline. Candidate artifacts and their verification limits are listed in [the handoff](HANDOFF.md). A pre-metadata Phase 7B database suite passed. Its final tree and dirty Phase 9 backend remain pending verification. A Phase 9 browser fixture passed coding review with intercepted runner-facing responses. No owner-rated uplift or authenticated multi-provider comparison is established.

## December 18 P1-18 local Home intelligence and cloud routing evaluation

Verified in [home_benchmark_test.go](../../backend/home_benchmark_test.go), [models.go](../../backend/models.go), and [home.go](../../backend/home.go) against disposable PostgreSQL 17 with pgvector, host Ollama (`qwen3:4b`, `qwen2.5:3b`, `qwen2.5vl:3b`), and intercepted hosted cloud endpoints under `CGO_ENABLED=1 go test -race -v -count=1 -run 'TestHome'` (`ok continuum 179.195s`):

| Check | Measured result | Notes |
|---|---|---|
| Hardware-aware selection (`chooseLocalChatModelForHardware`) | Selected `qwen3:4b` (2.50 GB) against 3.56 GB soft RAM budget (`3562738483` bytes) | Excludes `:cloud`/`-cloud` proxies, embeddings (`all-minilm:latest`, `nomic-embed-text`), and prefers plain models over multimodal `vl` variants (`qwen2.5vl:3b`). |
| Context bounds & usage isolation (`homeMessages`, `reserveModelCall`) | Soft compaction >24 KB, hard cap 36 KB; local `reserve=0` unaffected by exhausted `dailyCents` | Compacts oldest `history` turns first, then older `toolResults` while retaining the latest observation intact; `homeInfer` enforces 1 bounded JSON repair retry and logs `ai_usage` metrics to `GET diagnostics`. |
| Local-only `qwen3:4b` suite (`TestHomePlannerBenchmark/local_suites`) | **8 / 8** cases passed (`tools`: `agenda` 1555 ms, `calculate` 2401 ms, `compound_plan` 3755 ms / 1 call / 2550 tokens, `work_and_task_update` 4507 ms, `remember_and_recall` 8105 ms; `ambiguity`: 7449 ms; `unsupported`: 3128 ms; `multi_turn`: 4444 ms) | Tools block `ai_usage`: 13 requests, 33,348 tokens, 0 failures, 1520 ms average model latency. `TestHomeWithLocalOllama` also passed 5/5 (31.94s). |
| Smaller local model (`qwen2.5:3b`) comparison | **3 / 8** cases passed (`agenda` 5496 ms, `compound_plan` 2709 ms / 2553 tokens, `ambiguity` 3134 ms passed; `calculate`, `work_and_task_update`, `remember_and_recall`, `unsupported`, `multi_turn` failed) | Tools block `ai_usage`: 14 requests, 34,860 tokens, 0 failures, 1216 ms average model latency. Empirically supports selecting `qwen3:4b` over `qwen2.5:3b` when RAM allows. |
| Unavailable-model fallback (`TestHomeUnavailableFallbackAndRetries`) | Deterministic calendar/Memory fallback for read-only lookups; explicit offline refusal + missing-model listing for writes; 0 cloud transmissions | Cloud env (`CLOUD_MODEL_*`) configured and intercepted; write requests refuse cleanly and surface Settings / opt-in hosted instructions without leaking context. |
| Matched cloud comparison & consent (`cloud_comparison_and_consent`) | Local `qwen3:4b`: 10,842 ms, 3 calls, 8,185 tokens, 1 citation (0 cloud sends). Intercepted `cloud-bench`: 92 ms, 2 calls, 522 tokens, 1 citation, 4 cents reserved | Hosted turns required two explicit per-step `cloudDisclosure` approvals (initial prompt and retrieved evidence step) before dispatching payloads. |

## P1-10 & P1-11 retrieval and association evaluation (post-`4f1d5f9`)

- **`TestMemoryRetrievalEvaluation` (50 queries / 65 sources / 70 labels across 5 projects):**
  - Automatic mode: `recall@5=70/70`, `recall@8=70/70`, `MRR@8=0.938`, `citation-precision=1.000 (70/70)`, `answer-correct=45/50` (5 open-question queries intentionally return `partial`), `all-evidence=40/40`, `all-evidence-excerpted=40/40`, `fully-supported-or-conflicting=35/40`, `abstention=10/10`, `cross-project-leakage=0/50`, `traceable-references=470/470`, `top1=50/50`, `wrong-single-scope=0/50`, `latency-p50=13.40ms`, `latency-p95=22.21ms`.
  - Project-filtered mode: `recall@5=70/70`, `recall@8=70/70`, `MRR@8=0.938`, `citation-precision=1.000 (70/70)`, `answer-correct=45/50`, `abstention=10/10`, `cross-project-leakage=0/50`, `traceable-references=440/440`, `top1=50/50`, `wrong-single-scope=0/50`, `latency-p50=10.21ms`, `latency-p95=13.94ms`.
- **`TestMemoryRealisticRetrievalAndAssociationEvaluation`:**
  - Verified shared-slug ambiguous abstention (`org-a/phoenix` vs `org-b/phoenix`), explicit repository resolution, temporal window disambiguation (`temporal_disambiguation`), Markdown `repository:` frontmatter association and paraphrase retrieval, conflicting `Project:`/`Repository:` abstention, preservation of manual `confirmed`/`excluded` `source_entities` overrides across non-file provider `ingest()` re-sync, and symmetric source-backed `entities/{id}/related` traversal without inferred roles.
- **Private owner evaluation CLI ([`scripts/memory_eval.py`](../../scripts/memory_eval.py), tested by [`scripts/test_memory_eval.py`](../../scripts/test_memory_eval.py)):**
  - Added optional `from`/`to` time-window validation and forwarding plus aggregate summary reporting (`retrieval_recall_at_k`, `citation_precision`, `status_accuracy`, `abstention_rate`, `leakage_count`, `latency_p50_ms`, `latency_p95_ms`). An owner-approved real corpus remains external and can be scored directly with `scripts/memory_eval.py run`.

## December 24 P2-12 local model and embedding lifecycle evaluation

Verified in [model_lifecycle_test.go](../../backend/model_lifecycle_test.go), [models.go](../../backend/models.go), [memory.go](../../backend/memory.go), and [workspace.tsx](../../frontend/app/workspace.tsx) against disposable PostgreSQL 17 with pgvector (`pgvector/pgvector:pg17`) and live host Ollama (`all-minilm:latest`, `qwen2.5:3b`, `qwen3:4b`) under `CGO_ENABLED=1 go test -race -v -count=1 -run 'TestLocalModelAndEmbeddingLifecycleLive'`:

| Measurement | Measured result | Notes |
|---|---|---|
| Local model discovery (`GET /api/tags` + `GET /api/settings?lifecycle=1`) | **30 ms** (`3` local chat models, `1` embedding model) | Filters `:cloud`/`-cloud` and `remote_host`/`remote_model` proxies; surfaces `recommendedModel` (`qwen3:4b`), embedding identity/dimension, and per-model memory budget fit. |
| Embedding model footprint (`all-minilm:latest`, 23M F16, 384 dims) | Disk **45.96 MB** (`45,960,996` B); Ollama `/api/ps` resident **26.05 MB** (`26,046,627` B VRAM/RAM, ctx `256`); Go `TotalAlloc` delta **2,375 KB** across 25 sources | ~95 KB Go allocation overhead per indexed source during worker batch rebuild. |
| Embedding index throughput (25 local file sources) | **851 ms** total (**29.36 sources/s**) | Single worker pass (24-source batch + 1-source batch) with versioned `ollama:all-minilm:latest@1b226e28...` identity and dimension enforcement. |
| Live hybrid search latency (10 queries, 384-dim + BM25) | **p50 = 35.73 ms**, **p95 = 45.85 ms** (`0` warnings, `retrieval_status=hybrid`) | Unindexed/rebuilding/mismatched/unavailable states safely isolate vector dimensions (`e.model` + `e.dimensions`) and keep keyword/BM25 retrieval usable with explicit degraded status and `0` cloud requests. |
| Local chat model footprint & throughput (`qwen2.5:3b`, 3.1B Q4_K_M) | Disk **1.93 GB** (`1,929,912,432` B); Ollama `/api/ps` resident **2.16 GB** (`2,163,558,317` B, ctx `4096`); **52.9 eval tok/s** | 44 prompt + 38 eval tokens in 2,365 ms wall time (including model load). |
| Local chat model footprint & throughput (`qwen3:4b`, 4.0B Q4_K_M) | Disk **2.50 GB** (`2,497,293,931` B); Ollama `/api/ps` resident **3.18 GB** (`3,181,631,242` B, ctx `4096`); **39.8 eval tok/s** | 25 prompt + 64 eval tokens in 4,092 ms wall time (including model load). |
