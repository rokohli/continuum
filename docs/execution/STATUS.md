# Continuum execution status

This document tracks **tested `main`** and the **installed local stack** separately, and retains the December 2–4 integration snapshot below as historical evidence. For per-item acceptance criteria and open blockers, see [the development backlog](../../CONTINUUM_BACKLOG.md).

## Current `main` and installed release status

| Surface | Revision / Schema | Observed state |
| --- | --- | --- |
| **Tested `main` / HEAD** | `3d2ac7e` (post-`ded09f1`, migrations `001.sql`–`031.sql`) | Hosted GitHub Actions [CI run `51294847141`](https://github.com/rokohli/continuum/actions/runs/51294847141) passed `go vet ./...`, `go test -race ./...`, frontend/runner TypeScript, runner unit tests (`32/32`), Python MCP/eval/setup tests (`17/17`), `make dev` revision verification, unmocked `live-smoke.spec.ts`, and all Chromium E2E batches. Subsequent commit `3d2ac7e` closed `P0-01` and `P1-16` with live Project Memory Overview/Goals/Next-tasks E2E verification. |
| **Installed local stack** | Local Compose (`compose.yaml`, `compose.files-local.yaml`, `compose.files-project.yaml`), schema `031.sql` | Rebuilt and rolled out from `6a410a4` after taking quiesced backup `.continuum/backups/rollout-6a410a4/db-031-quiesced.dump` and verifying disposable `pg_restore` into `continuum_restore_check` (`owners=8, turns=5, sources=5422, grants=6, monitor=1, tasks=1608`). `/api/health/ready` confirmed `schema=031.sql`, `files` and `github` synced (`sources=5426`), `node runner/sandbox-test.mjs` passed against `continuum-coding:local`, and `./scripts/verify_live.sh` passed (`2 passed, 1 skipped`, `0` console/page/network errors). |
| **Capabilities on `main`** | Schema `031.sql` | Home one-prompt task execution (`P1-01`), safe `settings.update` (`P1-02`), scoped persistent threads (`P1-03`), task/receipt loop (`P1-04`), 19-tool Personal Actions matrix including `calendar.update`, `calendar.delete`, `github.issue.update`, `coding.run`, and `coding.apply` (`P1-05`, `P1-21`), three-tier approval policies (`ask`, `local`, `full`) with 24h cap (`P0-03a`), reversible decision conflict resolution (`P1-12`), knowledge capture `user_note` + `remember`/`forget` + turn promotion (`P1-25`), hardware-aware Ollama + hosted disclosure (`P0-02`, `P1-18`), project objectives/goals/next tasks (`P1-16`), live Codex MCP shared memory (`P1-13`), and 7-subsystem diagnostics/redacted bundle/backup drill (`P2-09`). |
| **Open release/acceptance gates** | — | Live external cloud API billing acceptance (`P0-02`), live OAuth/Calendar/Gmail/GitHub write acceptance on named disposable accounts (`P0-03`, `P0-04`, `P0-07`), Linux `EXDEV` bind-mount and live `local-cli` provider acceptance (`P0-06`), Claude Code / Cursor live MCP auth (`P1-13`), owner-labeled observation/Prepare evaluation (`P1-06`–`P1-09`), and owner-corpus retrieval scoring (`P1-10`–`P1-11`). |

## Local main continuation (post-`4f1d5f9`)

- **P1-16 (`375df48` / `3d2ac7e`):** Added recorded objective/goal extraction (`technicalLine`), active `Status:` and `FileNote.properties.status` aggregation (`known_status`, `status_source`, `objectives`) in [`backend/import_projects.go`](../../backend/import_projects.go), accessible Goals rendering in [`frontend/app/imports.tsx`](../../frontend/app/imports.tsx), `TestProjectObjectivesAndRecordedStatusCoverage`, and unmocked `live-smoke.spec.ts` Project Memory verification.
- **P1-21 (`c5def1f`):** Added SHA-256 coding artifact verification, clean `.continuum-handoff-<id>.patch` handoff staging, manual-approval `coding.apply` patch integration with path/symlink/base-SHA/clean-tree enforcement in [`runner/host.mjs`](../../runner/host.mjs) and [`backend/coding.go`](../../backend/coding.go), verified `agent_handoff` memory recording, UI review actions, and full test coverage (`TestCoding*` 11/11, `runner/sandbox-test.mjs`, runner unit tests, and mocked coding Playwright specs).
- **P1-10 & P1-11 (`ded09f1`):** Preserved manual `confirmed`/`excluded` `source_entities` overrides during non-file provider `ingest()`, added `repository:`/`repo:` association and Markdown `repository:` frontmatter support, added temporal window disambiguation (`temporal_disambiguation`) for ambiguous shared project slugs, extended [`backend/memory_evaluation_test.go`](../../backend/memory_evaluation_test.go) (`citation-precision=1.000`, `cross-project-leakage=0/50`, `TestMemoryRealisticRetrievalAndAssociationEvaluation`), and upgraded [`scripts/memory_eval.py`](../../scripts/memory_eval.py) (`13/13` Python tests).
- **P0-01 & P2-08 (`6a410a4`..`3d2ac7e`):** Embedded `CONTINUUM_REVISION`/`build_time`/`schema` metadata in health endpoints, `<meta name="continuum-revision">`, and `X-Continuum-Revision`; added unmocked `live-smoke.spec.ts`, `scripts/verify_live.sh`, `.github/workflows/deploy-verify.yml`, and browser MCP setup (`scripts/setup_browser_mcp.py`). Pre-rollout rehearsal (`001..031` clean install + `db-026-quiesced.dump` -> `031.sql` upgrade preserving `owners=7`, `turns=5`, `sources=5242`, `grants=6`, `monitor=1`), live stack rollout, and hosted CI closed `P0-01`.

---

## Historical integration snapshot (December 2–4, 2026)

> **Historical note:** The sections below record the pre-`main` December 2–4 integration worktree (`/private/tmp/continuum-phase-7-9`, branch `codex/phase-7-9-follow-through`, schema `019.sql`–`023.sql`) before it was merged into `main`. Current `main` uses migrations `001.sql`–`031.sql` as documented above.

The integration worktree was `/private/tmp/continuum-phase-7-9` on `codex/phase-7-9-follow-through`, based on `5d2e3b60ee15134b85a7916503b0292c8ec934e1`. The candidate combined the preserved Phase 7B work, Phase 7A and 8 changes, Phase 9 sequences, and the fixes from that review. The original candidate worktrees and recovery archive are documented in the [handoff](HANDOFF.md).

### Historical combined local release (December 4, 2026)

The earlier local release branch combined the Phase 7–9 candidate and the deployed UI simplification at `330f8a1`. The candidate checks below describe that original checkout, which retained Activity migration `020.sql`, coding workflows and decision resolution as `021.sql` and `022.sql`, and the trial feedback timestamp as `023.sql`.

## Implementation and remaining acceptance

| Phase | Current candidate | Open work or evidence |
| --- | --- | --- |
| 1–4 · Foundation, memory and Personal Actions | Existing local storage, ingestion, retrieval, corrections, exact approvals and read-back were exercised by the regression suite. | Exact hosted-excerpt consent, real archive variants, correction propagation beyond tested consumers, and richer standalone recovery remain open. [Acceptance matrix](ACCEPTANCE.md) |
| 5–6 · Home and shared memory | Home continues checklist and timestamp clarification in chat, and selected task revisions and decision states are checked at approval and execution. Scoped agent reads return project context, source search, and decision resolution. Agent read audit includes scope, optional session and returned IDs. | The live DecisionCore workflow and two authenticated Codex sessions are historical evidence. The current candidate uses fixtures. Broader natural-language planning and Claude Code model-session acceptance remain open. [Home](HOME.md) · [Agent memory](AGENT_MEMORY.md) |
| 6A–6D · Observation, ranking and Prepare | The trial retains its ordering. Prepare can propose a free weekday slot before the deadline, under exact approval. Feedback stays reversible. | Label missed signals and usefulness on authorized sources. Measure precision and recall. Complete a live Prepare-to-verified workflow and define contracts for meeting packets and broader proactive plans. [Prepare](PHASE_6C.md) |
| 7A · Connections | Integrated initial sync and retry status, Gmail backfill and credential recovery, GitHub revoke guidance, existing one-click Google scopes, and vault indexing. OAuth reconnect re-arms a retry blocked on authentication. | Fresh OAuth, upstream revocation, expiry, and first-use indexing require named accounts. Host folder mounting still needs operator setup. [Connections](PHASE_7A.md) |
| 7B–7C · Project Memory and navigation | Mobile pan and zoom, linked evidence, reversible conflict adjudication, scoped correction propagation, and reference export. | Owner walkthrough, larger owner datasets and a workspace restoration contract. [Project Memory](PHASE_7B.md) · [Navigation](PHASE_7C.md) |
| 8 · Feedback | Routine Home ordering is explicit, off by default and reversible. Revoked evidence stops influencing the ranking. The trial is held out from the optional Home order. | Chronological owner-rated relevance and broader goal, routine and communication preferences. [Personalization](PHASE_8.md) |
| 9 · Coding | Two to six ordered coding steps bind to one approval and a shared deadline. Matching receipts release subsequent steps. Cancellation, receipt-only reconciliation and overlap protection are available. | Parallel workflow dependencies, verified artifact transfer, reviewed patch application, provider session resume, and authenticated provider, quality, cost and quota comparisons. [Coding](PHASE_9.md) |

## Integrated fixture checks

- Go race and vet passed on a fresh PostgreSQL 17 and pgvector database with all 22 migrations. The race run took 165.7 seconds. A separately seeded 019 database advanced to 022, retained its project, and passed the decision resolution, scoped agent handoff and coding sequence tests.
- Twenty Chromium journeys passed across isolated stacks. The browser coding journey reviewed fixture responses. The writable-file journey used the actual disposable API, worker and file mount to verify the approved edit. The import journey verified decision confirmation and undo plus the agent audit's returned record ID. Larger combined runs exposed the login cap and fixture reuse, so the journeys ran in separate groups.
- Frontend and runner TypeScript, the production web image build, three Python launcher tests, 12 adapter and gateway tests, and the isolated runner smoke passed. The runner smoke checked pinned snapshots, pre-start fallback, reported usage, cancellation, patch boundaries and separate-checkout concurrency.
- The changed code and test file fingerprint is SHA-256 `d755bd960d9f7959c7765dd5a80dfbd8dece3a02594599590307526afcfc828d`. It covers tracked modifications and new regular files under `backend`, `frontend`, `runner` and `scripts`. It hashes each sorted relative path, a NUL byte, and that file's binary SHA-256 digest.

### Historical installed observation trial (schema `019.sql`)

A read-only check during that earlier continuation found healthy readiness, migration `019.sql`, and zero queued or executing runs. The one active trial had 32 scans, 1,695 inspected revisions, three stored suggestions and zero ratings. The recorded processing time was 1,061 ms total and 124 ms maximum. These counters measure activity and scan processing. Usefulness, precision and recall require labels.

### Historical local model and resource checks (December 2–4, 2026)

- Existing Ollama models passed all four synthetic evaluation tests. Scoped hybrid retrieval recalled 70 of 70 labeled evidence items at five, with a 39.3 ms p95. The Qwen3 4B answer test passed 30 of 30 supported answers, 15 of 15 abstentions, five of five conflicts, and all 70 labeled citations.
- The local planner produced an exact file proposal in one call at 2.25 seconds and 307 tokens. The fixture approved it and verified the file. The 500-file unchanged-scan benchmark measured 8.83 ms and 4.93 MB of allocations per scan across three iterations.
- Independent CLI processes contributed and read the same scoped handoff after an API restart. Replay retained its ID, a separate Claude-scoped grant found the handoff through source search, and revoking the Codex grant stopped its reads.
