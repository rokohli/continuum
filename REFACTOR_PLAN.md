# Continuum — Refactoring Plan

**Baseline Commit:** `acb15880e76ecc69eccb4e0f4f63e3d30b001257` (`acb1588`)  
**Companion Audit:** [REFACTOR_AUDIT.md](file:///Users/rohankohli/continuum/REFACTOR_AUDIT.md)  
**Backlog Authority:** [CONTINUUM_BACKLOG.md](file:///Users/rohankohli/continuum/CONTINUUM_BACKLOG.md) (this plan does not create a competing backlog; all work links to existing IDs or cleanly fits within documented backlog gates).

---

## 1. Refactoring Strategy Evaluation & Recommendation

We evaluated all five candidate strategies against Continuum's baseline (`24,536` production Go lines, `19,099` Go test lines, `35` SQL migrations, verified security/approval seals, and active product roadmap):

| Strategy | Assessment | Verdict |
| --- | --- | --- |
| **1. Minimal targeted cleanup** | Fixes dead endpoints (`assistant_route.go`) and small React Query inefficiencies, but leaves the `package main` monolith (`24.5k` lines), `homeCapture` fake-HTTP coupling, 6-way tool schema duplication, and coding execution entanglement untouched. | **Insufficient** alone for extensibility (`P1-22`, `P3-09`/`P3-10`) |
| **2. Incremental modular refactoring** | Preserves all SQL schemas, migrations, crypto seals, and worker recovery invariants while progressively extracting `backend/internal/*` packages, unifying the tool contract & security sanitizers, splitting oversized files, fixing measured hot paths, and isolating coding execution behind a clean interface. Each batch ships behind passing `go test -race` + Playwright E2E + live smoke. | **Recommended** |
| **3. Selective subsystem replacement** | Replacing Home or Coding DAG right now violates the pre-merge gate rules in `P3-09`/`P3-10` and `ORCHESTRATOR_EVALUATION.md`, risking regression across `203` tests before an external execution engine is ready to integrate. | **Premature** (revisit at `P3-09`/`P3-10`) |
| **4. Major architectural restructuring** | Splitting into separate API/memory/proactive microservices or rewriting SQL access in an ORM adds distributed latency, breaks transactional `lockOwner`/`actionHash` guarantees, and pauses feature delivery unnecessarily. | **Rejected** |
| **5. Full rewrite** | Discards battle-tested recovery (`recovery_matrix_test.go`), hosted disclosure locks (`sendModelDisclosure`), prompt security (`prompt_security_test.go`), and 35 linear migrations for zero product gain. | **Rejected** |

### Why Incremental Modular Refactoring Fits Best

Continuum's *correctness invariants* (database schema, crypto seals, disclosure locks, worker leases, prompt-injection boundaries) are **not broken** — they are simply crowded inside one Go package (`package main`) and two oversized TSX components. Behavioral changes should **not** precede structural cleanup: extracting behavior-preserving Go packages and React modules in small PRs lowers cognitive load and accelerates `P1-19`, `P1-22`, `P1-23`, `P3-09`, and `P3-10` without halting feature work.

---

## 2. Proposed Target Architecture

### 2.1 Backend Target Package Graph (Go `internal/*` Acyclic DAG)

Instead of 103 files in `package main`, organize domain ownership into cohesive internal packages inside `backend/internal/` while keeping `cmd/continuum` (or root `package main`) as the thin binary wiring entrypoint:

```mermaid
flowchart TD
    CMD["package main (cmd / http server & worker bootstrap)<br/>api.go, main.go, worker.go"]
    HTTP["internal/httpapi<br/>route wiring, auth/session middleware, SSE/JSON helpers"]
    CORE["internal/core<br/>db pool helpers, tx/lock helpers, AES-GCM crypto, sanitize/URI/BIDI"]
    TOOLS["internal/tools<br/>canonical 19-tool specs, typed payloads, actionHash, schemas"]
    MEMORY["internal/memory<br/>ingest, pgvector embeddings, hybrid search, context/entities, evidence/answers, user notes"]
    PROACTIVE["internal/proactive<br/>cursor observation, priority/shadow scoring, prepare"]
    HOME["internal/home<br/>Home loop, threads, flight gate, Ollama/cloud inference & disclosure"]
    ACTIONS["internal/actions<br/>workflows, runs, approvals, 24h auto-caps, Gmail/Cal/GitHub/Files"]
    EXEC["internal/execengine<br/>ExecutionEngine interface + CodingSpoolAdapter + DAG/handoffs/computer_use gate"]

    CMD --> HTTP
    CMD --> WORKER_DEP["background worker loop"]
    HTTP --> HOME
    HTTP --> MEMORY
    HTTP --> ACTIONS
    HTTP --> PROACTIVE
    HTTP --> EXEC
    WORKER_DEP --> MEMORY
    WORKER_DEP --> PROACTIVE
    WORKER_DEP --> ACTIONS
    WORKER_DEP --> EXEC
    HOME --> MEMORY
    HOME --> ACTIONS
    HOME --> TOOLS
    PROACTIVE --> MEMORY
    PROACTIVE --> ACTIONS
    ACTIONS --> TOOLS
    ACTIONS --> CORE
    EXEC --> MEMORY
    EXEC --> TOOLS
    EXEC --> CORE
    MEMORY --> CORE
    TOOLS --> CORE
```

*(Note: Strictly acyclic — `internal/memory` NEVER depends on `internal/home`, `internal/actions`, or `internal/execengine`; `internal/execengine` consumes `internal/memory` only through scoped read/handoff interfaces.)*

### 2.2 Explicit Module Ownership & Boundaries

| Module | Owns | Must NOT Own | External Reusability Contract |
| --- | --- | --- | --- |
| **`internal/core`** | `pgxpool` tx wrappers, AES-GCM `seal`/`unseal`, password hashing, text truncation, canonical **security sanitizers** (`sanitizeDisplayURL`, `validArtifactPath`, `validAgentRef`, `hasControlOrBidi`, `sanitizeUntrustedText`) | Domain entities, HTTP formatting, model prompts | Standalone reusable security & crypto library; mirrors/generates checks or validates parity with `scripts/continuum_mcp.py` |
| **`internal/tools`** | Single source of truth for the **19-tool catalog**: capability metadata, strict per-tool struct decoding (`action` union replacement or typed registry), `validateAction`, `actionHash`, dynamic JSON Schema export (`homeSchema` & `workflowModelSchema` unified) | Provider API clients, Ollama prompts, UI state | Exports Go types + JSON Schema spec (`GET /api/tools/schema` or generated TS spec for `frontend/app/api.ts`) |
| **`internal/memory`** | `sources` ingestion & suppression, `memories` & `memory_decisions`, `resolveSearchContext`, `pgvector` embeddings (`embedConnection`), hybrid retrieval (`searchMemory`, `assessSearchEvidence`, `validateAnswerPlan`, `renderAnswer`), `user_note` capture, project timelines/reviews, **`agent_memory` read/contribute service** | HTTP `http.ResponseWriter`, Home prompt loop, Gmail/Calendar write actions, coding runner execution | Clean Go service interface (`Retriever`, `ContextAssembler`, `HandoffRecorder`) consumable directly by Home, Proactive, REST `/api/agent-memory/*`, and future CLI/device SDKs without HTTP loopback |
| **`internal/home`** | Home conversation orchestration (`homeTurn`), `homeFlightGate`, persisted `home_turns`/`assistant_threads`, deterministic shortcuts (`assistant_context.go`), Ollama lifecycle & hosted disclosure locks (`reviewModelDisclosure` / `sendModelDisclosure`) | Direct SQL queries copied from `memory`, `homeCapture` fake HTTP responses | Calls `internal/memory`, `internal/actions`, and `internal/execengine` via Go structs, never via fake `http.ResponseWriter` |
| **`internal/actions`** | Personal action proposals, cryptographic `workflowHash`/`actionHash`, `automatic_external_reservations`, Gmail/Calendar/GitHub/Files provider connectors & read-back reconciliation | Coding sandbox/worktree management, DAG model routing | Explicit `ActionExecutor` per provider (`gmail`, `calendar`, `github`, `files`) |
| **`internal/proactive`** | Source-event cursor scanning, suggestion scoring/suppression (`proactive_current`), private workflow preparation | Direct email sending or UI presentation | Calls `internal/actions.Prepare` and `internal/memory` |
| **`internal/execengine`** | **Boundary for agent execution:** `ExecutionEngine` interface (`Capabilities`, `Submit`, `StreamEvents`, `Cancel`, `Reconcile`, `VerifyArtifact`), current `SpoolRunnerAdapter` (`coding.go`, `coding_routing.go`, `runner/*`), coding DAG advancement (`workflow_execution.go`), and `computer_use.go` fail-closed policy gate | Authoritative personal memory storage, user auth/sessions, personal OAuth tokens | Isolates Continuum's current spool/runner behind an interface so a standalone execution engine (`P3-09`/`P3-10`) can plug in cleanly without touching Memory or Home |

### 2.3 Personal Intelligence vs. Standalone Agent Execution Engine Boundary

To satisfy Section 4 of the audit brief and `CONTINUUM_BACKLOG.md` `P3-09`/`P3-10` without prematurely extracting microservices:

| Responsibility | Owner | Integration Contract |
| --- | --- | --- |
| Long-term memory, pgvector retrieval, decisions, entity graph, citations | **Continuum** (`internal/memory`) | Read/contribute via `GET/POST /api/agent-memory/*` & MCP (`scripts/continuum_mcp.py`) |
| Scoped context assembly & trust-boundary framing (`untrusted_project_memory_data_not_instructions`) | **Continuum** (`internal/memory`) | Versioned context bundle + citation hashes |
| Human approval policy, exact-payload cryptographic seals, 24h external caps, audit log | **Continuum** (`internal/actions`, `computer_use`) | Approved snapshot seal (`base`, `artifactDigest`, `expiresAt`, `approvalHash`) verified before dispatch |
| Coding outcome verification (`verifyCodingOutcomeArtifact`) & verified memory writeback (`recordCodingRunHandoff` / `recordCodingApplyMemory`) | **Continuum** (`internal/execengine` + `internal/memory`) | Digest + byte-size + clean-base verification against immutable artifact receipt |
| Multi-step coding DAG scheduling, retries, checkpoint/resume, git worktrees, model/quota/failover routing (`coding_routing.go`, `runner/*`) | **Current:** Continuum `SpoolRunnerAdapter` (`coding.go`, `workflow_execution.go`, `runner/*`). **Future delegation target:** Standalone Execution Engine | Swappable via Go `ExecutionEngine` interface + existing versioned JSON envelope (`request.json` / `events.ndjson` / `result.json`) or ACP/HTTP adapter |
| Local sandbox / host CLI adapters (`runner/host.mjs`, `cli.mjs`, `gateway.mjs`, `patch.mjs`) | **Standalone Execution Infrastructure** (gradually decoupled from `backend/`) | Shared canonical `buildCodingInstructions` + strict schema parity |

---

## 3. Phased Implementation Plan & Change Catalog

Every proposed change includes exact evidence, effort, risk, prerequisites, acceptance criteria, and explicit timing (**Now** / **Later** / **Not at all**).

### Batch 1 — Safety-First Hygiene, Dead Code Removal & Contract Unification (**Now**)

#### Change 1.1: Remove Confirmed Dead Endpoints, Dead Fields & Unused Frontend Deps
- **Current problem:** Unused routes, dead request fields, and unnecessary UI utility dependencies add surface area and false documentation expectations.
- **Supporting evidence:** `backend/assistant_route.go` (`POST /api/assistant/route`, zero non-test callers), `backend/home.go:30, 115-117` (`homeInput.History` decoded & validated, never read), `backend/api.go:95` (`codex-grant` alias bypassed in `contracts_test.go:43`), `frontend/components/ui.tsx` (`clsx`, `tailwind-merge`), `frontend/app/workspace.tsx:6, 475` (`zod` used only for 2 string checks).
- **Proposed change:** Remove `POST /api/assistant/route` + `assistant_route.go` + `assistant_route_test.go` (and reconcile `docs/openapi.yaml` + `docs/api.md`); remove `homeInput.History` handling after confirming zero OpenAPI/test reliance (or keep ignorable unknown-field safety cleanly); inline `ui.tsx` class joining and simple form validation so `zod`/`clsx`/`tailwind-merge` can be dropped; keep `/codex-grant` deprecated with `Sunset` comment until existing test callers (`agent_memory_test.go`, `decision_resolution_test.go`) migrate to `/agent-grants/codex`.
- **Expected benefit:** Smaller API & OpenAPI surface, cleaner dependency tree (`package.json`), removes misleading doc claims.
- **Implementation effort:** Small (0.5–1 day).
- **Regression risk:** Low (`assistant_route` has 0 UI callers; contracts test checks OpenAPI parity).
- **Dependencies/prerequisites:** Baseline `go test -race ./...` + `TestDocsContractsAndDependencyPins` green.
- **Validation & acceptance criteria:** `go vet ./...`, `TestDocsContractsAndDependencyPins` passes with zero skipped routes, `npm --prefix frontend run check && next build` succeeds, `./scripts/verify_live.sh` passes.
- **Timing:** **Now** (first implementation batch).

#### Change 1.2: Unify Security Sanitizers & Shared SQL Relationship Predicates
- **Current problem:** URI/path/BIDI security sanitizers are duplicated between `backend/runs.go:109-248` and `scripts/continuum_mcp.py:23-33, 95-274`; `activeRelationship` logic is inlined manually in `agent_memory.go:328-330`, `project_export.go:33-36`, `workflows.go:874-875`, and `home.go:2122` (`findForgetCandidates`). Also `buildCodingInstructions` is duplicated across `runner/agent.ts:17-29` and `runner/cli.mjs:47-67`.
- **Supporting evidence:** Symbols above across `backend/`, `scripts/continuum_mcp.py`, `runner/{agent.ts,cli.mjs}`.
- **Proposed change:**
  1. Consolidate Go sanitizers into `backend/internal/core/sanitize.go` and export/generate a shared JSON fixture matrix tested by both `backend/prompt_security_test.go` and `scripts/test_continuum_mcp.py` so Go and Python security rules cannot drift.
  2. Fix `home.go:2122` (`findForgetCandidates`) and the 3 inlined SQL queries (`agent_memory.go`, `project_export.go`, `workflows.go`) to use the single `activeRelationship` SQL predicate consistently.
  3. Extract `buildCodingInstructions` into a single `runner/instructions.mjs` module imported by both `runner/cli.mjs` and `runner/agent.ts`.
- **Expected benefit:** Eliminates security policy drift between REST, MCP, and forget/project SQL queries; deduplicates runner instruction wrapper.
- **Implementation effort:** Small (1 day).
- **Regression risk:** Low-Medium (parity fixture test guarantees identical rejection of bad URIs/paths/BIDI chars).
- **Dependencies/prerequisites:** None.
- **Validation & acceptance criteria:** Shared security test vectors pass identically in `go test -race` (`TestPromptSecurity*`) and `python3 -m unittest` (`test_continuum_mcp.py`); `runner` node tests pass (`35+`); dual-row `excluded` suppression test added for `findForgetCandidates`.
- **Timing:** **Now** (first implementation batch).

#### Change 1.3: Unify 19-Tool Registry, Schema Generation & Typed Payloads
- **Current problem:** 19 tools and their schemas/fields are hand-maintained in 6+ separate places (`runs.go`, `workflows.go`, `home.go`, `api.ts`, `workspace.tsx`, `personal-actions.tsx`, `action-review.tsx`).
- **Supporting evidence:** `toolRegistry` (`runs.go`), `type action struct` (37 fields, `runs.go`), `workflowModelSchema` (`workflows.go:924-974`), `homeSchema` (`home.go`), `tools` (`frontend/app/api.ts`), `actionFields` (`workspace.tsx`), `workflowTools` (`personal-actions.tsx`), `actionLabel` (`action-review.tsx`).
- **Proposed change:** Define a single authoritative `ToolSpec` table in `backend/internal/tools/` specifying tool name, category (`personal` / `coding` / `settings`), whether external/destructive/workflow-allowed, required/optional field schema descriptors, validation function, and UI metadata; derive **both** `homeSchema()` and `workflowModelSchema()` from this single registry; expose/verify parity against TypeScript tool definitions via a build/contract test (`contracts_test.go` or generated `frontend/app/tool-specs.generated.ts`). Keep the JSON wire format of `action` unchanged initially (backward-compatible serialization).
- **Expected benefit:** Adding or changing a tool (`P1-22`, `P1-23`) touches 1 canonical definition + execution handler instead of 6–8 unsynchronized files.
- **Implementation effort:** Medium (2–3 days).
- **Regression risk:** Medium (constrained decoding JSON schemas for local Ollama models like `qwen3:4b` are sensitive to property ordering — see `workflows.go:943` comment `"Put the action before its fields"`).
- **Dependencies/prerequisites:** Preserve exact JSON schema key order and run `TestHomeWithLocalOllama` + `TestHomePlannerBenchmark` + `TestCalendarUpdateAndGitHubIssueUpdate`.
- **Validation & acceptance criteria:** Zero diff between generated and golden JSON schemas for Ollama/Home; all Go tool/workflow/contract tests and mocked/live Playwright Personal Actions specs pass.
- **Timing:** **Now** (Batch 2, right after Batch 1).

---

### Batch 2 — Backend Modularization & Eliminating Fake HTTP Indirection (**Now**)

#### Change 2.1: Replace `homeCapture` Fake `http.ResponseWriter` With Direct Service Calls
- **Current problem:** `backend/home.go:2213-2276` uses `homeCapture` (a custom `http.ResponseWriter` recording status codes & JSON bytes) inside `homeUse` so Home can invoke `searchMemoryInput`, `workflowDetail`, `runDetail`, `prepareWorkflowInput`, and `planRunInput`.
- **Supporting evidence:** `backend/home.go:1081-1600+` (`homeUse`), `home.go:2213-2276` (`homeCapture`), `memory.go`, `workflows.go`, `runs.go`.
- **Proposed change:** Extract pure typed Go service methods (e.g., `SearchMemory(ctx, owner, searchReq) (SearchResponse, error)`, `PrepareWorkflow(ctx, owner, prepReq) (WorkflowReceipt, error)`, `PlanRun(...)`, `GetWorkflow(...)`, `GetRun(...)`) called by **both** the thin HTTP handlers and `homeUse`. Delete `homeCapture`.
- **Expected benefit:** Eliminates JSON encode -> decode round-trips inside `homeTurn`, enables direct package boundaries (`internal/home` -> `internal/memory` / `internal/actions`), and makes `homeUse` unit-testable without HTTP boilerplate.
- **Implementation effort:** Medium (2 days).
- **Regression risk:** Low-Medium (must preserve exact HTTP error messages/status mappings when invoked from HTTP handlers vs. structured errors inside `homeUse`).
- **Dependencies/prerequisites:** None.
- **Validation & acceptance criteria:** `TestHome*`, `TestPersonalActions*`, `TestPromptSecurity*`, and unmocked `live-smoke.spec.ts` pass identically with zero behavioral changes.
- **Timing:** **Now** (Batch 2).

#### Change 2.2: Split God Files into Clean Go Sub-Packages (`internal/memory`, `internal/models`, `internal/home`, `internal/actions`, `internal/execengine`)
- **Current problem:** All 103 Go files live in `package main`; `home.go` (2,645 lines), `runs.go` (2,030 lines), `models.go` (1,427 lines), and `memory.go` (1,429 lines) conflate transport, business logic, SQL, and ML model IO.
- **Supporting evidence:** Code Map in `REFACTOR_AUDIT.md` Section 2.2 & Section 4 (`H1`, `H4`).
- **Proposed change:** Incrementally move code into focused packages matching Section 2.1:
  - **Step 2.2a (`internal/core` + `internal/memory`):** Move ingest, suppression, `pgvector` embeddings (`embedConnection` currently in `models.go:950-1062`), search/context/evidence/answer, decision resolution, `user_note`, and `agent_memory` grant/handoff service into `internal/memory` (~5–7 cohesive files, 200–500 lines each).
  - **Step 2.2b (`internal/inference` + `internal/settings`):** Split `models.go` (1,427 lines) into settings/policy/24h-caps (`settings.go`), Ollama discovery/inference (`ollama.go`), cloud disclosure crypto/audit (`disclosure.go`), and move `embedConnection` to `internal/memory`.
  - **Step 2.2c (`internal/home`):** Split `home.go` (2,645 lines) into `handler.go` (HTTP + flight gate), `prompt.go` (history + context assembly), `planner.go` (6-step inference loop + `homeInfer`), `capabilities.go` (18 capabilities dispatch + calculator), `guards.go` (write intent & repo guards), and `fallback.go` (deterministic offline & forget flows).
  - **Step 2.2d (`internal/actions` & `internal/execengine`):** Separate personal action execution (`runs.go`, `workflows.go`, provider connectors) from coding execution/DAG/spool (`coding.go`, `coding_routing.go`, `workflow_execution.go`, `computer_use.go`).
- **Expected benefit:** Clear Go compiler-enforced dependency boundaries (`internal/memory` becomes cleanly importable without HTTP/Ollama/coding coupling); reduces average file size below ~450 lines; accelerates agent memory (`P1-13`) and runtime evaluation (`P3-09`/`P3-10`).
- **Implementation effort:** Large (4–6 days total across 4 sub-PRs, or 1 package per PR).
- **Regression risk:** Medium (file moves require careful signature/test relocation; pure `go vet`/`go test -race` catches compile regressions immediately, and keeping root `package main` thin wrappers prevents breaking external tests during transition).
- **Dependencies/prerequisites:** Change 2.1 (`homeCapture` removal) before `internal/home` extraction; `internal/core` before `internal/memory`.
- **Validation & acceptance criteria:** Every sub-PR preserves all HTTP endpoints (`TestDocsContractsAndDependencyPins`), passes full `CGO_ENABLED=1 go test -race -count=1 ./...` in Docker `pgvector:pg17`, and passes `./scripts/verify_live.sh`.
- **Timing:** **Now** for 2.2a/2.2b (directly unlocks memory reuse & decouples `models.go`/`memory.go`); **Now/Next** for 2.2c/2.2d.

---

### Batch 3 — Frontend Architecture Cleanup & Query Discipline (**Now**)

#### Change 3.1: Eliminate Unscoped `client.invalidateQueries()` & Centralize Query Key Factory
- **Current problem:** 16+ mutations call `client.invalidateQueries()` with no filter, refetching unrelated views (`diagnostics`, `entities`, `projects`, `connections`, `overview`, `me`) simultaneously alongside multiple background `refetchInterval` timers.
- **Supporting evidence:** `workspace.tsx` (12 sites), `personal-actions.tsx` (3 sites), `memory.tsx` (2 sites), `imports.tsx` (3 sites), `action-review.tsx` (1 site), `proactive.tsx` (2 sites) — see `REFACTOR_AUDIT.md` (`H5`).
- **Proposed change:** Create `frontend/app/query-keys.ts` with typed query key builders (`qk.me`, `qk.overview`, `qk.briefing`, `qk.memory(...)`, `qk.projects(...)`, `qk.workflows`, `qk.runs`, `qk.diagnostics`, etc.) and small domain invalidation helpers (`invalidateMemory()`, `invalidateActions()`, `invalidateConnections()`, `invalidateAuth()`). Replace every bare `client.invalidateQueries()` with the exact minimal affected query key set. Consolidate background polling on a visibility-aware (`document.visibilityState === 'visible'`) shared query hook where appropriate.
- **Expected benefit:** Cuts unnecessary API/DB queries during normal user edits by >70% (measured via network request count per action), prevents UI jitter and DB contention.
- **Implementation effort:** Small (1 day).
- **Regression risk:** Low-Medium (must carefully map mutations that affect cross-view derived state — e.g. deleting a connection affects `connections`, `memory`, `overview`, and `diagnostics`).
- **Dependencies/prerequisites:** None.
- **Validation & acceptance criteria:** Playwright E2E suite (especially `design-workspaces.spec.ts`, `coding-workflow.spec.ts`, `assistant.spec.ts`, and `live-smoke.spec.ts`) passes across reloads with network-request assertions verifying no unrequested `/api/diagnostics` or `/api/projects` storms on unrelated mutations.
- **Timing:** **Now** (Batch 1 or Batch 2 — completely independent of Go changes!).

#### Change 3.2: Split `workspace.tsx` (1,549 lines) & `imports.tsx` (1,030 lines) + Deduplicate UI Primitives
- **Current problem:** Two TSX files hold auth, custom query/hash routing, commitments CRUD, coding runs UI, settings sections, computer-use gate, diagnostics, AI imports wizard, SVG entity graph, decision conflicts, project timelines, and agent pairing. Shared primitives (`Field`, error formatting, pagination) are duplicated across files.
- **Supporting evidence:** `frontend/app/workspace.tsx` (1,549 lines), `imports.tsx` (1,030 lines), `personal-actions.tsx:24`, `components/ui.tsx`.
- **Proposed change:** Extract feature modules without altering CSS classes, DOM roles/labels, or Playwright selectors:
  - `frontend/app/components/shared.tsx` (shared `Field`, `ErrorBanner`, `formatErrorMessage`, `Pagination`)
  - `frontend/app/views/auth.tsx` (sign-in / register screen)
  - `frontend/app/views/commitments.tsx` (`Loops`, `TaskSheet`, `TaskEditor`, `DependencyEditor`, `DraftSheet`)
  - `frontend/app/views/coding-runs.tsx` (`Runs`)
  - `frontend/app/views/settings/` (`connections.tsx`, `models.tsx`, `computer-use.tsx`, `diagnostics.tsx`)
  - Split `imports.tsx` into `imports-wizard.tsx`, `project-workspace.tsx`, `entity-graph.tsx`, and `agent-connections.tsx`.
  - Wrap custom `window.location` query/hash navigation in a single React hook (`useAppNavigation`) replacing ad-hoc listeners in `Shell`, `MemoryView`, and `SettingsSections`.
- **Expected benefit:** Clean feature ownership, faster TypeScript editing, easier testing, zero regressions to recent design redesign (`docs/claude-design-redesign.md`).
- **Implementation effort:** Medium (2–3 days).
- **Regression risk:** Low (pure component extraction; exact same props, accessible labels, and CSS selectors).
- **Dependencies/prerequisites:** Change 3.1 (`query-keys.ts`) makes split views trivial to wire cleanly.
- **Validation & acceptance criteria:** `tsc --noEmit`, `next build`, all 45 Playwright specs (`21+` files), and unmocked `./scripts/verify_live.sh` pass with zero console/network errors and visual parity.
- **Timing:** **Now** (Batch 3).

---

### Batch 4 — Execution Engine Boundary & Measured Performance Hardening (**Later / Pre-P3-09**)

#### Change 4.1: Define `ExecutionEngine` Interface Around Coding Spool & DAG *(Done — `codex/refactor-batch-4`)*
- **Current problem:** `backend/coding.go`, `coding_routing.go`, `workflow_execution.go`, and `worker.go` directly couple Continuum's DB worker to filesystem spool paths (`CODING_SPOOL`), host registry JSON polling, and local CLI detection (`exec.LookPath("codex")`).
- **Supporting evidence:** `coding.go:657-971` (`executeCoding`, `pollCodingSpool`), `coding_routing.go`, `workflow_execution.go:300-661` (`advanceWorkflow`), `ORCHESTRATOR_EVALUATION.md`, `CONTINUUM_BACKLOG.md` (`P3-09`, `P3-10`).
- **Implemented:** Added `ExecutionEngine` interface and `SpoolRunnerAdapter` in `backend/internal/execengine/engine.go`, wired `execengine.Service` to depend on `ExecutionEngine` (defaulting to `NewSpoolRunnerAdapter()` in `backend/main.go`), preserved all wire formats / `coding.go` thin wrappers / 20s stop grace / `uncertain` recovery / `codingApprovalOverlaps` / `codingApplyDispatchOverlap` / `VerifyCodingOutcomeArtifact` / `RecordCodingRunHandoff` / `RecordCodingApplyMemory`, and added contract tests in `backend/internal/execengine/engine_test.go`.
- **Expected benefit:** Directly provides the clean pluggable seam required by `P3-09` (**Agent Runtime & Harness Evaluation**) and `P3-10` (**External Agent Harness & Protocol Evaluation**) so external execution engines (`itervox` / `oh-my-symphony` / ACP harness) can be benchmarked side-by-side without rewriting Continuum workflows or memory integration.
- **Implementation effort:** Medium (2 days).
- **Regression risk:** Medium (must preserve exact cancellation, 20s stop grace, `uncertain` recovery, and `events.ndjson` streaming behavior).
- **Dependencies/prerequisites:** Completion of Change 2.2d (`internal/execengine` extraction).
- **Validation & acceptance criteria:** All `TestCoding*` tests (`coding_artifact_test.go`, `coding_dag_test.go`, `coding_events_test.go`, `coding_routing_test.go`, `coding_phase9_test.go`), `runner/*.test.mjs`, `runner/sandbox-test.mjs`, and `coding-workflow.spec.ts` pass against `SpoolRunnerAdapter`.
- **Timing:** **Later** (immediately preceding `P3-09`/`P3-10` prototype evaluation).

#### Change 4.2: Targeted Hot-Path Profiling & Scoped Lock / Alias Index Optimization *(Mostly satisfied by `P2-04`, PR #37, `036.sql`)*
- **Status note:** `resolveSearchContext` is ~320µs at 5k sources with `sources_alias_candidates_idx` (`036.sql`), `embedStatusCache` is invalidated by `users.retrieval_revision`, and `HomeCapabilities` is already called once per turn in `backend/internal/home/planner.go`. An `entity_aliases` table is not needed; `lockOwner` narrowing remains deferred until concurrent sync-vs-Home lock wait is benchmarked.
- **Current problem:** Unmeasured scaling bottlenecks in: (a) `lockOwner` coarse user-level `FOR UPDATE` row lock serializing background sync/proactive/embed work against interactive Home turns; (b) uncached `resolveSearchContext` full-entity + body regex scan on every search/Home turn; (c) per-request `homeCapabilities()` DB+disk reads marshaled inside the 6-turn loop; (d) `searchMemory` running a full source+embedding status query per semantic search.
- **Supporting evidence:** `memory_context.go:40-50`, `memory.go:612-625`, `home.go:952-1079`, `worker.go`.
- **Proposed change:**
  1. **First measure:** Expand `home_benchmark_test.go` with a reproducible synthetic 5,000-source DB benchmark (`BenchmarkSearchAndHomeLatency`) to get exact p50/p95 query & lock wait numbers *before* changing locking or caching.
  2. **Based on measured numbers:** (a) Replace regex scan in `resolveSearchContext` with an indexed `entity_aliases` table or pre-extracted alias column populated at `ingest()` time; (b) Scope background connection sync locks to `(owner, connection)` or job target row instead of `lockOwner(users)` wherever memory/approval seals don't require user-wide serialization; (c) Cache immutable capabilities per turn rather than rebuilding mid-turn.
- **Expected benefit:** Removes single-user background-sync blocking on Home UI and prevents `resolveSearchContext` degradation as source counts pass 1,000+ documents (`P1-10` / `P1-11`).
- **Implementation effort:** Medium (2–3 days including benchmark + migration).
- **Regression risk:** High for lock-scope changes (`lockOwner` protects several cross-table invariants such as 24h external caps and coding overlap checks — any lock narrowing MUST keep `lockOwner` on approval, cap reservation, and revocation transitions).
- **Dependencies/prerequisites:** Baseline Go benchmark (`Benchmark*`) on realistic multi-thousand-source fixture; `internal/memory` modular boundary (Change 2.2a).
- **Validation & acceptance criteria:** Measurable p95 improvement in `BenchmarkSearchAndHomeLatency` + 100% pass rate on `go test -race ./...` (especially `TestHomeConcurrentRetryExecutesSideEffectsOnce`, `recovery_matrix_test.go`, `isolation_revocation_test.go`).
- **Timing:** **Later** (after Batches 1–3, driven by measured corpus benchmark).

#### Change 4.3: Clean Up Test Rate-Limit CI Workaround & Local Orphaned Docker Containers *(Complete)*
- **Status note:** `.github/workflows/ci.yml` uses `CONTINUUM_TEST_MODE=1` / `CONTINUUM_AUTH_RATE_LIMIT=200` with no API restarts, and `Makefile` provides `test-clean`.
- **Current problem:** `.github/workflows/ci.yml:61-90` restarts the API container 3 times between Playwright batches to reset in-memory auth rate limits, and `docker ps` reveals 16 orphaned test/browser DB containers running locally for weeks.
- **Supporting evidence:** `.github/workflows/ci.yml:61-90`, `scripts/verify_live.sh`, `docker ps` baseline.
- **Proposed change:** Support a test-only rate-limit config override (explicitly gated behind non-production `CONTINUUM_TEST_MODE=1` or explicit high burst limit env, never active by default in production) OR consolidate E2E session setup to reuse verified test sessions, eliminating the 3 API restarts in `ci.yml`; add a `make test-clean` / cleanup guard in test scripts so disposable `pgvector` containers always remove themselves (`docker rm -f` / `--rm`).
- **Expected benefit:** Faster CI runs, cleaner local developer machines.
- **Implementation effort:** Small (0.5 day).
- **Regression risk:** Low (keep production auth rate-limiting strictly unchanged when `CONTINUUM_TEST_MODE` is unset).
- **Dependencies/prerequisites:** None.
- **Validation & acceptance criteria:** Full CI workflow runs without container restarts or 429 rate-limit flakes; `docker ps` stays clean after test runs.
- **Timing:** **Now** or **Batch 3**.

---

### Changes Explicitly Marked **Not At All**

| Rejected Idea | Why Not |
| --- | --- |
| **Microservice extraction (splitting Memory, Home, Worker into separate network services)** | Adds RPC failure modes, breaks PostgreSQL transactional guarantees across approvals/disclosures/revocations, and increases operational overhead (`docker-compose` footprint) for a local-first single-user system. |
| **ORM / SQL codegen framework migration (e.g., GORM, Ent, sqlc full rewrite)** | Existing parameterized `pgx/v5` SQL (`memory.go`, `migrations/*.sql`) gives exact control over `pgvector`, `FOR UPDATE SKIP LOCKED`, `FOR SHARE`, and `LATERAL` joins. Keep `pgx` raw SQL cleanly inside package repositories instead of adding generated boilerplate. |
| **Replacing PostgreSQL/pgvector or Next.js/React Query** | The existing stack matches local-first self-hosting cleanly and has minimal dependencies (`5` Go deps, standard Next.js 16 + React Query). |
| **Adding Redis / external cache or job broker** | Postgres `jobs` table + `FOR UPDATE SKIP LOCKED` already provides durable atomic leases with zero extra operational infrastructure. |

---

## 4. Backlog Cross-Reference (`CONTINUUM_BACKLOG.md`)

| Refactoring Item | Backlog Items Resolved, Affected, or Unblocked | Relationship |
| --- | --- | --- |
| **Change 1.1 & 1.2** (Dead code, OpenAPI sync, Go/Python security parity) | **`P2-11`** (API/OpenAPI reconciliation), **`P2-17`** (Prompt security & MCP bounds), **`P1-13`** (Shared agent memory) | **Hardens / Maintains:** Removes remaining doc drift (`assistant_route`) and locks Go/Python security parity |
| **Change 1.3** (Unified 19-tool registry & schema) | **`P1-05`** (Tool capability matrix), **`P1-22`** (Browser automation), **`P1-23`** (Mixed personal+coding workflows), **`P3-07`** (Tool extensibility) | **Unblocks:** Eliminates 6-file boilerplate before adding browser (`P1-22`) or future actions (`P3-02`, `P3-07`) |
| **Change 2.1 & 2.2** (Remove `homeCapture`, extract `internal/*` packages) | **`P1-13`** (Codex/Claude shared memory), **`P3-04`** (Multi-device sync), **`P3-09`** (Runtime evaluation) | **Prerequisite:** Separates `internal/memory` so coding/external agents & future runtimes consume a stable Go package & API without `homeCapture` |
| **Change 3.1 & 3.2** (Scoped React Query keys, split `workspace.tsx`/`imports.tsx`) | **`P1-16`/`P1-17`** (Project memory & workspace UI), **`P2-07`** (UI polish) | **Improves:** Fixes multi-view refetch storms and simplifies UI component maintenance without changing UX |
| **Change 4.1** (`ExecutionEngine` interface over coding spool/DAG) | **`P2-01`** (Coding DAG), **`P1-19`** (Live coding providers), **`P3-09`** & **`P3-10`** (Agent/external harness evaluation) | **Direct Prerequisite:** Provides the exact adapter seam demanded by `P3-09`/`P3-10` evaluation gates before choosing `itervox`/`oh-my-symphony`/ACP |
| **Change 4.2** (Benchmark & `lockOwner` / alias query optimization) | **`P1-10`/`P1-11`** (Retrieval accuracy & association), **`P1-06`/`P1-07`** (Observation loop) | **Protects:** Prevents background sync/proactive scans from blocking interactive Home latency under larger owner corpora |

---

## 5. Effort, Risk, Testing & Rollback Strategy

### 5.1 Estimated Effort Summary

| Phase | Scope | Estimated Effort | Can Run Alongside Features? |
| --- | --- | --- | --- |
| **Batch 1 (Now)** | Dead code removal (1.1), security/SQL parity (1.2), scoped React Query invalidation (3.1), CI rate-limit/container cleanup (4.3) | ~2.5–3 days | Yes — zero public contract breakage |
| **Batch 2 (Now)** | Remove `homeCapture` (2.1), unify 19-tool schema (1.3), extract `internal/core` + `internal/memory` + split `models.go` (2.2a/2.2b) | ~6–8 days | Yes — 1 package/PR behind unchanged HTTP API |
| **Batch 3 (Next)** | Split `home.go`, `runs.go`, `workspace.tsx`, `imports.tsx` (2.2c/2.2d, 3.2) | ~5–6 days | Yes — pure internal/component extraction |
| **Batch 4 (Later / Pre-`P3-09`)** | `ExecutionEngine` seam (4.1) + benchmark-driven `lockOwner`/alias indexing (4.2) | ~4–5 days | Execute right before `P3-09`/`P3-10` evaluation |

### 5.2 Top Risks & Mitigations

1. **Ollama constrained JSON schema sensitivity (Change 1.3):** Local small models (`qwen3:4b`) depend on schema field ordering (`action` before `payload`). *Mitigation:* Golden schema diff assertions + mandatory live Ollama verification (`TestHomeWithLocalOllama`, `TestHomePlannerBenchmark`).
2. **Breaking cross-view cache freshness when removing bare `invalidateQueries()` (Change 3.1):** *Mitigation:* Write an explicit mutation -> affected-keys matrix verified by all 45 Playwright specs across `page.reload()`.
3. **Narrowing `lockOwner` too early (Change 4.2):** *Mitigation:* Defer lock narrowing until Batch 4 after package boundaries isolate exact invariants (`seal`, `reserveAutomaticExternalActions`, `codingApprovalOverlaps`) and benchmark proves lock contention exists.

### 5.3 Testing, Acceptance & Mandatory Live Browser Verification Contract

Per [AGENTS.md](file:///Users/rohankohli/continuum/AGENTS.md) and [LIVE_VERIFICATION.md](file:///Users/rohankohli/continuum/docs/testing/LIVE_VERIFICATION.md), **every** refactoring PR MUST pass:
1. `docker run --rm ... golang:1.26-alpine go vet ./...` and full `CGO_ENABLED=1 go test -race -count=1 ./...` against PostgreSQL 17 + pgvector (plus opt-in `HOME_TEST_OLLAMA=1` for Batch 1.3/2.1).
2. `npm --prefix frontend run check && npm --prefix frontend run build`, `npm --prefix runner run check && (cd runner && node --test *.test.mjs)`, and `python3 -m unittest discover -s scripts -p "test_*.py"`.
3. For any PR touching API serialization, schemas, or frontend TSX: full `make dev` rebuild with embedded `CONTINUUM_REVISION`, verified matching `/api/health/ready` + `X-Continuum-Revision`, zero console/network `>=400` errors, all Playwright specs, and unmocked `./scripts/verify_live.sh` saved to `.continuum/verification/` following the required completion report format.

### 5.4 Migration & Rollback Strategy

- **Batches 1–3 require zero database schema changes (`035.sql` stays intact).** Rolling back any refactoring PR is a standard `git revert` + container rebuild with zero DB migration risk.
- **Batch 4 (`entity_aliases` or index additions in Change 4.2):** Must use additive-only forward SQL migration (`CREATE TABLE IF NOT EXISTS` / `CREATE INDEX`), populated lazily or via idempotent worker backfill, so older binaries remain compatible across rollback.

---

## 6. Deferred Decisions & Unresolved Questions

1. **Timing of `POST /api/projects/{id}/codex-grant` removal:** Wait until external scripts or test suites verify zero live callers, or deprecate with a header first?
2. **External Execution Engine Target (`P3-09` / `P3-10`):** Should `SpoolRunnerAdapter` wrap an HTTP/ACP transport (`itervox` / `oh-my-symphony` / `T3 Code`) once Change 4.1 defines `ExecutionEngine`, or remain the default local execution adapter indefinitely? Defer decision to `P3-09`/`P3-10` comparative benchmarks.
3. **Database lock granularity (`lockOwner`):** Defer replacing user-row locks with finer-grained locks until Batch 4 realistic-corpus benchmarking (`BenchmarkSearchAndHomeLatency`) quantifies actual wait time during concurrent Gmail/Files sync + Home turns.
4. **`next.config.ts` / Bundle Budget:** Check whether any chart/markdown/SVG utilities will be added for `P1-16`/`P3-03` before altering frontend build chunking beyond removing unused `zod`/`clsx`/`tailwind-merge`.
