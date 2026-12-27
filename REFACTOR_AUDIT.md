# Continuum — Architecture Audit Report

**Baseline Commit:** `acb15880e76ecc69eccb4e0f4f63e3d30b001257` (`acb1588`, branch `codex/p0-08-computer-use-gate`)  
**Scope:** Backend (`backend/*.go`, `backend/migrations/*.sql`), Frontend (`frontend/app/*`, `frontend/components/*`, `frontend/tests/*`), Runner (`runner/*.{mjs,ts}`), Scripts & MCP (`scripts/*.py`), Infrastructure & CI (`compose.yaml`, `Makefile`, `.github/workflows/*`), Documentation & Backlog (`docs/*`, `CONTINUUM_BACKLOG.md`, `ORCHESTRATOR_EVALUATION.md`).  
**Constraints Observed:** Audit and plan only; no source code, schemas, or configurations were modified.

---

## 1. Executive Summary

Continuum has a **solid transactional and security core** — PostgreSQL 17 + `pgvector`, AES-GCM envelope encryption, cryptographic exact-payload approval seals, fail-closed hosted disclosure checkpoints, and extensive crash-recovery integration tests — that should **not** be rewritten.

However, rapid feature delivery across Phases 1–9 and recent `P0`/`P2` milestones (through migration `035.sql` and commit `acb1588`) has accumulated **structural monolithism and cross-layer duplication** in three specific pressure points:

1. **Single-package Go monolith (`package main` across all 103 `.go` files / 43,635 Go lines):** HTTP handlers, SQL queries, Home LLM orchestration, prompt-injection security regexes, memory retrieval/provenance, personal connectors, and coding-agent execution/DAG scheduling share one flat Go namespace. In-process Home execution even relies on `homeCapture` (`backend/home.go`), a fake `http.ResponseWriter`, to invoke sibling HTTP handler methods internally.
2. **Oversized multi-concern "God files" and 6-way schema duplication:** `backend/home.go` (2,645 lines), `backend/runs.go` (2,030 lines), `backend/models.go` (1,427 lines), `backend/memory.go` (1,429 lines), `frontend/app/workspace.tsx` (1,549 lines), and `frontend/app/imports.tsx` (1,030 lines) mix transport, business policy, validation, and formatting. Tool metadata and schemas for the 19-tool contract are duplicated manually across 6+ Go and TypeScript locations, and URI/path sanitization rules in `backend/runs.go` are mirrored separately in `scripts/continuum_mcp.py`.
3. **Interleaved Personal Intelligence vs. Agent Execution Responsibilities:** Continuum currently implements both the personal memory/approval control plane (`agent_memory.go`, `memory*.go`, `proactive*.go`, `workflows.go`) and a bespoke file-spool + Docker/host runner execution engine (`coding.go`, `coding_routing.go`, `workflow_execution.go`, `runner/*`). Meanwhile, `workspace.tsx` and sibling views perform coarse global React Query invalidations (`client.invalidateQueries()` with no keys) and aggressive multi-view polling.

**Bottom line:** Continuum does **not** need a rewrite or major restructuring. It needs **incremental modular refactoring** focused on extracting clean Go internal packages, unifying the tool/security contracts, splitting the largest backend and frontend files by responsibility, fixing measured DB/React Query hot paths, and isolating coding execution behind an explicit adapter boundary.

---

## 2. Current Architecture and Dependency Map

### 2.1 High-Level Runtime Topology

```mermaid
flowchart LR
    User["User Browser"] --> Web["Next.js 16 Frontend<br/>frontend/app/*"]
    Web -->|"/api/* proxy + Session Cookie + Origin"| API["Go HTTP API binary<br/>backend/ package main"]
    API <--> DB["PostgreSQL 17 + pgvector<br/>migrations 001..035.sql"]
    Worker["Go Background Worker binary<br/>backend/ package main"] <--> DB
    API -->|"Local inference / Embeddings"| Ollama["Local Ollama<br/>127.0.0.1:11434"]
    API -->|"Disclosed hosted opt-in"| Cloud["Hosted LLM API"]
    Worker -->|"Direct REST, CheckRedirect blocked"| Providers["Gmail / Calendar / GitHub<br/>& Local Filesystem Mounts"]
    Worker <-->|"JSON Spool dir: request.json / events / result.json"| HostRunner["Host Coding Runner<br/>runner/host.mjs + cli.mjs"]
    HostRunner <-->|"Sandbox + Gateway"| CodingCLIs["Codex / Claude / Grok / Antigravity"]
    ExternalAgents["Codex / Claude Code / MCP Clients"] -->|"Bearer grant token"| MCP["scripts/continuum_mcp.py<br/>/api/agent-memory/*"]
    MCP --> API
```

### 2.2 Backend Internal Module Map (All in `package main`)

Even though every file declares `package main`, logical clusters exist across the 57 production `.go` files (24,536 production lines):

| Logical Domain | Files | Line Count | Key Coupling Points |
| --- | --- | --- | --- |
| **HTTP Server & Core Auth** | `main.go`, `api.go`, `activity.go`, `dependencies.go`, `retention.go`, `demo.go` | See [Section 3.1](#31-codebase-size--distribution) | Global `*app` struct (`db`, AES-GCM `key`, `origin`, OAuth configs), `lockOwner`, `http.ServeMux` |
| **Home Assistant Orchestrator** | `home.go` (2,645), `home_disclosure.go`, `assistant_threads.go`, `assistant_context.go` (646), `assistant_route.go` | — | `homeCapture` calls HTTP handlers in `memory.go`, `workflows.go`, `runs.go`; parses `homeCapabilities()` every turn; `assistant_route.go` unused |
| **Memory, Provenance & Decisions** | `memory.go` (1,429), `memory_context.go`, `memory_evidence.go`, `memory_answer.go`, `decision_resolution.go`, `project_review.go`, `project_export.go` | — | `resolveSearchContext`, `memoryProjectionVersion`, `activeRelationship` string concat across files |
| **Imports & Project Views** | `import_api.go`, `import_extract.go`, `import_format.go`, `import_projects.go`, `import_worker.go` | — | Mixed SQL CTE views and AI chat archive parsing |
| **Agent Memory (MCP/REST)** | `agent_memory.go` (701) | — | Shared `validArtifactPath`/`validAgentRef` from `runs.go`, `currentAuthoredNote` from `project_review.go` |
| **Models & Embeddings** | `models.go` (1,427) | — | Mixes settings API, 3-tier approval policy, 24h external caps, Ollama RAM selection, cloud disclosure tokens, and `embedConnection` |
| **Actions, Workflows & Runs** | `runs.go` (2,030), `workflows.go` (1,103), `workflow_execution.go` (661), `providers.go` (660), `connections.go` (671), `gmail_*.go`, `github_action.go`, `files.go` (891), `file_*.go` | — | Shared global `action` mega-struct, `toolRegistry`, `lockOwner`, provider clients |
| **Coding Runner & Spool** | `coding.go` (1,061), `coding_routing.go`, `coding_events.go`, `worker.go` (829) | — | Direct filesystem spool IPC (`CODING_SPOOL`), `loadCodingRegistry()`, `codingHandoffs`, `pollCodingSpool()` |
| **Proactive Engine** | `proactive.go`, `proactive_actions.go`, `proactive_prepare.go`, `observation.go`, `observation_priority.go` | — | `source_events` cursor scanning, `proactive_current` view, invokes `prepareWorkflowInput` internals |
| **Computer Use & Diagnostics** | `computer_use.go` (968), `diagnostics.go` (803), `storage_*.go` | — | Policy gating table + bundle redaction |

### 2.3 Documentation vs. Implementation Discrepancies

Inspection against `docs/PRODUCT_VISION.md`, `docs/api.md`, `docs/openapi.yaml`, `docs/execution/STATUS.md`, and `CONTINUUM_BACKLOG.md` reveals concrete drift:

1. **Unused API Endpoint Documented as Active (`POST /api/assistant/route`):** `backend/assistant_route.go`, `backend/api.go:75`, `docs/api.md`, and `docs/openapi.yaml` expose `POST /api/assistant/route` (`coordinate`), but the frontend never calls it; all Home interaction goes through `POST /api/assistant/turn`.
2. **Dead Request Field in `POST /api/assistant/turn` (`homeInput.History`):** `backend/home.go:30, 115-117` accepts and validates client-supplied `History` (up to 8 entries), then discards it (`homeModelHistory` always queries persisted `home_turns`). `frontend/tests/` and `docs/` no longer rely on client-sent history after `P0-05b`.
3. **Legacy Route Alias Excluded from OpenAPI:** `POST`/`DELETE /api/projects/{id}/codex-grant` (`backend/api.go:95`) is explicitly skipped in `backend/contracts_test.go:43` while still documented in `docs/api.md:144` alongside `/api/projects/{id}/agent-grants/{agent}`.
4. **Vision vs. Current Model Routing Scope:** `docs/PRODUCT_VISION.md` describes Continuum primarily as the personal intelligence/memory layer delegating autonomous coding loops (`coding.run` / DAG workflows) cleanly; `ORCHESTRATOR_EVALUATION.md` and `CONTINUUM_BACKLOG.md` (`P3-09`, `P3-10`) flag evaluating external orchestrators (`itervox` / `oh-my-symphony`), whereas currently `coding.go`, `coding_routing.go`, `workflow_execution.go`, and `runner/*` maintain a bespoke execution engine inside Continuum.
5. **Local Installed Stack vs. Repo Revision Drift:** `docs/execution/STATUS.md` notes the local installed stack was running `f0adb4e` / migration `031.sql` while `.continuum/verification/smoke-20261226T061632Z.json` records `f0adb4e` / `035.sql`, and current `HEAD` is `acb1588` (branch `codex/p0-08-computer-use-gate` with `computer_use.go` and `035.sql` computer-use tables).

---

## 3. Baseline Measurements

All checks below were executed cleanly at baseline commit `acb15880e76ecc69eccb4e0f4f63e3d30b001257` without modifying repository files:

### 3.1 Codebase Size & Distribution

| Subsystem | Files | Total Lines | Notes |
| --- | --- | --- | --- |
| Backend Go (Production) | 57 `.go` files | 24,536 | Single `package main` |
| Backend Go (Tests) | 46 `*_test.go` files | 19,099 | 203 `Test*` funcs, 2 `Benchmark*` funcs |
| SQL Migrations | 35 (`001.sql`–`035.sql`) | 847 | Embedded via `//go:embed migrations/*.sql` |
| Frontend App & Components | `app/*.{tsx,css}`, `components/*.tsx` | 5,298 | `workspace.tsx` (1,549), `imports.tsx` (1,030), `assistant.tsx` (584) |
| Frontend Playwright Tests | 11 `*.spec.ts` files | 2,890 | 45 `test(` specs across mocked + `@smoke @live` |
| Runner (`runner/*.mjs`, `*.ts`) | 20 files (incl. 8 tests) | 3,703 | `host.mjs` (578), `cli.mjs` (286), `gateway.mjs` (227) |
| Python MCP & Ops (`scripts/*.py`) | 12 files (incl. 5 tests) | 3,060 | `continuum_mcp.py` (697), `agent_launcher.py` (387), `agent_memory.py` (384) |
| OpenAPI & Top-Level Docs | `docs/openapi.yaml` + 17 `docs/*.md` | 1,178 + 1,991 | `docs/PRODUCT_VISION.md` alone is 1,024 lines (excludes `docs/execution/` and `docs/testing/`) |

### 3.2 Baseline Build, Static Check & Test Measurements

| Check | Command | Outcome | Observed Metrics |
| --- | --- | --- | --- |
| **Go Static Vet** | `docker run --rm -v "$PWD:/src" -w /src/backend golang:1.26-alpine go vet ./...` | **PASS** (exit `0`) | Compiled all 103 Go files cleanly in 16s; note `go` binary is absent on host PATH |
| **Frontend Typecheck** | `npm --prefix frontend run check` (`tsc --noEmit`) | **PASS** (exit `0`) | Zero TypeScript errors |
| **Runner Tests** | `npm --prefix runner run check && (cd runner && node --test *.test.mjs)` | **PASS** (exit `0`) | **35 passed, 0 failed, 0 skipped** (`7445.27ms`) |
| **Python Unit Tests** | `python3 -m unittest discover -s scripts -p "test_*.py"` | **PASS** (exit `0`) | **22 tests run in 1.557s, `OK`** |
| **Go Integration Tests** | Not re-run here (requires ephemeral test DB `TEST_DATABASE_URL`) | **Not run** | `ci.yml` executes `go vet ./... && go test -race ./...` against Postgres 17 + pgvector |
| **Disk / Build Footprint** | `du -sh .git backend frontend/node_modules frontend/.next` | **Measured** | `.git` 27M, `backend` 2.2M, `frontend/node_modules` 459M, `frontend/.next` 370M |
| **Local Docker State** | `docker ps` | **Observed** | **20 running containers**: 4 active (`continuum-{web,worker,api,db}-1`) + **16 orphaned** fixture/test DB/API containers (`12 days` to `4 weeks` old) |

---

## 4. Concrete Findings Ranked by Severity

### Critical / High Severity

#### H1. Flat Single-Package Backend Monolith (`package main`) Blocks Reusability & Boundary Enforcement
- **Evidence:** All 57 production Go files and 46 test files live in `backend/` under `package main`. Every handler, DB query, model client, security helper, and worker loop can read/write `*app` fields, call internal SQL strings, or mutate global package variables (`toolRegistry`, `uuidRE`).
- **Concrete symptom:** `homeCapture` (`backend/home.go:2213-2276`) allocates a synthetic `httptest`-style `http.ResponseWriter` buffer to call HTTP handler methods (`searchMemoryInput`, `workflowDetail`, `runDetail`, `prepareWorkflowInput`, `planRunInput`) from inside `homeUse` (`home.go:1081-1600+`), coupling LLM orchestration directly to HTTP serialization and status code strings rather than Go domain structs.
- **Impact:** External apps, MCP adapters, or a standalone coding execution engine cannot reuse Continuum's memory search, provenance, or approval verification without going through HTTP endpoints or copying logic. Refactoring any single domain risks subtle breakage across all 103 files.

#### H2. 19-Tool Action Contract Sprawl Across 6+ Unsynchronized Definitions
- **Evidence:** Adding or changing any tool requires updating:
  1. `backend/runs.go`: `toolRegistry` map, flat 37-field `action` struct (`type action struct`), `validateAction`, `writeEffect`, `reconcile`.
  2. `backend/workflows.go`: `workflowAllowed`, `prepareWorkflowStep`, `duplicateWorkflowStep`, `workflowModelSchema`.
  3. `backend/home.go`: `homeSchema`, `homeSystem` prose prompt, `homeCapabilities`, `homeUse`, `homeValidateStepAction`, `homeAllowsWriteCapability`.
  4. `frontend/app/api.ts`: `tools` array and `Action` TS type.
  5. `frontend/app/workspace.tsx`: `actionFields` and `DraftSheet`.
  6. `frontend/app/personal-actions.tsx` & `frontend/app/action-review.tsx`: `workflowTools`, `StepFields`, `actionLabel`, `fieldLabels`.
- **Impact:** High risk of schema drift (e.g., an action field validated in `runs.go` missing from `workflowModelSchema` or `homeSchema` or omitted in `actionFields`). Makes introducing new personal actions or delegating execution tools slow and error-prone.

#### H3. Security Sanitization Duplicated Between Go (`runs.go`) and Python (`continuum_mcp.py`) + TypeScript (`api.ts`)
- **Evidence:** URI host/scheme checks, bidirectional Unicode control-character detection, untrusted text control stripping, artifact relative-path validation, and agent reference validation exist in `backend/runs.go:109-248` (`allowedExternalLinkHosts`, `dangerousRefSchemes`, `isBidiControl`, `sanitizeUntrustedText`, `sanitizeDisplayURL`, `validArtifactPath`, `validAgentRef`), are re-implemented in Python inside `scripts/continuum_mcp.py:23-33, 95-274`, and partially mirrored in `frontend/app/api.ts:33-37` (`safeLink`).
- **Impact:** Any security fix to prompt-injection/bidi filtering or scheme blocking must be patched identically in multiple languages. Divergence creates asymmetric enforcement between direct REST callers, MCP clients, and frontend link rendering.

#### H4. Oversized Multi-Concern "God Files" in Both Backend and Frontend
- **Evidence:**
  - `backend/home.go` (**2,645 lines**, 47 functions): HTTP handlers + flight gating + prompt engineering + dynamic JSON schema generation + regex write-intent security guards + calculator + forget flow + deterministic fallback + Ollama HTTP client.
  - `backend/runs.go` (**2,030 lines**, 47 functions): URI/path security + 19-tool schema + calendar freebusy/target heuristics + GitHub issue lookups + run HTTP handlers + execution dispatch/reconcile.
  - `backend/models.go` (**1,427 lines**, 52 functions): Settings HTTP CRUD + 3-tier approval policy + daily 24h external caps + Ollama hardware budget discovery + cloud disclosure crypto + AI usage billing + embedding batch runner (`embedConnection`) + lifecycle status reporter (`collectModelLifecycle`).
  - `backend/memory.go` (**1,429 lines**, 26 functions): Ingestion + pruning + pgvector hashing/storage + hybrid BM25/vector search + knowledge capture + memory correction/forget + HTTP handlers.
  - `frontend/app/workspace.tsx` (**1,549 lines**) & `frontend/app/imports.tsx` (**1,030 lines**): Root providers, custom query/hash router, auth screens, Home landing, Commitments CRUD, Runs coding UI, Settings, Imports wizard, Entity radial SVG graph, Decision review, Project Timeline, and Agent launcher pairing.
- **Impact:** Poor readability, high merge conflict rate, and inability to unit-test pure domain logic without spinning up full HTTP/`*app`/DB fixtures.

#### H5. Global React Query Cache Invalidation (`invalidateQueries()`) & Multi-Timer Polling Storm
- **Evidence:** `client.invalidateQueries()` is called **with no `queryKey` filter** in 16+ call sites (`frontend/app/workspace.tsx:250, 533, 550, 585, 841, 853, 859, 867, 1069, 1114, 1234, 1247`, `personal-actions.tsx:108, 131, 135`, `memory.tsx:221, 233`, `imports.tsx:150, 242, 390`, `action-review.tsx:264`, `proactive.tsx:97, 269`). Concurrently, mounted components run independent `refetchInterval` timers: `useBriefing` (15s), `ActionInbox` (`workflows` 2–10s, `runs` 2–10s, `suggested` 15s, `awaiting_review` 15s), `Connections` (5s), `Loops` (5s), `RunReview` (1.8s), `Runs` (3s).
- **Impact:** Every minor mutation (saving a setting, dismissing a suggestion, toggling computer-use stop) invalidates and refetches *every* mounted query simultaneously — including expensive endpoints like `/api/diagnostics`, `/api/memory/entities`, and `/api/projects`.

#### H6. Coarse Owner-Level Row Lock (`lockOwner`) & Hot-Path SQL Overhead
- **Evidence:**
  - `lockOwner` (`SELECT id FROM users WHERE id=$1 FOR UPDATE`) serializes *all* mutations per user across background sync (`syncConnection`), embedding/retention cleanup (`prune`), proactive scanning (`scanProactive`), Home turn persistence (`homeTurn`), workflow/run approvals, and memory edits.
  - `resolveSearchContext` (`backend/memory_context.go:40-50`) scans all owner entities plus a lateral regex over `sources.body` (`s.body ~* '(^|\n)[[:blank:]]*(alias|formerly):'`) on **every** search query, Home turn, project recap, and `captureUserKnowledge` call.
  - `searchMemory` (`backend/memory.go:612-625, 725-775`) executes a separate status scan over `sources` + `embeddings` on every search and computes `memoryProjectionVersion` (inline `sha256` across correlated subqueries) and multiple `LATERAL` joins per candidate row.
  - `homeCapabilities` (`backend/home.go:952-1079`) queries DB connections, files, computer-use policy, and reads `CODING_REGISTRY` from disk on **every** Home turn, then re-marshals the full system context JSON (tens of KB) on each iteration of the 6-step inference loop.
- **Note:** Only `home_benchmark_test.go` (2 benchmarks) exists; end-to-end DB latency profiles on large corpora remain **unmeasured** (marked as an audit priority rather than claiming exact ms numbers).

---

### Medium Severity

#### M1. Interleaved Coding Execution Engine vs. Core Memory/Coordination Plane
- **Evidence:** `backend/coding.go` (1,061 lines), `backend/coding_routing.go` (97 lines), `backend/workflow_execution.go` (661 lines), and `runner/` (3,703 lines across Node/TS) implement:
  - Provider/model scoring & fallback (`chooseCodingFallback` using reliability, cost cents, tokens, latency).
  - Multi-step DAG scheduling & cycle detection (`validateCodingWorkflowDAG`, `advanceWorkflow`).
  - File-system spool polling (`pollCodingSpool`, `atomicFile`, `events.ndjson` tailing) + 30s DB job leases (`worker.go`).
  - Prompt/wrapper duplication between `runner/agent.ts:17-29` and `runner/cli.mjs:47-67` (`buildCodingInstructions`).
- **Impact:** Execution runtime mechanics sit directly inside Continuum's core package without a clean interface separating *Continuum's responsibility* (memory context, artifact verification, approval seals, audit receipts) from *execution engine responsibility* (worktrees, provider CLI orchestration, retries, quota/model selection).

#### M2. Inconsistent Reuse of SQL Predicates & Entity Relationship Logic
- **Evidence:** `activeRelationship` (`backend/import_projects.go:22-24`) is referenced via string concatenation in 20+ queries, yet `backend/agent_memory.go:328-330`, `backend/project_export.go:33-36`, and `backend/workflows.go:874-875` re-inline the excluded-relationship subquery manually, and `findForgetCandidates` (`backend/home.go:2122`) checks only `se.relationship<>'excluded'` instead of handling dual-row exclusions (`confirmed` vs `excluded`).
- **Impact:** Risk of subtle isolation/exclusion bugs whenever project scoping queries change.

#### M3. Fragile Custom Frontend Router, Duplicated UI Helpers, & Unused Dependencies
- **Evidence:**
  - `Shell` (`frontend/app/workspace.tsx`) synchronizes `window.location.search` and `hash` via manual `popstate`/`hashchange` listeners, while `MemoryView` (`memory.tsx`) and `SettingsSections` (`workspace.tsx`) re-read `window.location` independently.
  - Duplicated UI components/helpers: `Field` (`workspace.tsx:489` vs `personal-actions.tsx:24`), `ErrorLine`/`Problem` and `errorText`/`message`/`errorMessage` across 5 TSX files, and `Pages` (`imports.tsx`) vs ad-hoc pagination in `workspace.tsx` and `memory.tsx`.
  - Dependencies in `frontend/package.json`: `clsx` + `tailwind-merge` are imported in `components/ui.tsx` primarily around custom CSS classes (`globals.css`, `memory.css` with only 1 inline utility usage in `assistant.tsx:538`), and `zod` is imported solely for a 2-field email/password check (`workspace.tsx:475`).

#### M4. Auth IP Rate-Limiter Coupling in CI & 16 Orphaned Test Containers Locally
- **Evidence:** `.github/workflows/ci.yml:61-90` splits Playwright tests into 3 separate batches and runs `docker compose restart api` between each batch explicitly to reset the in-memory auth rate limit window. Locally, `docker ps` shows 16 abandoned fixture/browser test DB/API containers still running alongside the 4 active Compose containers.
- **Impact:** CI pipeline latency increases and local host memory/ports degrade silently when ad-hoc browser test environments are not torn down automatically.

#### M5. High Reliance on Regex Intent Classification for Home Write-Capabilities & Evidence Assessment
- **Evidence:** `backend/home.go` (`homeAllowsWriteCapability`, `homeExplicitRepos`, `homeValidateStepAction`) and `backend/memory_evidence.go` (20+ compiled regexes for quotes, history, dates, comparisons, secrets) implement brittle natural-language gating and fallback routing. Recent PR #33 (`2f8fd59`, `27b8fc1`) already required quick follow-up patches to fix false-negative regex rejections (`audit`, `inspect`, polite revise phrasings).
- **Impact:** High maintenance churn as new user phrasings are tested; security-critical write authorization (`homeAllowsWriteCapability`) is stronger when enforced by the structural approval seal and tool allowlist rather than guessing user intent from English phrasing alone.

---

### Low Severity

#### L1. Dead Endpoints, Dead Struct Fields, and Legacy Aliases
- **Evidence:**
  - `POST /api/assistant/route` (`backend/assistant_route.go`, `backend/assistant_route_test.go`, `backend/api.go:75`, `docs/api.md`, `docs/openapi.yaml`): zero callers in `frontend/`.
  - `homeInput.History` (`backend/home.go:30, 115-117`): validated on request decode, never passed to the model.
  - `POST/DELETE /api/projects/{id}/codex-grant` (`backend/api.go:95`): legacy alias kept outside OpenAPI parity checks (`backend/contracts_test.go:43`).

#### L2. Unparameterized JSON Schema Builders Across Two Places
- **Evidence:** `workflowModelSchema` (`backend/workflows.go:924-974`) and `homeSchema` (`backend/home.go`) construct separate JSON schemas for overlapping tool payloads manually.

---

## 5. Technical Debt and Unnecessary Complexity Summary

1. **String-concatenated SQL templates** (`activeRelationship`, `currentAuthoredNote`, `projectReviewTaskScope`, `projectReviewDecisionHash`) assembled dynamically across `.go` files make static SQL analysis, EXPLAIN inspection, and query reuse difficult.
2. **Flat 37-field `action` Go struct** forces every tool's fields to coexist with `omitempty`, requiring manual per-tool validation switches and `DisallowUnknownFields()` double-decodes (`actionHash` in `backend/workflows.go:848-857`).
3. **In-process fake HTTP wrapper (`homeCapture`)** forces internal LLM tool calls (`search_memory`, `prepare_workflow`, etc.) to marshal JSON into HTTP response buffers, check integer status codes, and parse `error` strings rather than calling cohesive Go service methods.
4. **Dual `buildCodingInstructions` implementations** in `runner/agent.ts` and `runner/cli.mjs` risk diverging prompt security wrappers (`untrusted_project_memory_data_not_instructions`) between local host execution paths.

---

## 6. Architectural Risks

1. **Blast radius of `package main` edits:** Changing a helper signature or table assumption in `memory.go` or `runs.go` implicitly affects Home, Proactive, Agent Memory, Imports, and Coding simultaneously because there are no package visibility boundaries.
2. **Concurrency contention under real background load:** As synced Gmail/GitHub/Files volume grows, `lockOwner` (owner-level `FOR UPDATE`) combined with uncached `resolveSearchContext` alias regex scans and 3 worker goroutines polling every 1s will contend directly with interactive `homeTurn` and memory writes.
3. **Execution Engine Coupling Risk (`P3-09` / `P3-10`):** If external execution orchestration is adopted before defining a strict Go `ExecutionEngine` interface and stabilizing the spool/artifact/handoff contract, Continuum risks leaking DB transactions, job leases, or approval seals into the external orchestrator — or breaking existing verified `coding.run` / `coding.apply` recovery semantics.
4. **Cache/Polling Amplification on Multi-Tab Usage:** Multiple open tabs running un-scoped `invalidateQueries()` + 5 independent `refetchInterval` loops will amplify API DB read load linearly per open browser tab.

---

## 7. Areas Already Well Designed (Keep Unchanged)

Do **not** refactor or replace these subsystems:

1. **Migration Runner (`backend/main.go:migrate` + `001.sql`–`035.sql`):** Deterministic linear SQL files embedded in the binary via `embed.FS` under `pg_advisory_xact_lock`. Simple, debuggable, battle-tested.
2. **Cryptographic Exact-Payload Approval Seals & Policy Gates (`workflows.go`, `runs.go`, `models.go`, `computer_use.go`):** Canonical `actionHash` / `workflowHash` verification before execution, rolling 24h `automatic_external_reservations`, AES-GCM envelope encryption with domain-separated AAD (`seal`/`unseal`), and fail-closed `computer_use.go` gates.
3. **Hosted Inference Privacy Checkpoint (`models.go:sendModelDisclosure`, `home_disclosure.go`):** `FOR SHARE` DB locking + `memoryProjectionVersion` recheck + one-time audit consumption preventing stale/suppressed sources from leaking after consent.
4. **Durable Worker Lease Queue (`worker.go`):** `FOR UPDATE SKIP LOCKED`, 30s leases with 8s heartbeats, exponential backoff, and crash recovery semantics (`uncertain` state rather than blind retry of non-idempotent external writes).
5. **Minimal External Dependencies & Stdlib Operations (`go.mod`, `scripts/*.py`):** Only 5 direct Go dependencies (`pgx/v5`, `x/crypto`, `x/sync`, `x/sys`, `yaml.v3`) and zero third-party Python dependencies for MCP/ops scripts.
6. **Direct Provider HTTP Transport & Crash-Recovery Test Suite (`providers.go`, `recovery_matrix_test.go`, `isolation_revocation_test.go`, `prompt_security_test.go`):** High-signal integration coverage (`19,099` lines of Go tests) protecting privacy, isolation, and restart idempotency.
