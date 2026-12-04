# Continuum execution status

The integration worktree is `/private/tmp/continuum-phase-7-9` on `codex/phase-7-9-follow-through`, based on `5d2e3b60ee15134b85a7916503b0292c8ec934e1`. The candidate combines the preserved Phase 7B work, Phase 7A and 8 changes, Phase 9 sequences, and the fixes from this review. The original candidate worktrees and recovery archive are available from the [handoff](HANDOFF.md).

## Combined local release

The local release branch combines the Phase 7–9 candidate and the deployed UI simplification at `330f8a1`. The candidate checks below describe its original checkout. The combined tree retains the deployed Activity migration `020.sql`, carries forward coding workflows and decision resolution as `021.sql` and `022.sql`, and adds the trial feedback timestamp as `023.sql`.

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

## Installed observation trial

A read-only check during this continuation found healthy readiness, migration `019.sql`, and zero queued or executing runs. The one active trial had 32 scans, 1,695 inspected revisions, three stored suggestions and zero ratings. The recorded processing time was 1,061 ms total and 124 ms maximum. These counters measure activity and scan processing. Usefulness, precision and recall require labels.

## Local model and resource checks

- Existing Ollama models passed all four synthetic evaluation tests. Scoped hybrid retrieval recalled 70 of 70 labeled evidence items at five, with a 39.3 ms p95. The Qwen3 4B answer test passed 30 of 30 supported answers, 15 of 15 abstentions, five of five conflicts, and all 70 labeled citations.
- The local planner produced an exact file proposal in one call at 2.25 seconds and 307 tokens. The fixture approved it and verified the file. The 500-file unchanged-scan benchmark measured 8.83 ms and 4.93 MB of allocations per scan across three iterations.
- Independent CLI processes contributed and read the same scoped handoff after an API restart. Replay retained its ID, a separate Claude-scoped grant found the handoff through source search, and revoking the Codex grant stopped its reads.
