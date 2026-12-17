# Continuum — Remaining Development Backlog

**Audit:** 2026-12-07 (Reconciled 2026-12-14) · **Repository:** [rokohli/continuum](https://github.com/rokohli/continuum) · **Baseline:** [`29adf61`](https://github.com/rokohli/continuum/commit/29adf6135badefe45a83cc15504c6ba7fd3ef4ec) (plus local P0-05/P0-06 working-tree hardening)

## Scope and execution rules

North star: local-first persistent intelligence that turns one natural-language request into a grounded, authorized, verified outcome; proactively prepares useful work; shares durable context across agents. This backlog supersedes historical phase checklists for planning, not their evidence records. Historical audit evidence is retained below. The active implementation cycle follows AGENTS.md: reliable Home execution and minimal Codex shared memory.

- **P0:** release/safety gates; **P1:** core product completeness; **P2:** reliability, quality and usability refinements; **P3:** expansion requiring product or architecture decisions. Priorities are proposed, not owner-approved.
- Status vocabulary: **Not started**, **Partially implemented**, **Blocked**, **Implemented but unverified**. Evidence qualifiers: **Confirmed** = explicit missing capability or acceptance gap in inspected sources; **Unverified** = implementation exists but current live behavior not established; **Proposed** = product refinement, not an asserted defect.
- Each checkbox represents remaining work, not an entire historical phase. Keep IDs stable; close only with acceptance evidence, tested commit, environment, and dated result. Split with suffixes if needed. Reconcile against current HEAD before editing; skip already satisfied subtasks and document evidence. Do not infer a deployment from a merge, a real provider result from mocks, or quality from a successful process exit.
- Reuse Go/PostgreSQL/pgvector, Home, Personal Actions, existing owner-scoped source/decision contracts and runner. No second orchestrator or memory database. Default local inference; cloud explicit and bounded. Preserve observation trial order and feedback. Use disposable DBs/accounts first; live writes need named destinations and appropriate owner authorization. Do not silently broaden grants or enable autonomy.

## Baseline and evidence limits

**Supplemental scope review:** Browser/desktop use was explicitly deferred in Product Vision §13, but omitted as an actionable task in the first backlog. The additions below preserve existing IDs and distinguish confirmed vision gaps from proposed expansions (not newly established code defects). No fresh deployment/test run was performed for this supplement.

- [PR #1](https://github.com/rokohli/continuum/pull/1) merged Phase 7–9 on December 4. [PR #2](https://github.com/rokohli/continuum/pull/2) merged Home, shared memory, approval safeguards and migration 027 at `648d36b`. [PR #3](https://github.com/rokohli/continuum/pull/3) merged provider recovery at `f95d4bb`. [PR #4](https://github.com/rokohli/continuum/pull/4) (`8bb7575`), [PR #5](https://github.com/rokohli/continuum/pull/5) (`fb83caf`), and [PR #6](https://github.com/rokohli/continuum/pull/6) (`29adf61`, adding migration 028) merged P0-05a–c revocation fixes on December 11–12. [HEAD CI on `29adf61`](https://github.com/rokohli/continuum/actions/runs/48958819750) finished green. On December 11, the installed API reported ready on schema 026. Recent sync within 24 hours was GitHub 1/1, Calendar 0/2 and Gmail 0/1.
- Later commits: [`f7fdca2`](https://github.com/rokohli/continuum/commit/f7fdca21950f1a2df0da28a676e6e340f6b17a86) host folder sync/local CLI/handoff recall; [`685a57f`](https://github.com/rokohli/continuum/commit/685a57f535200b93381bd5a0082f074591a16662) Cursor/Grok MCP and folder mounts; [`a2894c8`](https://github.com/rokohli/continuum/commit/a2894c868e3d8d8a7ed23e6131fc117b3c053023) approval policies/persistent turns; [`4b28201`](https://github.com/rokohli/continuum/commit/4b2820198711ff872e62cc5d2b9a261c39ad17ca) Calendar delete; `baa41b6`, `aa05c02`, `b26dbc3` Home review/layout/agenda-first fixes. Do not reimplement these by default.
- Historical reports: DecisionCore file + Calendar live verified Dec 3; two independent authenticated Codex sessions exchanged a synthetic handoff Dec 2. Candidate retrieval 70/70 evidence at five, 39.3 ms p95; Qwen3 4B 30/30 answers, 15/15 abstentions, 5/5 conflicts. Observation trial snapshot: 32 scans, 1,695 revisions, three suggestions, zero ratings. These are historical, not HEAD measurements.
- Audit examined repository tree, recent commits, PR/issue/CI listings, execution reports, and selected implementation files/symbols. No live stack access, test execution, full line-by-line review of all files, or private unpushed worktree inspection. Repository-relative references below assume this file is placed at root. Proposed thresholds are to be calibrated against owner workloads.

## P0 — Production and safety gates

- [ ] **P0-01 · Reconcile and release current main** — Implemented but unverified / Unverified
  - **Remaining:** Record deployed API/worker/web/runner SHA, schema and configuration; review HEAD CI; test clean install and installed-schema upgrade on a restored backup; preserve volumes, grants, trial and Home history; document rollback including incompatible migrations. The approval-cap slice adds migration 027. Quiesce older API and worker processes before migration. Older workers cannot resume file replacements staged by the upgraded worker. A rollback to the earlier API needs manual external approval while the 24-hour window drains because that API counts retained run events.
  - **Dependencies/blockers:** Operator access, backup, release approval.
  - **Acceptance:** HEAD CI green; backup restore and upgrade pass; deployed SHA/schema recorded; readiness, sync, Home and runner smoke pass; rollback rehearsed.
  - **December 9 evidence:** Local `main`, `origin/main` and public main agreed on `b26dbc3`. [Exact baseline CI](https://github.com/rokohli/continuum/actions/runs/47789593969) finished green. Installed API reported ready on 026. Image IDs lacked source commit labels. A disposable 023 dump restored, advanced to 026 and preserved its seeded account; the original fixture stayed on 023. A restore of actual owner data and a release/rollback rehearsal remain gated.
  - **Release acceptance follow-up:** Candidate `f52e94a` built through the production Dockerfiles. Installed API and worker binaries were byte-identical to a clean `b26dbc3` rebuild, and all nine installed static web chunks matched that rebuild. Installed schema is 026. A checksummed synthetic 026 restore, fresh candidate startup, authenticated Home and MCP reads, exact approval and worker verification, and an installed API-image rollback all passed in an isolated stack. This rehearsal predates the schema 027 merge. The owner-data restore and rollout require authorization.
  - **Merged candidate evidence:** Restored a checksummed synthetic schema 026 backup and upgraded it to 027 with the seeded account and Home turn intact. The installed API was ready on 026. The owner-data restore, rollout and rollback rehearsal remain open.
  - **Refs:** [`docs/execution/STATUS.md`](docs/execution/STATUS.md), [`backend/migrations`](backend/migrations), [`.github/workflows/ci.yml`](.github/workflows/ci.yml), [`compose.yaml`](compose.yaml)

- [ ] **P0-02 · Seal hosted inference disclosure** — Partially implemented / Confirmed
  - **Remaining:** Run live hosted-provider acceptance. Expand the hosted Home read set only with equivalent revocation checks and explicit review of each payload.
  - **Dependencies/blockers:** Cloud test credentials only for live test.
  - **Acceptance:** Intercept requests: no unapproved excerpt leaves device, consent expires on changed payload, revoked data excluded, local mode makes no hosted inference calls; audit records consent without raw secrets.
  - **December 9 evidence:** Memory and optional hosted Home require an exact HTTPS destination and serialized-payload review with a five-minute, one-use token. Home defaults to local Ollama. Hosted Home replays local search and calculator results on resume, requires another review before disclosure, and keeps workflow approval manual.
  - [x] **P0-02a · Recheck Memory source rows at cloud dispatch.** On the working tree based on `36e439c`, PostgreSQL rechecks the retrieved source and saved-preference versions and locks those rows through the request. An intercepted-provider test committed a concurrent source suppression while the approved search was waiting for the row. The search withheld the payload and the stale excerpts, and released its unused cost reservation. The existing exact-byte, endpoint drift, replay and sequential revocation checks also passed. [Backend fixture](backend/memory_answer_test.go).
  - [x] **P0-02b · Recheck derived Memory evidence.** Disposable PostgreSQL tests committed a correction or project-link change while the approved search waited for its dispatch lock. Both withheld provider requests and stale results. [Backend fixtures](backend/memory_answer_test.go).
  - [x] **P0-02c · Gate optional hosted Home calls.** Intercepted-provider coverage verified zero sends before review, a fresh review after search content changed, one-use tokens, exact payload bytes, and an independently approved and verified demo draft. [Home fixture](backend/home_test.go).
  - **Still open:** Live hosted-provider acceptance, plus any expansion beyond hosted search and calculation. The disclosure locks can remain held until the bounded provider call finishes.
  - **Refs:** [`backend/home.go`](backend/home.go), [`backend/home_disclosure.go`](backend/home_disclosure.go), [`backend/models.go`](backend/models.go), [`backend/memory_answer.go`](backend/memory_answer.go), [`docs/execution/ACCEPTANCE.md`](docs/execution/ACCEPTANCE.md)

- [ ] **P0-03 · Validate three-tier approval policy and destructive actions** — Partially implemented / Confirmed
  - **Remaining:** Audit new policy branches, defaults, auto-external caps, standalone versus workflow gates, policy changes during queued execution, destructive Calendar deletion and exact target resolution. Verify settings changes cannot self-escalate authority; keep sensitive operations explicitly reviewed unless an intentionally authorized policy covers them.
  - **Dependencies/blockers:** Disposable Calendar and owner-approved policy tests.
  - **Acceptance:** Default ask; unauthorized or stale payload rejected; cap enforced concurrently; delete resolves correct event/account and verifies absence; ambiguous or recurring targets fail safely; receipts distinguish automatic and manual approvals.
  - **December 9 evidence:** Approval is checked at preparation, enqueue and worker start. The rolling cap counts every full-tier step in a workflow. Test coverage includes concurrent contenders for the last slot and a queued downgrade.
  - [x] **P0-03a · Preserve the rolling cap through history cleanup.** On `787701c` plus local changes, migration 027 stores the account, reservation time, and action count. In disposable PostgreSQL 17 with pgvector, replaying the migration preserved recent queue counts and ignored expired events. Deleting standalone and grouped action history left the cap enforced. Concurrent proposals reserved the last slot once, and retention removed expired counts while preserving active counts. Go vet passed, and the full backend race suite passed 212 tests and subtests with seven local-model and observation opt-ins skipped. [Migration](backend/migrations/027.sql), [approval fixtures](backend/personal_actions_test.go).
  - **Still open:** Live approval-policy and Calendar acceptance using authorized disposable destinations. An upgrade can recover only queue events still present at migration time.
  - **Merged:** [PR #2](https://github.com/rokohli/continuum/pull/2) integrated the backlog P0 and approval-cap branches into `main` at `648d36b`. The final head `29eeb4e` passed [PR CI](https://github.com/rokohli/continuum/actions/runs/48512911406), including backend and browser jobs.
  - **Refs:** [`backend/models.go`](backend/models.go), [`backend/home.go`](backend/home.go), [`backend/workflows.go`](backend/workflows.go), [`backend/workflow_execution.go`](backend/workflow_execution.go), [`backend/runs.go`](backend/runs.go)

- [ ] **P0-04 · Exercise crash recovery and external-write idempotency** — Partially implemented / Confirmed
  - **Remaining:** Extend existing workflow recovery to equivalent standalone actions where missing; inspect lost response, worker restart, lease expiry, revocation, partial completion and cancellation. Prefer shared recovery contract over duplicate engines.
  - **Dependencies/blockers:** Disposable provider fixtures; named test accounts for live cases.
  - **Acceptance:** No duplicate event/issue/draft/file write after retries or restart; uncertain never labeled complete; read-back reconciles original attempt; revised payload needs fresh approval; partial outcomes visible.
  - **December 9 evidence:** Standalone uncertain Gmail, Calendar and GitHub actions now support bounded read-only reconciliation against the originally reviewed account and exact hash. A legacy action without an account pin requires a manual provider check.
  - [x] **P0-04a · Verify Calendar and GitHub read-back against approval in fixtures.** Calendar creation shares workflow field checks and a cancelled deletion must match the approved event ID. GitHub verifies exact issue or comment content, the approved comment target and one distinct action marker across a bounded result filtered by the original attempt time. Lost responses produced one write per operation. Mismatches stayed uncertain. [Recovery fixtures](backend/continuum_test.go).
  - [x] **P0-04b · Verify Gmail Sent fields across worker process restart in a fixture.** A worker exited after the intercepted Gmail transport accepted its write. A second OS process recovered the expired lease and verified the original Sent message without a second POST. Read-back checks exact recipient, subject, body, stable message identity, Gmail thread ID and both reply headers. [Restart and field fixtures](backend/gmail_restart_test.go), [Gmail Sent verification](backend/gmail_sent.go).
  - **Merged:** [PR #3](https://github.com/rokohli/continuum/pull/3) at `f95d4bb`. The final head `49611c9` passed disposable focused provider regressions, Go vet and [hosted backend and browser CI](https://github.com/rokohli/continuum/actions/runs/48740905277).
  - **Still open:** Live acceptance on named, authorized provider fixtures, the broader process restart and partial-completion matrix, and reconciliation after a GitHub repository rename. A renamed repository may remain uncertain because its reviewed scope pins the original slug.
  - **Refs:** [`backend/runs.go`](backend/runs.go), [`backend/workflow_execution.go`](backend/workflow_execution.go), [`backend/worker.go`](backend/worker.go)

- [ ] **P0-05 · Verify isolation and revocation end to end** — Partially implemented / Confirmed
  - **Remaining:** Exercise owner/project grants, revoked sources, cached Home turns, derived recommendations, exports, embeddings, shared handoffs and runner receipts; inspect persisted chat retention and secrets/log redaction. Preserve historical audit without exposing revoked source bodies.
  - **Dependencies/blockers:** Disposable two-owner setup.
  - **Acceptance:** Cross-owner access denied; revoked sources excluded from fresh retrieval/planning/export and future ranking; stale proposals invalidated; retained chat behavior explicitly documented and deletion tested.
  - **December 9 evidence:** Scoped agent search excludes suppressed derived decisions. Reviewed replay reports stored state and repeated approval preserves suppression. Fresh independent MCP processes exchanged a synthetic handoff across restart and checked grant revocation and audit redaction. Mounted-file browser coverage also verified that revoked evidence disappeared from fresh search. Broader export and live provider revocation remain open.
  - [x] **P0-05a · Honor project unlink and suppression in fresh reads.** Project resolution, scoped Memory, and workflow planning apply the same confirmed or active relationship rule used by Codex context and exports. Fixtures exercise a stale link alongside an exclusion, a suppressed source backing a task, and an owner re-confirmation. The checklist planner also excludes an unlinked alternative checklist and its notes. Home planning preserves owner-edited titles and assignments backed by active evidence. Revoking the last project link removes an imported title from fresh planning. On the prior code, the fixtures exposed the revoked alias and a spurious checklist choice. The targeted Go race suite and vet passed after the fix with disposable PostgreSQL 17 and pgvector. [Planning and search fixtures](backend/agent_memory_test.go), [checklist workflow fixture](backend/project_review_test.go).
  - [x] **P0-05b · Keep revoked evidence out of cached Home context.** Home builds local follow-ups from owner-scoped server history. Source-backed replies remain in the transcript and require fresh retrieval for model use. Legacy replies and browser-supplied history are excluded from the model input. Home rechecks project context and the versions of all search results a pending workflow could have used. Replies that inherit a different scope are excluded from subsequent reuse. Pending proposals with changed evidence are withheld, and proposals without recorded provenance supply only step types. Numbered checklist replies stay bound to the original turn across retries. Home rechecks the selected path and the provenance of model-derived goals before preparing a workflow. Disposable PostgreSQL fixtures reproduced replay of a deleted source excerpt and a stale proposal on the prior code. The Go race suite and vet verified owner isolation, clarification continuity, multiple search results, revoked checklist choices, and clearing the saved chat. [Home fixtures](backend/home_test.go), [retention behavior](docs/privacy.md).
  - [x] **P0-05c · Remove revoked evidence from recommendations and ranking.** Briefing, Prepare and feedback ranking share the current-evidence checks for primary and related source revisions and provider-derived tasks. A revised observation cannot inherit its prior rating. New card feedback is bound to the displayed revision, including the previous start on Calendar move cards. Historical edits must match the rating displayed in Settings and cannot overwrite a newer rating or train a revised card. A disconnected closed issue can no longer suppress a still-current mail recommendation. Feedback metadata and the trial's ordering rules are preserved. The prior code failed the revoked-backing-source ranking, secondary Calendar evidence and revised-observation regressions. The disposable Go race suite and vet passed after the fix, including the unchanged observation trial and Prepare scenarios. A seeded schema 027 observation retained its ID, publication time and rating through upgrade to 028. [Ranking fixtures](backend/observation_priority_test.go), [worker fixtures](backend/observation_test.go), [migration](backend/migrations/028.sql).
  - **Refs:** [`backend/agent_memory.go`](backend/agent_memory.go), [`backend/retention.go`](backend/retention.go), [`backend/memory.go`](backend/memory.go), [`backend/home.go`](backend/home.go), [`backend/api.go`](backend/api.go), [`docs/privacy.md`](docs/privacy.md)
  - [x] **P0-05d · Seal remaining `source_entities` consumers and verify exports, embeddings, coding handoffs, retention and redaction.** Fixed remaining `relationship<>'excluded'` gaps (which missed dual inferred+excluded rows) and suppressed-source checks in `assistantProjectWork` (`backend/assistant_context.go`), `sourceDetail` (`backend/diagnostics.go`), `entities` (`backend/memory.go`), `taskDetail` `review_evidence` (`backend/api.go`), and `importListing` (`backend/import_api.go`). Disposable PostgreSQL 17 + pgvector tests verified: dual-row unlink/suppression exclusion across all five consumers; `deleteSource` removing coding-run `agent_handoff` from `/api/projects/{id}/export`, `/api/agent-memory`, and `codingHandoffs` (without resurfacing via `runs` fallback); `deleteSource` and `deleteMemory` clearing `embeddings` and blocking `rebuildEmbeddings` re-insertion; `home_turns` 30-row cap, 20-turn read, owner isolation, and `clearHomeTurns`; `enforceRetention` pruning expired mail while preserving `local_file`, `ai_conversation`, and executing-run sources; and audit/diagnostics omitting bearer tokens and revoked bodies. [Isolation & revocation fixtures](backend/isolation_revocation_test.go).
  - **Still open:** Live upstream provider revocation (tracked under P0-07).

- [ ] **P0-06 · Verify runner and host filesystem trust boundaries** — Implemented but unverified / Unverified
  - **Remaining:** Test live-provider host CLI runs and Linux kernel `EXDEV` per-folder bind-mount boundary under `openActionDirectory` (`backend/file_actions_linux.go`). Never treat local CLI as equivalent sandbox without proof.
  - **Dependencies/blockers:** Live provider credentials for live CLI test; Linux mount capability (`mount --bind`) for `EXDEV` integration check.
  - **Acceptance:** Unauthorized paths/hosts inaccessible; original checkout unchanged in report-only mode; exact pinned base/model enforced; cancellation confirms process exit or reports uncertainty; secrets absent from logs/artifacts.
  - **December 9 evidence:** Ran 21 runner adapter/CLI/service tests and the existing Docker smoke on temporary pinned checkouts. It verified read-only reports, pre-launch fallback, cancellation, patch integrity and separate-checkout concurrency. Host CLI runtime and real provider acceptance remain open.
  - [x] **P0-06a · Harden and test `local-cli` and host filesystem boundaries in fixtures.** Sanitized `local-cli` child env in `runner/cli.mjs` (`sanitizedCliEnv`, stripping cross-provider API keys and host/DB/runner secrets while pinning `GIT_CONFIG_NOSYSTEM=1`/`GIT_CONFIG_GLOBAL=/dev/null`/`GIT_TERMINAL_PROMPT=0`), enforced `--setting-sources user --strict-mcp-config` on `claude`, blocked `.`/`..` segments in repo slugs and external symlinks (`assertNoEscapingSymlinks`) in `runner/host.mjs`, and pinned `CODING_RUNNER_MODE=docker` in `runner/sandbox-test.mjs`. Verified `runner/cli.test.mjs`, `runner/local-cli-boundary.test.mjs` (6 tests), `runner/sandbox-test.mjs`, and `TestFileTrustBoundaryHardlinksAndTraversal` (symlinks, traversal, dotfiles, and `Nlink != 1` hardlinks). [Runner CLI](runner/cli.mjs), [host runner](runner/host.mjs), [local-cli boundary tests](runner/local-cli-boundary.test.mjs), [file boundary fixture](backend/isolation_revocation_test.go).
  - **Refs:** [`runner/host.mjs`](runner/host.mjs), [`runner/cli.mjs`](runner/cli.mjs), [`runner/gateway.mjs`](runner/gateway.mjs), [`backend/file_actions_linux.go`](backend/file_actions_linux.go), [`compose.files-write.yaml`](compose.files-write.yaml)

- [ ] **P0-07 · Live integration release acceptance** — Blocked / Confirmed
  - **Remaining:** Verify fresh Google authorization, Gmail sync/draft and Calendar create/delete, GitHub sync/issue and reconnect, folder indexing/edit and revocation against named disposable destinations. Historical live examples are not release-wide acceptance.
  - **Dependencies/blockers:** Owner authorization and named test accounts/folders.
  - **Acceptance:** Fresh install completes each supported flow; provider read-back and sync reflect outcomes; expiry/reconnect and upstream/local disconnect behave as documented; matrix records unsupported operations separately.
  - **Release acceptance follow-up:** Installed readiness and runner registry heartbeat passed. GitHub and one file connection recorded a successful sync within two minutes of inspection. The Gmail connection and both connected Calendar records reported reauthorization required. One file record reported a missing folder mount or local account binding. No runs were queued or executing and no active job leases were observed. Live writes and reconnect acceptance need named disposable destinations.
  - **Refs:** [`backend/connections.go`](backend/connections.go), [`backend/files.go`](backend/files.go), [`docs/execution/PHASE_7A.md`](docs/execution/PHASE_7A.md)


- [ ] **P0-08 · Gate browser and desktop automation before enablement** — Not started / Proposed
  - **Remaining:** Define a shared computer-use threat model and enforced capability policy: scoped sites/apps, isolated browser profile, trusted host pairing, credential handling, read versus write, downloads/uploads, explicit review of exact consequential actions, external-content prompt injection, and emergency stop. Treat page text, screenshots, documents and agent outputs as untrusted; never permit them to grant authority. Existing approval tiers must not implicitly authorize new computer-use tools.
  - **Dependencies/blockers:** P0-02–06; applies before enabling P1-22 or P2-13 on real accounts, not a blocker for releasing the existing product without computer use.
  - **Acceptance:** Adversarial fixtures cannot escape scope, disclose secrets, bypass review, or execute hidden instructions; changed destination/payload invalidates approval; stop/revoke prevents further operations; audit and receipt redact sensitive content.
  - **Refs:** `docs/PRODUCT_VISION.md` §5/8/13, `backend/workflows.go`, `backend/models.go`, `runner/host.mjs` (existing contracts, not browser implementations).

## P1 — Core functionality and phase acceptance

- [x] **P1-01 · Make Home the complete task entry point** — Implemented & Verified (single/compound tool execution, live local Ollama evaluation, and verified status follow-ups)
  - **Remaining:** None for P1-01 scenario/model acceptance (kept existing six-iteration bound); ongoing real-world owner observation belongs to P1-06.
  - **Dependencies/blockers:** P0-02–04; existing tool registry.
  - **Acceptance:** Scenario suite reaches correct exact proposal or grounded answer from one prompt, with targeted clarification only when necessary; verified outcome and remaining work returned in chat; no fabricated execution.
  - **December 9 evidence:** Home defaults shortened searches to the project explicitly resolved in the turn. The planner fixture omits the project from its tool call and confirms that only the named project reaches the planner, then verifies the approved file and draft. Broader owner-task/unsupported-intent/model coverage remains open.
  - **P1-01 task-update & coding-capability evidence (2026-12-14):** Wired `task.update` (with constrained status enum and `work`-lookup UUID guard) into Home `run` (`homeChoice`, `homeSchema`, `homeUse`) and added `codingAccess` (`enabled`, `available`, `repositories`, `providers`) to `homeCapabilities` (stripped from hosted Home mode). Verified `go vet ./...` and all 12 active `TestHome*` race tests (`ok continuum 25.580s`, 1 opt-in `TestHomeWithLocalOllama` skipped) including `TestHomeCompletesTaskAndDiscoversCodingCapabilities` in disposable PostgreSQL 17 + pgvector. [Home planner](backend/home.go), [Home fixture](backend/home_test.go).
  - **P1-01 full tool-matrix & compound plan evidence (2026-12-14):** Verified `homeUse` context preservation (`prepared.Context = *lastContext` on standalone `run`) and expanded planner rules (`no mixing coding.run with non-coding steps`). `TestHomeExecutesFullToolMatrixAndCompoundPlans` verified multi-step `file.mkdir` + `file.move` (with pre-read), unsupported Slack capability explanation, 3-step compound `github.issue` + `email.draft` + `calendar.create` proposal/approval/verified execution, standalone `github.comment`, and `email.send` waiting in `approval`. Verified with `go vet ./...`, `CGO_ENABLED=1 go test -race -count=1 ./...` (`ok continuum 215.377s`), and `npm --prefix frontend run check` (exit 0). [Home planner](backend/home.go), [Home fixture](backend/home_test.go).
  - **P1-01 live local-Ollama & UI alignment evidence (2026-12-16):** Evaluated Home end-to-end against live local Ollama `qwen3:4b` across 4 real-world subtests in `TestHomeWithLocalOllama` (`compound_doc_and_free_calendar`, `grounded_search_answer`, `task_lifecycle_and_status_followup`, `unsupported_operation_refusal`) plus UI wording review (`frontend/app/assistant.tsx`). Fixed projectless/query task lookup in `findWork` ([Assistant context](backend/assistant_context.go)) and optional `project` schema + positive `work` -> `task.update` UUID wiring, grounded `answer` `sources` guidance, empty/search `show` error recovery, non-aborting single-suggestion/unresolved-project `search` fallback, client-timeout inheritance in `homeInfer`, and one-shot duplicate-read recovery inside the 6-turn loop ([Home planner](backend/home.go)), covered deterministically in CI by `TestHomeFindWorkWithoutProjectAndGuards` ([Home fixture](backend/home_test.go)). Verified `TestHomeWithLocalOllama` 3x consecutively under `-race` (`ok continuum 203.772s`), `npm --prefix frontend run check && npm --prefix frontend run build` (exit 0), `go vet ./...`, and full `CGO_ENABLED=1 go test -race -count=1 ./...` with live `HOME_TEST_OLLAMA` (`ok continuum 253.728s`).
  - **Refs:** [`backend/home.go`](backend/home.go), [`backend/assistant_route.go`](backend/assistant_route.go), [`backend/assistant_context.go`](backend/assistant_context.go), [`frontend/app/assistant.tsx`](frontend/app/assistant.tsx)

- [x] **P1-02 · Natural-language settings and capability discovery** — Confirmed (`settings.update` + inspection & boundary tests)
  - **Remaining:** None for safe settings inspection/update and escalation guards; future monitoring/inference self-configuration remains intentionally routed to `Settings` review (`open` target `settings`).
  - **Dependencies/blockers:** P0-03; decide allowable settings schema.
  - **Acceptance:** Prompt can inspect/change supported settings, read back persisted value and explain unavailable changes; no grant or policy escalation from untrusted text.
  - **December 14 verification evidence:** Expanded `homeTurn` `preferences` context with full user settings (`timezone`, `weekdayHours`, `quietHours`, `workRoots`, `inboxAddresses`, `syncMinutes`, `retentionDays`, `codingProvider`, `codingMinutes`, `approvalPolicy`, `cloudInference`, `cloudAllowed`) and read-only `proactive_monitor` status. Registered approval-gated `settings.update` (`settingsAction` in `backend/runs.go`, `applySettingsAction` in `backend/models.go`, `executeRun` in `backend/worker.go`) outside `localPolicyTools` so changes always require explicit owner approval even under `full` policy, and `DisallowUnknownFields()` rejects `approvalPolicy`/`inference`/`monitoring` escalation attempts. `TestHomeSettingsInspectionAndSafeUpdates` passed along with full `go vet ./... && CGO_ENABLED=1 go test -race -count=1 ./...` (`ok continuum 215.377s`) and `npm --prefix frontend run check` (`tsc --noEmit` exit 0). [Home planner](backend/home.go), [Run registry](backend/runs.go), [Models](backend/models.go), [Worker](backend/worker.go), [API labels](frontend/app/api.ts), [Home fixture](backend/home_test.go).
  - **Refs:** [`backend/home.go`](backend/home.go), [`backend/models.go`](backend/models.go), [`backend/runs.go`](backend/runs.go), [`backend/worker.go`](backend/worker.go), [`frontend/app/api.ts`](frontend/app/api.ts)

- [x] **P1-03 · Reliable Home conversation continuity** — Confirmed (`requestId` retry dedup, revoked-citation invalidation, thread isolation & bounded history)
  - **Remaining:** None for scoped Home thread continuity, retry deduplication, revoked-source invalidation, replacement approvals, and bounded history.
  - **Dependencies/blockers:** P0-05.
  - **Acceptance:** Multi-turn workflow preserves intent and exact requested time; stale review cannot execute; cleared conversations stay cleared; no cross-project bleed or duplicate turn after retry.
  - **December 14 verification evidence:** Added `RequestID` idempotency (`acquireHomeRequest` in-process reservation + `findHomeTurnByRequest` before `openHomeCheckpoint`/`homeUse` + transactional dedup in `finishHomeTurn` without holding DB pool connections across inference in [Home planner](backend/home.go); `failedRequest` retained for `Retry` with matching `requestId` in [Assistant UI](frontend/app/assistant.tsx)) and revoked/deleted/excluded source invalidation in `homeModelHistory` (`homeCitationsActive`). Verified across `TestHomeTurnsPersistenceAndPolicy`, `TestHomeThreadIsolationAndLegacySelection`, `TestHomeContinuityRetryProjectSwitchAndRevokedSource`, and `TestHomeConcurrentRetryExecutesSideEffectsOnce` (concurrent retry executes model + workflow creation once and returns identical `turnId`/`workflow`, retry dedup + 409 conflict on mismatched prompt, project switch isolation from Atlas to Beta, withholding cached answer after source deletion, replacement approval invalidating replaced workflow, and <=8 exchange model-history bound), plus full `go vet ./... && CGO_ENABLED=1 go test -race -count=1 ./...` (`ok continuum 234.098s`), `npm --prefix frontend run check` (`tsc --noEmit`), and [Home Retry E2E](frontend/tests/design-workspaces.spec.ts). [Home planner](backend/home.go), [Home fixture](backend/home_test.go).
  - **Refs:** [`backend/home.go`](backend/home.go), [`backend/assistant_threads.go`](backend/assistant_threads.go), [`backend/project_review.go`](backend/project_review.go), [`frontend/app/assistant.tsx`](frontend/app/assistant.tsx)

- [x] **P1-04 · Close task and memory loop after actions** — Implemented & Verified
  - **Remaining:** None.
  - **Dependencies/blockers:** P0-04; P1-01.
  - **Acceptance:** Verified action appears in Home, Activity and scoped memory; failed/partial action preserves open tasks; corrected receipt or source revision invalidates derived assertions.
  - **December 14 verification evidence:** Updated `finalizeRun` ([Worker](backend/worker.go)) so standalone verified runs keep solo `calendar.create` work sessions (`kind<>'scheduling'`), `file.*`, `email.draft`, and `github.issue` as `in_progress` (rather than `completed`), `email.send`/`github.comment`/attendee-bearing events as `waiting`, `calendar.delete` as `awaiting_review`, and ignore `settings.update` for task transitions while `kind='scheduling'` solo sessions still mark `completed`. Extended `case "status"` in [Home planner](backend/home.go) to query standalone `run` receipts alongside `workflow` receipts. Reconciled verified provider receipts in [Runs](backend/runs.go), [Gmail](backend/gmail_sent.go), [Providers](backend/providers.go), and [Worker](backend/worker.go) directly through `ingestSyncedSource` within the verification transaction using shared Calendar/GitHub/Gmail normalizers (`remote_id`, `updated_at`, `Meta.People`, connection `exclude` rules, and retention cutoff) so real periodic connector sync creates zero duplicates, cancellations/revisions invalidate prior derived memories, and excluded receipts stay unindexed. Verified `TestHomeAndRunTaskLoopSemantics`, `TestVerifiedReceiptIngestsAndInvalidatesWithoutDuplicates` + `TestProactiveConflictWorkflowChecksRelatedAfterReceiptMutation` (`ok continuum 5.581s`), `go vet ./...`, and full `CGO_ENABLED=1 go test -race -count=1 ./...` (`ok continuum 227.731s`). [Runs](backend/runs.go), [Providers](backend/providers.go), [Gmail](backend/gmail_sent.go), [Worker](backend/worker.go), [Workflows](backend/workflows.go), [Home fixture](backend/home_test.go).
  - **Refs:** [`backend/workflow_execution.go`](backend/workflow_execution.go), [`backend/worker.go`](backend/worker.go), [`backend/home.go`](backend/home.go), [`backend/memory_context.go`](backend/memory_context.go), [`backend/api.go`](backend/api.go)

- [x] **P1-05 · Expand action coverage safely** — Implemented & Verified
  - **Remaining:** None.
  - **Dependencies/blockers:** P0-03/07; provider scopes.
  - **Acceptance:** Capability matrix shows read/prepare/execute/verify/reverse per tool; new operations have typed payload, explicit target, permissions, read-back and failure tests; unsupported operations clearly reported.
  - **December 14 verification evidence:** Audited all existing `toolRegistry` handlers (`file.*`, `calendar.*`, `email.*`, `github.*`, `coding.run`, `task.update`, `settings.update`), documented the 18-tool capability matrix (`read`/`prepare`/`execute`/`verify`/`reverse`, tier, scope, surface) and unsupported-tool behavior in [API documentation](docs/api.md), and implemented `calendar.update` (reschedule/update Calendar events with self-overlap-aware `freeBusy` check, duration preservation, `PATCH` execution, field read-back, and receipt sync updating `prior_schedule`/`schedule_changed_at`) and `github.issue.update` (update/close/reopen GitHub issues with PR rejection, omitted-field resolution, `PATCH` execution, field read-back, and receipt sync superseding old memories) across [Runs](backend/runs.go), [Workflows](backend/workflows.go), [Home planner](backend/home.go), [Models](backend/models.go), [Worker](backend/worker.go), and the frontend workflow/run forms ([API client](frontend/app/api.ts), [Personal actions](frontend/app/personal-actions.tsx), [Action review](frontend/app/action-review.tsx), [Workspace](frontend/app/workspace.tsx)). Verified `TestCalendarUpdateAndGitHubIssueUpdate`, `TestHomeSupportsCalendarUpdateAndIssueUpdateAndRejectsUnsupported` (`ok continuum 4.531s`), `go vet ./...`, full `CGO_ENABLED=1 go test -race -count=1 ./...` (`ok continuum 228.702s`), and `npm --prefix frontend run check && npm --prefix frontend run build` (`tsc --noEmit` + `next build` exit 0).
  - **Refs:** [`backend/home.go`](backend/home.go), [`backend/runs.go`](backend/runs.go), [`backend/workflows.go`](backend/workflows.go), [`docs/api.md`](docs/api.md)

- [ ] **P1-06 · Complete observation trial and label missed signals (6A)** — Blocked / Confirmed
  - **Remaining:** Keep fixed publication/order and configured caps; gather explicit useful/irrelevant labels and independent labels of missed requests, deadlines, commitments and blockers across authorized sources. Record denominator and resource costs; do not interpret ignored as negative.
  - **Dependencies/blockers:** Owner participation and healthy sync; P0-01.
  - **Acceptance:** Dated dataset, precision/recall, duplicate/noise and association measures by source, plus owner feedback and resource tails; owner accepts baseline or identifies next fixes.
  - **Refs:** [`backend/observation.go`](backend/observation.go), [`backend/proactive.go`](backend/proactive.go), [`docs/phase-6a-observation.md`](docs/phase-6a-observation.md)

- [ ] **P1-07 · Improve candidate detection and cross-source deduplication (6A–B)** — Partially implemented / Confirmed
  - **Remaining:** Use labeled misses to improve indirect phrasing, multi-item documents and recurring signals; canonicalize same-topic suggestions across source IDs, manual preparation and inbox while preserving evidence and resolved state. Compare contextual rank in shadow, never silently change trial order.
  - **Dependencies/blockers:** P1-06.
  - **Acceptance:** Regression set covers missed and duplicate examples; fixed candidate comparison reports recall, precision, noise and latency; stale/resolved/replayed items do not republish incorrectly.
  - **Refs:** [`backend/observation.go`](backend/observation.go), [`backend/observation_priority.go`](backend/observation_priority.go), [`backend/proactive_actions.go`](backend/proactive_actions.go), [`docs/execution/PHASE_6B.md`](docs/execution/PHASE_6B.md)

- [ ] **P1-08 · Validate automatic preparation and expand useful plans (6C)** — Partially implemented / Confirmed
  - **Remaining:** Existing drafts, document changes and weekday scheduling have fixture evidence. Run real opt-in Prepare→review→execute→verify. Add bounded meeting packets, task breakdowns and coding packages using existing workflow seals, evidence expiry and daily caps.
  - **Dependencies/blockers:** P0-07, P1-06; named destinations.
  - **Acceptance:** One live prepared workflow verified with exact approval; stale evidence expires/replaces review without external writes; each new plan type has evidence and bounded output tests.
  - **Refs:** [`backend/proactive_prepare.go`](backend/proactive_prepare.go), [`backend/proactive_actions.go`](backend/proactive_actions.go), [`docs/execution/PHASE_6C.md`](docs/execution/PHASE_6C.md)

- [ ] **P1-09 · Close feedback adaptation and personalized ranking (6D/8)** — Partially implemented / Confirmed
  - **Remaining:** Keep existing opt-in routine ranker, time-aware ratings, protected deadlines and reset controls. Evaluate held-out owner labels; define reversible effects of accepted/rejected/corrected/resolved items and project-specific goals/preferences. Distinguish facts from learned preferences.
  - **Dependencies/blockers:** P1-06/07.
  - **Acceptance:** Chronological baseline comparison shows owner-accepted improvement; correction/clear/revocation removes effect; opt-out restores baseline; no model-driven change to approval policy or trial order.
  - **Refs:** [`backend/observation_priority.go`](backend/observation_priority.go), [`backend/models.go`](backend/models.go), [`docs/execution/PHASE_8.md`](docs/execution/PHASE_8.md)

- [ ] **P1-10 · Broaden realistic memory retrieval evaluation** — Partially implemented / Confirmed
  - **Remaining:** Extend existing synthetic benchmark with owner-approved real questions, paraphrases, ambiguous projects, dates, conflicting decisions, multi-source reasoning and no-answer cases. Measure retrieval separately from answer selection and citation correctness.
  - **Dependencies/blockers:** Owner-approved corpus; P0-05.
  - **Acceptance:** Versioned labeled set and reproducible baseline; report recall@k, answer correctness, citation precision, abstention, leakage and latency; no unexplained regression against existing 70/70 fixture.
  - **Refs:** [`backend/memory_evaluation_test.go`](backend/memory_evaluation_test.go), [`scripts/memory_eval.py`](scripts/memory_eval.py), [`docs/execution/EVALUATION.md`](docs/execution/EVALUATION.md)

- [ ] **P1-11 · Improve project association and relationship semantics** — Partially implemented / Confirmed
  - **Remaining:** Measure ambiguous associations; use explicit project labels, existing source links, temporal evidence and owner overrides. Add typed relationship only when existing schema cannot express it. Never infer roles or dependencies from shared evidence alone.
  - **Dependencies/blockers:** P1-10.
  - **Acceptance:** Correct associations and abstentions on realistic ambiguous cases; graph edges trace to source; manual corrections persist across reindex and retrieval.
  - **Refs:** [`backend/import_projects.go`](backend/import_projects.go), [`backend/import_extract.go`](backend/import_extract.go), [`backend/memory.go`](backend/memory.go), [`docs/execution/PHASE_7B.md`](docs/execution/PHASE_7B.md)

- [ ] **P1-12 · Propagate decision resolution and corrections everywhere** — Partially implemented / Confirmed
  - **Remaining:** Existing reversible adjudication in migration 022 is not a missing feature. Validate confirmed/superseded/conflicting state in Home, shared context, exports, cached answers, recommendations and future extraction; refresh currently displayed results when corrected.
  - **Dependencies/blockers:** P0-05, P1-10.
  - **Acceptance:** Owner can confirm and undo; history remains; new answers/plans reflect selected decision; stale approvals fail; corrected/deleted evidence does not resurface as current fact.
  - **Refs:** [`backend/decision_resolution.go`](backend/decision_resolution.go), [`backend/memory_evidence.go`](backend/memory_evidence.go), [`backend/project_review.go`](backend/project_review.go), [`backend/project_export.go`](backend/project_export.go)

- [ ] **P1-13 · First-class shared agent memory workflow** — Partially implemented / Live Codex verified; Claude & Cursor live CLI open
  - **Remaining:** Authenticate and test live Claude Code session (`loggedIn: false`) and verify current Cursor/Grok CLI integration against a live instance.
  - **Dependencies/blockers:** Unauthenticated Claude CLI (`loggedIn: false`), Cursor/Grok CLI auth; P0-05/06.
  - **Acceptance:** Independent agents recall unique marker without prompt injection of marker; grants expire/revoke; project boundaries hold; handoff replay idempotent; agent reports not silently promoted to facts.
  - **December 9 evidence:** Current code transferred a unique marker between independent MCP writer and reader processes after an API restart, using disposable PostgreSQL and a scoped grant. Current evidence is transport and persistence with synthetic data. The December 2 authenticated Codex run is historical.
  - **December 14 MCP, review attribution & live Codex acceptance:** Added `project_identifier` to `/api/agent-memory` responses (`backend/agent_memory.go`), enabled project-scoped MCP resolution by identifier/slug plus pre/post-session instructions and MCP tool `annotations` (`readOnlyHint`, `destructiveHint`, `idempotentHint`) in `scripts/continuum_mcp.py`, and distinguished `(verified)`/`(approved)` vs `(reported)`/`(proposed)` agent entries in `reviewEntries` (`backend/project_review.go`). Verified all 11 Python MCP/launcher tests (`1.556s OK`), full `go vet ./... && CGO_ENABLED=1 go test -race -count=1 ./...` (`ok continuum 236.153s`), and **live authenticated two-session `codex exec` cross-session MCP acceptance** on `main` (`593553f`) against disposable Continuum API (`18187`) + PostgreSQL 17 (`codex-cli 0.174.0`, model `gpt-6.3-astra`, `--approve-for-me`): Session 1 (`90,827` input / `252` output tokens) read `org/atlas` context and created `agent_handoff` `0bc0b5ae-8358-40e5-bb1f-b7f5ff332cdf` (`CODEX-LIVE-ATLAS-9472`, `agent_reported`); Session 2 (`67,029` input / `174` output tokens, no marker in prompt) recalled the exact marker, `agent_reported` state, artifacts (`scripts/continuum_mcp.py`, `backend/agent_memory.go`), and remaining work; owner confirmed via `POST /api/agent-contributions/{id}/verify`; revoking grant returned HTTP `401`. Live Claude CLI remains blocked by `"loggedIn": false`. [Agent memory](backend/agent_memory.go), [Project review](backend/project_review.go), [MCP server](scripts/continuum_mcp.py).
  - **Refs:** [`backend/agent_memory.go`](backend/agent_memory.go), [`backend/project_review.go`](backend/project_review.go), [`scripts/continuum_mcp.py`](scripts/continuum_mcp.py), [`scripts/agent_launcher.py`](scripts/agent_launcher.py), [`docs/execution/AGENT_MEMORY.md`](docs/execution/AGENT_MEMORY.md)

- [ ] **P1-14 · Complete fresh onboarding and connection recovery (7A)** — Partially implemented / Confirmed
  - **Remaining:** Use one Settings Connections experience; test one-click Google scopes, GitHub selection/revocation, host folder selection, initial indexing progress, retry and reauthorization. Reduce operator/terminal steps where platform permits; distinguish read/write grants from action approval.
  - **Dependencies/blockers:** P0-07; OAuth app credentials and host permissions.
  - **Acceptance:** New install reaches searchable context without unexplained terminal steps; user sees progress, actionable error and recover/revoke path for each source; no access outside chosen folders/repos.
  - **Refs:** [`backend/connections.go`](backend/connections.go), [`backend/files.go`](backend/files.go), [`frontend/app/workspace.tsx`](frontend/app/workspace.tsx), [`docs/execution/PHASE_7A.md`](docs/execution/PHASE_7A.md)

- [ ] **P1-15 · Validate actual ChatGPT and Claude archive variants** — Blocked / Confirmed
  - **Remaining:** Test minimal representative official exports, malformed/large archives, duplicates, missing timestamps and changed formats; preserve roles, source dates, citations, project mapping and idempotency. Do not upload personal archive to hosted model without consent.
  - **Dependencies/blockers:** Owner-selected local exports.
  - **Acceptance:** Source counts and sampled citations match archive; repeat import no duplicates; cancel/retry works; malformed entries isolated; private content remains local by default.
  - **Refs:** [`backend/import_format.go`](backend/import_format.go), [`backend/import_worker.go`](backend/import_worker.go), [`docs/imports.md`](docs/imports.md)

- [ ] **P1-16 · Make project Memory genuinely useful (7B)** — Partially implemented / Confirmed
  - **Remaining:** Existing multi-hop graph, zoom/pan, 12-edge paging, timeline, evidence and export remain. Validate owner-scale projects and complete objective/status/blocker/commitment views; improve temporal and observed/inferred cues only where missing, direct evidence navigation and filtering.
  - **Dependencies/blockers:** P1-10/11; realistic corpus.
  - **Acceptance:** Owner finds decision, blocker, next task and original evidence without knowing filename; old open commitments remain visible; large project usable on mobile and desktop; no unsupported graph claims.
  - **Refs:** [`frontend/app/memory.tsx`](frontend/app/memory.tsx), [`backend/memory.go`](backend/memory.go), [`backend/project_review.go`](backend/project_review.go), [`docs/execution/PHASE_7B.md`](docs/execution/PHASE_7B.md)

- [ ] **P1-17 · Unify Home, Threads, Memory, Agents and Settings (7C)** — Partially implemented / Confirmed
  - **December 13 redesign:** Home presents approvals, running work and proactive findings above the composer. Threads retains the saved conversation, receipts and cited context. Agents replaces Activity and links directly to Commitments and Coding sessions. The project rail and command menu reach the existing Memory and Settings destinations. Home and Agents open the same exact-payload review dialog; requests that generated a proposal keep the review in the originating turn.
  - **Expanded redesign:** Memory has a dated timeline, a decision conflict queue, and project-scoped agent contribution review. Projects have Overview, Work and agents, Memory, and Files and repos. Agents has Runs, Automations, History, and dedicated checkpoint and recovery pages. Prepare has an evidence inspector. Settings separates Sources, Local files, AI and models, Assistance, and setup.
  - **Remaining:** Owner walkthrough and large-corpus review, meeting-specific Prepare briefs, independently retained threads, live integration acceptance, device pairing, and arbitrary automation editing. Per-memory sharing controls and project milestone and repository summaries also need product and backend work.
  - **Dependencies/blockers:** P1-01/08/14/16, P0-07 and project-scoped APIs for future interaction beyond the existing timeline and grants.
  - **Acceptance:** A question, evidence review, proposed action and verified receipt form one journey. A new owner can connect, index and ask. Keyboard and mobile navigation reach the same capabilities.
  - **Refs:** [Design and capability map](docs/claude-design-redesign.md), [`frontend/app/assistant.tsx`](frontend/app/assistant.tsx), [`frontend/app/workspace.tsx`](frontend/app/workspace.tsx), [`frontend/app/memory.tsx`](frontend/app/memory.tsx)

- [ ] **P1-18 · Validate local Home intelligence and optional cloud routing** — Partially implemented / Confirmed
  - **Remaining:** Benchmark existing local Ollama planner and memory answer path on actual owner tasks; choose models by capability and hardware, enforce structured output, bounded retries and context limits. Cloud remains opt-in and not required for core supported tasks; define explicit fallback behavior, never silently send local context.
  - **Dependencies/blockers:** P0-02; local hardware/model availability.
  - **Acceptance:** Local-only benchmark covers tools, ambiguity, unsupported intents and multi-turn tasks; local model unavailable gives useful fallback/error; cloud comparison records quality, latency, tokens and consent.
  - **Refs:** [`backend/home.go`](backend/home.go), [`backend/models.go`](backend/models.go), [`backend/memory_answer.go`](backend/memory_answer.go), [`docs/execution/EVALUATION.md`](docs/execution/EVALUATION.md)

- [ ] **P1-19 · Live coding provider acceptance and routing calibration (9)** — Blocked / Confirmed
  - **Remaining:** Authenticate permitted Codex and Claude Code runner paths and native verified Linux Grok/Antigravity where provisioned. Compare matched tasks on same commit; distinguish operational report success from independently assessed quality, subscription quota and API billing. Keep explicit override and approved pre-launch fallback.
  - **Dependencies/blockers:** P0-06; authorized credentials and disposable repos.
  - **Acceptance:** Each supported provider returns valid pinned report; measured quality/cost/tokens/latency and known/unknown quota; routing reason visible; post-launch failure never silently starts another provider.
  - **Refs:** [`backend/coding_routing.go`](backend/coding_routing.go), [`runner/agent.ts`](runner/agent.ts), [`runner/grok.mjs`](runner/grok.mjs), [`runner/antigravity.mjs`](runner/antigravity.mjs), [`docs/execution/PHASE_9.md`](docs/execution/PHASE_9.md)

- [ ] **P1-20 · Delegate multi-step coding work from Home** — Partially implemented / Confirmed
  - **Remaining:** Existing Activity sequence supports 2–6 independent pinned steps, one review and shared deadline. Integrate natural-language objective into same workflow; make dependencies explicit; expand project-relevant handoffs beyond keyword-only summaries where measured useful. No generated artifact implicitly passed to next run.
  - **Dependencies/blockers:** P1-01/13/19; existing coding seals.
  - **Acceptance:** Home prepares ordered reviewed sequence with pinned base/model and bounded context; matching report advances next step; failure/cancellation halts safely; reports ready distinct from code integrated.
  - **Refs:** [`backend/home.go`](backend/home.go), [`backend/coding.go`](backend/coding.go), [`backend/workflows.go`](backend/workflows.go), [`frontend/app/personal-actions.tsx`](frontend/app/personal-actions.tsx)

- [ ] **P1-21 · Verified coding artifact handoff and patch integration** — Not started / Confirmed
  - **Remaining:** Define artifact manifest with digest, source run/base, size and validation; allow reviewed downstream consumption. Independently verify tests/diff, review changes and apply only to approved target checkout with conflict checks; write verified outcome into Memory. Existing receipt patch downloads remain.
  - **Dependencies/blockers:** P0-06, P1-20.
  - **Acceptance:** Tampered/oversized artifacts refused or explicitly omitted; downstream sealed input matches approved digest; base drift/conflict blocks apply; original repo unchanged until explicit integration; verified receipt links tests and memory.
  - **Refs:** [`backend/coding.go`](backend/coding.go), [`backend/workflow_execution.go`](backend/workflow_execution.go), [`runner/host.mjs`](runner/host.mjs), [`docs/execution/PHASE_9.md`](docs/execution/PHASE_9.md)


- [ ] **P1-22 · Browser automation as a first-class Home tool** — Not started / Confirmed (vision gap)
  - **Remaining:** Add bounded browser sessions with structured DOM/accessibility actions (navigate, search, inspect, extract, fill, preview, approved submit), scoped to authorized sites. Start with isolated local browser/Playwright-style adapter; keep visual fallback optional. Register capabilities in Home and reuse durable workflows, approvals, budgets and receipts; prefer direct API when available. Support user takeover for login/MFA/CAPTCHA without bypassing access controls.
  - **Dependencies/blockers:** P0-08, P1-01/05/18; browser runtime and authorized test sites.
  - **Acceptance:** One Home request reads a site, prepares a form and executes only an approved submission on a disposable destination; receipts verify actual resulting state; unavailable/ambiguous controls ask or abstain; no unauthorized navigation or silent duplicate submission.
  - **Refs:** `docs/PRODUCT_VISION.md` §13 (broader computer capabilities), `backend/home.go`, `backend/workflow_execution.go`, `frontend/tests` (test infrastructure only).

- [ ] **P1-23 · Unified delegation and capability selection beyond coding** — Partially implemented / Proposed
  - **Remaining:** Extend existing Home planner/tool registry with explicit capability descriptors, permission requirements, input/output schemas, cost, availability and verification methods for API, browser, desktop and specialized agents. Pass minimal evidence and validated results between steps; use deterministic routes first, then bounded agent planning; no second orchestrator.
  - **Dependencies/blockers:** P1-01/05/20/22; P0-08 for computer-use tools.
  - **Acceptance:** Mixed API/browser/coding workflow from one prompt uses appropriate tools, pauses only at meaningful approval/ambiguity boundaries, carries verified outputs, and reports partial failure without fabricated success.
  - **Refs:** `backend/home.go`, `backend/workflows.go`, `backend/workflow_execution.go`, `backend/coding.go`.

- [ ] **P1-24 · Owner-defined recurring tasks and conditional automations** — Not started / Proposed
  - **Remaining:** Extend durable worker/monitoring to user-created one-time reminders, recurring schedules and event/condition-triggered workflows from Home; support timezone/DST, missed-run policy, dedupe, expiry, pause/edit/delete and delivery via existing briefing/activity. Separate private preparation from approved side effects; narrowly scoped unattended execution belongs to P3-01.
  - **Dependencies/blockers:** P0-03/04, P1-06/08; reuse existing jobs and monitoring rather than a separate scheduler.
  - **Acceptance:** User can create/edit/pause a recurring check in chat, backend runs while UI closed, retries do not duplicate delivery, missed runs follow documented policy, and revoked permissions stop future effects.
  - **Refs:** `backend/worker.go`, `backend/proactive.go`, `backend/home.go`, `docs/PRODUCT_VISION.md` §5.

- [ ] **P1-25 · Personal knowledge capture and conversation-to-memory** — Partially implemented / Proposed
  - **Remaining:** Verify whether persisted Home turns, authored notes and explicit remember/forget requests enter the existing evidence pipeline; add missing capture, selective promotion, review and correction controls. Avoid treating assistant text as confirmed fact; distinguish user statements, inferred preferences and verified outcomes. Reuse file/note and memory source identities.
  - **Dependencies/blockers:** P0-05, P1-03/12/16.
  - **Acceptance:** Explicitly remembered fact or note survives restart, is searchable and cited with origin; user can correct/remove it; conversation clearing and retention semantics are explicit; unsupported assistant claims do not become truth.
  - **Refs:** `backend/home.go`, `backend/memory.go`, `backend/import_extract.go`, `backend/retention.go`, `docs/PRODUCT_VISION.md` §3.

## P2 — Technical refinements and operational quality

- [ ] **P2-01 · Parallel coding dependency graph and overlap protection** — Not started / Confirmed
  - **Remaining:** Extend linear workflow only after artifact contract. Model bounded DAG, ready-step scheduling, failure propagation, checkout/branch isolation and merge conflicts. Existing independent two-checkout concurrency and duplicate-objective guard are retained.
  - **Dependencies/blockers:** P1-20/21.
  - **Acceptance:** Cycle rejected; independent nodes run concurrently within limits; dependency failure blocks descendants; cancellation stops active children; no overlapping patch integration.
  - **Refs:** [`backend/coding.go`](backend/coding.go), [`backend/workflow_execution.go`](backend/workflow_execution.go), [`runner/host.mjs`](runner/host.mjs)

- [ ] **P2-02 · Provider session resume and cancellation diagnostics** — Partially implemented / Confirmed
  - **Remaining:** Persist provider session identity where supported; resume only with valid scoped authorization, pinned context and fresh approval if changed. Surface structured lifecycle events, confirmed cancellation and crash cleanup. Reuse receipt-only reconciliation.
  - **Dependencies/blockers:** P1-19; provider-specific capabilities.
  - **Acceptance:** Resume avoids unnecessary replay without cross-session leakage; cancellation and crash tests cover running/uncertain states; UI distinguishes requested vs confirmed stop.
  - **Refs:** [`runner/agent.ts`](runner/agent.ts), [`runner/cli.mjs`](runner/cli.mjs), [`backend/coding.go`](backend/coding.go), [`backend/activity.go`](backend/activity.go)

- [ ] **P2-03 · Unified inference and coding resource budgets** — Partially implemented / Confirmed
  - **Remaining:** Build on existing cloud per-call reservation, runner limits and usage receipts. Add per-owner time/token/cost windows, concurrency reservation, context accounting and actual quota signals only when verifiable. Keep unknown distinct from zero; avoid redundant calls, use cache-aware accounting.
  - **Dependencies/blockers:** P1-18/19.
  - **Acceptance:** Concurrent requests cannot exceed configured budget; usage reconciles once; cache tokens not double-counted; unknown quota cannot masquerade as availability; benchmark call count and cost.
  - **Refs:** [`backend/models.go`](backend/models.go), [`backend/coding_routing.go`](backend/coding_routing.go), [`runner/gateway.mjs`](runner/gateway.mjs)

- [ ] **P2-04 · Retrieval and ingestion performance at owner scale** — Partially implemented / Proposed
  - **Remaining:** Profile PostgreSQL query plans, pgvector recall/latency, pagination, changed-file hashing, import queues and embedding rebuilds using realistic datasets. Add indexes/caches only from measurements; invalidate by owner/source revision.
  - **Dependencies/blockers:** P1-10; representative data.
  - **Acceptance:** Publish p50/p95, memory/CPU and DB growth at representative sizes; unchanged scans avoid unnecessary embeddings; no stale retrieval or isolation regression.
  - **Refs:** [`backend/files.go`](backend/files.go), [`backend/memory.go`](backend/memory.go), [`backend/models.go`](backend/models.go), [`backend/import_worker.go`](backend/import_worker.go)

- [ ] **P2-05 · Background sync and monitoring operational efficiency** — Partially implemented / Confirmed
  - **Remaining:** Measure sustained worker/DB CPU, memory, queue lag, network and provider request tails; validate backoff, jitter, pagination, conditional GET and fair scheduling. Add bounded background inference only with separate owner budget and demonstrated benefit.
  - **Dependencies/blockers:** P0-07, P1-06.
  - **Acceptance:** 24h+ representative run reports resource usage and lag; retry storms absent; caps enforced; disconnected providers recover without duplicate jobs or runaway costs.
  - **Refs:** [`backend/worker.go`](backend/worker.go), [`backend/connections.go`](backend/connections.go), [`backend/proactive.go`](backend/proactive.go), [`backend/diagnostics.go`](backend/diagnostics.go)

- [ ] **P2-06 · Improve source/vault indexing and sync fidelity** — Partially implemented / Proposed
  - **Remaining:** Validate host folder watcher/polling, renames/deletions, per-folder mounts, links/backlinks, ambiguous filenames, attachments, PDF citations and large files. Preserve original Markdown and incremental metadata updates; no global backfill by default.
  - **Dependencies/blockers:** P0-06, P1-14.
  - **Acceptance:** Only approved paths indexed; changed/removed files reconcile; ambiguous links unresolved rather than guessed; unchanged files not reprocessed unnecessarily.
  - **Refs:** [`backend/files.go`](backend/files.go), [`backend/file_notes.go`](backend/file_notes.go), [`backend/file_note_links.go`](backend/file_note_links.go)

- [ ] **P2-07 · Portable memory and workspace restoration contract** — Not started / Confirmed
  - **Remaining:** Existing JSON/Markdown reference export excludes raw bodies, credentials, approvals and execution history. Define versioned import/restore, ID mapping, conflicts, provenance integrity and dry-run preview; separate full backup from portable memory.
  - **Dependencies/blockers:** P1-12/16; owner decision on scope.
  - **Acceptance:** Round-trip supported records preserves links and provenance; duplicates/conflicts previewed; no credentials or executable approvals restored; unsupported fields clearly documented.
  - **Refs:** [`backend/project_export.go`](backend/project_export.go), [`docs/execution/PHASE_7B.md`](docs/execution/PHASE_7B.md)

- [ ] **P2-08 · Testing matrix and CI stabilization** — Partially implemented / Confirmed
  - **Remaining:** Extend existing Go race/vet, TypeScript, browser, runner and Python tests to new Home policy, agenda-first, deletion and host CLI paths. Review split E2E batches, fixture reuse/login-cap issues; clearly separate real provider, fixture and model evaluation evidence.
  - **Dependencies/blockers:** P0-01; fixtures.
  - **Acceptance:** Clean and upgraded DB CI green; deterministic isolated browser runs; release report links test outputs and marks skipped/live-only cases; known failure cannot be hidden by rerun.
  - **December 9 evidence:** Added standalone read-back and approval provenance to the plain-language browser spec, included it in the second CI batch, and fixed ambiguous folder-dialog selectors in `56be34d`. All 20 Chromium scenarios passed across disposable runs. Hosted CI for these changes is pending.
  - **Refs:** [`.github/workflows/ci.yml`](.github/workflows/ci.yml), [`frontend/tests`](frontend/tests), `backend/*_test.go`, `runner/*test.mjs`

- [ ] **P2-09 · Operational diagnostics and backup hygiene** — Partially implemented / Proposed
  - **Remaining:** Expose concise health for migrations, sync age, queues, runner registry, model readiness, storage and last verified backup. Provide safe diagnostic bundle without tokens/content; document upgrade/recovery and rotation.
  - **Dependencies/blockers:** P0-01/05.
  - **Acceptance:** Operator can identify blocked subsystem from UI/logs; restore drill preserves data; secrets redacted; health distinguishes warnings from errors.
  - **Refs:** [`backend/diagnostics.go`](backend/diagnostics.go), [`backend/dependencies.go`](backend/dependencies.go), [`compose.yaml`](compose.yaml), [`README.md`](README.md)

- [ ] **P2-10 · Dependency and supply-chain maintenance** — Partially implemented / Confirmed
  - **Remaining:** Review reported cross-spawn 7.0.6 advisory and actual installed lockfiles/platform exposure; upgrade compatible patched versions, audit Go/npm/Python/container dependencies and pin verified CLI binaries. Do not claim exploitable Linux vulnerability without evidence.
  - **Dependencies/blockers:** Runner compatibility tests.
  - **Acceptance:** Current advisories triaged by reachable surface; patched dependencies or documented mitigation; lockfile/build reproducible; sandbox tests pass.
  - **Refs:** [`runner/package-lock.json`](runner/package-lock.json), [`backend/go.mod`](backend/go.mod), [`frontend/package-lock.json`](frontend/package-lock.json), [`docs/execution/PHASE_9.md`](docs/execution/PHASE_9.md)

- [ ] **P2-11 · Reconcile documentation and API contracts** — Partially implemented / Confirmed
  - **Remaining:** Historical STATUS/ROADMAP retain outdated worktree and schema references. Keep historical reports labeled; update README, OpenAPI, tool capability matrix and current release status to actual Home, policy, Calendar deletion, coding providers and migrations.
  - **Dependencies/blockers:** P0-01, P1-05.
  - **Acceptance:** Docs match tested HEAD and installed revision separately; every exposed tool has accurate permission and verification contract; backlog links acceptance artifacts.
  - **December 9 evidence:** Updated Memory disclosure, standalone reconciliation, persistent MCP launcher defaults, Cursor grant support and Home retention documentation for this slice. Historical installation reports are still tagged by their dated evidence.
  - **Refs:** [`docs/execution/STATUS.md`](docs/execution/STATUS.md), [`docs/execution/ROADMAP.md`](docs/execution/ROADMAP.md), [`docs/openapi.yaml`](docs/openapi.yaml), [`README.md`](README.md)

- [ ] **P2-12 · Local model and embedding lifecycle** — Partially implemented / Proposed
  - **Remaining:** Test model discovery, unavailable models, embedding model changes and reindex progress; preserve versioned identity and avoid mixing incompatible dimensions; support predictable model selection without cloud proxy. Measure hardware memory and throughput.
  - **Dependencies/blockers:** P1-18.
  - **Acceptance:** Switch/rebuild recovers safely; retrieval remains usable or explicitly degraded; no silent remote inference; benchmark memory/latency documented.
  - **Refs:** [`backend/models.go`](backend/models.go), [`backend/memory_context.go`](backend/memory_context.go), [`frontend/app/workspace.tsx`](frontend/app/workspace.tsx)


- [ ] **P2-13 · General desktop computer use** — Not started / Confirmed (vision gap)
  - **Remaining:** Introduce opt-in host-side adapter for native apps using accessibility APIs first and screenshots/vision plus keyboard/mouse when necessary. Start with one supported OS and disposable workspace; scope windows/apps, mask sensitive content, prevent focus drift, avoid elevated system controls and enforce stop/takeover. Keep screenshots local unless exact cloud disclosure is approved.
  - **Dependencies/blockers:** P0-08, P1-22/23, host OS accessibility/screen permissions and local model capability.
  - **Acceptance:** Complete a bounded native-app task with verified result and scoped permission; wrong window, lock screen, revoked grant or unexpected modal stops safely; owner can interrupt immediately; no secret screenshots in durable logs.
  - **Refs:** `docs/PRODUCT_VISION.md` §13, `backend/workflow_execution.go`, `runner/host.mjs` (reuse boundaries where applicable).

- [ ] **P2-14 · Persistent browser sessions and computer-use recovery** — Not started / Proposed
  - **Remaining:** Manage dedicated encrypted/protected session profiles, expiry, logout/revocation and user-assisted authentication; never export raw cookies or credentials to the planner. Add bounded checkpoints, semantic page-state checks, navigation and dialog recovery, artifact quarantine, lost-response reconciliation, and safe handoff to user.
  - **Dependencies/blockers:** P0-08, P1-22; P2-13 for desktop-specific recovery.
  - **Acceptance:** Authorized session survives restart without exposing credentials; expired session prompts reauth; crash after submission verifies original action without re-submitting; changed page or destination forces new review; session revoke clears access.
  - **Refs:** `backend/connections.go`, `backend/workflow_execution.go`, `backend/runs.go` (existing recovery patterns).

- [ ] **P2-15 · Personal agent outcome metrics and regression suite** — Partially implemented / Proposed
  - **Remaining:** Complement retrieval and provider metrics with end-to-end success, intervention count, approval count, time saved, repeated work avoided, preparation acceptance, false-positive suggestions and failures; evaluate browser/desktop on representative tasks once available. Keep telemetry local and content-minimal by default.
  - **Dependencies/blockers:** P1-01/06/10/18, P2-08; owner-rated tasks.
  - **Acceptance:** Versioned task suite and before/after comparison report independently verified outcomes, interventions and resources; synthetic vs live results clearly distinguished; no raw personal content in metrics.
  - **Refs:** `docs/PRODUCT_VISION.md` §14–15, `docs/execution/EVALUATION.md`, `backend/diagnostics.go`.

- [ ] **P2-16 · Notifications and low-interruption attention management** — Not started / Proposed
  - **Remaining:** Audit existing briefing/inbox delivery; add optional local notifications or digest for time-sensitive deadlines, completed/failed runs and pending approvals; configurable quiet hours, batching, urgency, snooze and deep links. Do not create a second inbox or transmit private excerpts by default.
  - **Dependencies/blockers:** P1-06/07/17/24; platform notification permissions.
  - **Acceptance:** Important events delivered once, quiet hours respected across timezone/DST, dismissals synchronized, notifications reveal minimal content and route to exact review; opt-out stops delivery.
  - **Refs:** `docs/PRODUCT_VISION.md` §5/10, `backend/proactive.go`, `backend/activity.go`, `frontend/app/assistant.tsx`.

- [ ] **P2-17 · Untrusted content and agent-output security across all tools** — Partially implemented / Proposed hardening
  - **Remaining:** Audit indirect prompt injection in Gmail, GitHub, imported chats, files, MCP responses and retrieved memories, including cross-agent contamination and malicious artifact links. Separate trusted instructions from evidence, constrain tool calls with server-side validation, enforce least privilege and test poisoned memory retrieval. P0-08 owns browser-specific release gating.
  - **Dependencies/blockers:** P0-05/06, P1-13/18; adversarial fixture corpus.
  - **Acceptance:** Injected instructions cannot broaden scope, trigger unintended writes or disclose unrelated sources; untrusted claims remain attributed; malicious artifact paths/URLs rejected; failures are auditable without storing secrets.
  - **Refs:** `docs/PRODUCT_VISION.md` §8/12, `backend/home.go`, `backend/agent_memory.go`, `scripts/continuum_mcp.py`.

## P3 — Longer-term expansion and architecture decisions

- [ ] **P3-01 · Broader autonomous personal work** — Not started / Proposed
  - **Remaining:** Define recurring goals, bounded delegated research/preparation and user-configurable autonomy beyond current monitoring and Prepare. Evaluate permission tiers, budgets, stopping conditions and review frequency before adding tools.
  - **Dependencies/blockers:** P0 gates, P1-06–09.
  - **Acceptance:** Pilot completes approved bounded tasks with auditable actions, stop controls and owner-rated usefulness; no blanket unattended authority.
  - **Refs:** [`docs/PRODUCT_VISION.md`](docs/PRODUCT_VISION.md), [`backend/proactive.go`](backend/proactive.go)

- [ ] **P3-02 · Additional knowledge and action integrations** — Not started / Proposed
  - **Remaining:** Prioritize sources by real owner need (e.g. additional calendars, messaging, task systems, repositories); reuse connector contract and scoped incremental sync rather than bespoke pipelines. Evaluate direct authorized access versus local imports.
  - **Dependencies/blockers:** P1-14, P2-05.
  - **Acceptance:** Each selected connector has scope, incremental sync, revocation, privacy, source provenance and action verification contract; onboarding remains simple.
  - **Refs:** [`backend/connections.go`](backend/connections.go), [`docs/architecture.md`](docs/architecture.md)

- [ ] **P3-03 · Richer knowledge exploration and personal learning** — Not started / Proposed
  - **Remaining:** Consider cross-project knowledge navigation, routines, relationship signals and long-term goal tracking after measured retrieval/feedback gains. Avoid decorative graph frameworks or opaque consolidation/decay.
  - **Dependencies/blockers:** P1-09–12/16.
  - **Acceptance:** Owner-rated tasks improve against baseline; inferred relationships clearly labeled and reversible; source facts retain provenance.
  - **Refs:** [`docs/PRODUCT_VISION.md`](docs/PRODUCT_VISION.md), [`backend/memory.go`](backend/memory.go)

- [ ] **P3-04 · Multi-device and remote local-first operation** — Not started / Proposed
  - **Remaining:** Decide remote access, trusted devices, encryption/key management, backup and sync conflict semantics before building. Preserve local control, minimize infrastructure and distinguish optional cloud inference from data hosting.
  - **Dependencies/blockers:** P0-05, P2-07/09.
  - **Acceptance:** Documented threat model and chosen architecture; pilot with device revocation, conflict recovery and no unintended data transfer.
  - **Refs:** [`docs/privacy.md`](docs/privacy.md), [`docs/architecture.md`](docs/architecture.md)

- [ ] **P3-05 · Advanced model/provider optimization** — Not started / Proposed
  - **Remaining:** Evaluate task-specific model routing, local hardware acceleration, smaller extraction models, cache-aware context compression and optional provider diversity only against measured quality/cost. No automatic provider swapping after a side effect.
  - **Dependencies/blockers:** P1-18/19, P2-03/12.
  - **Acceptance:** Controlled comparison beats fixed baseline at comparable correctness; explicit privacy and quota handling; manual override remains.
  - **Refs:** [`backend/models.go`](backend/models.go), [`backend/coding_routing.go`](backend/coding_routing.go), [`docs/execution/PHASE_9.md`](docs/execution/PHASE_9.md)

- [ ] **P3-06 · Trusted remote computer and browser workers** — Not started / Proposed
  - **Remaining:** Extend P3-04 device trust to remote execution, device availability and capability discovery, encrypted job/receipt transport, per-device permissions, session isolation, remote stop and offline recovery. Evaluate isolated remote browser versus owner-operated PC; no default cloud hosting of personal data.
  - **Dependencies/blockers:** P3-04, P0-08, P1-22, P2-13/14.
  - **Acceptance:** An approved task routes to an explicitly paired device; disconnect/revoke halts further access; receipts reconcile once; no implicit screen, filesystem or credential sharing across devices.
  - **Refs:** `docs/architecture.md`, `docs/privacy.md`, `runner/host.mjs`.

- [ ] **P3-07 · Extensible tools and external agents beyond bundled providers** — Not started / Proposed
  - **Remaining:** Evaluate user-configured MCP clients/tool servers and reusable workflow recipes, distinct from existing MCP server for shared memory. Require typed capability manifests, explicit install/revoke, per-tool scopes, version pinning, secret isolation and verification contracts; avoid arbitrary plugin execution inside backend.
  - **Dependencies/blockers:** P3-10 for protocol selection, P1-23, P2-17, P0-06/08 for relevant capabilities.
  - **Acceptance:** A scoped third-party tool can be discovered, invoked, verified and revoked from Home; malformed or overprivileged tools fail closed; existing tools need no rewrite.
  - **Refs:** `scripts/continuum_mcp.py`, `backend/home.go`, `docs/PRODUCT_VISION.md` §4/7/9.

- [ ] **P3-08 · Optional multimodal knowledge and voice interaction** — Not started / Proposed
  - **Remaining:** Evaluate local OCR/image understanding, audio transcription, voice input/output and screenshot-based capture against owner needs. Preserve source coordinates/timestamps, confidence, local-first processing and explicit recording/capture consent; do not enable ambient recording by default. Separate computer-use screenshots from durable memory capture.
  - **Dependencies/blockers:** P0-02/05, P1-10/18/25; supported local models and hardware.
  - **Acceptance:** Opt-in pilot produces searchable cited multimodal evidence or useful voice-driven task; source can be deleted; no silent recording or hosted disclosure; accuracy and resource costs measured.
  - **Refs:** `backend/files.go`, `backend/models.go`, `docs/PRODUCT_VISION.md` §3/11.

- [ ] **P3-09 · Agent Runtime & Harness Evaluation** — Not started / Proposed
  - **Priority and prerequisites.** Run this architecture evaluation before choosing or building a new planning runtime for P1-23, P1-24 or P3-01. Use the active Home and Codex deliverables as the baseline. Reuse P1-01/05/18 for Home and tool coverage, P1-10/11 for labeled retrieval and project resolution, and P2-15 for outcome measurement. P0-02–05 apply to the prototype's inference, approval, recovery and data boundaries. Keep existing phase acceptance and observation work on its current path.
  - **Repository baseline at `36e439c`.** Implemented with fixture evidence are deterministic Home routes and an up-to-six-iteration local Ollama tool loop, project-scoped retrieval, persisted turns, typed workflow preparation, exact review seals, durable ordered jobs, provider read-back and receipts. The December 9 ledger records a local-model file-and-Calendar plan with fixture execution and a separate historical live journey in the Home report. Partially implemented are Home-wide capability coverage, mixed-tool plans, settings by conversation and recovery across standalone actions. Observe and private Prepare reuse the worker and workflow engine. Live Prepare usefulness, representative owner-task quality and iterative hosted Home consent remain open. General-purpose dynamic branching, graph-level parallel dependencies, runtime-managed subagent delegation and restartable planning checkpoints have no current acceptance path. Inventory overlapping capability metadata in the Home catalog, tool registry, workflow allowlist and handlers. Identify reusable state, monitoring and recovery components, and test whether a candidate eliminates coordination work or creates a second ledger or policy surface. [Home planner](backend/home.go), [routing](backend/assistant_route.go), [workflows](backend/workflows.go), [worker](backend/worker.go), [Prepare](backend/proactive_prepare.go), [Home acceptance](docs/execution/HOME.md), [evaluation](docs/execution/EVALUATION.md).
  - **Candidates and compatibility.** Compare the current custom Go runtime with Google ADK for Go as the lead candidate, LangGraph, OpenAI Agents SDK, Deep Agents and Go-native alternatives such as Eino. Pin evaluated versions. Compare dynamic planning, conditional flows, parallel work, delegation, context selection and compaction, durable checkpoints, stop/resume and failure recovery. Test embedding in Go versus the operational cost of a separate process. Measure fit with PostgreSQL/pgvector, local Ollama, resource-constrained hardware, existing model routing and explicitly approved cloud inference. Record licensing, release maturity, dependency burden and any feature that requires a hosted control plane. [ADK Go](https://github.com/google/adk-go), [LangGraph](https://docs.langchain.com/oss/python/langgraph/durable-execution), [OpenAI Agents SDK](https://openai.github.io/openai-agents-python/), [Deep Agents](https://docs.langchain.com/oss/python/deepagents/overview), [Eino](https://github.com/cloudwego/eino).
  - **Stages and deliverables.** First publish a source-backed capability and duplication matrix and select a shortlist. Prototype the existing runtime and at least one candidate behind the same Home entry point on disposable data. Start with a project-scoped evidence question and an approved checklist update plus Calendar block using Personal Actions. Test a narrow contract for scoped retrieval, plan proposals, typed tool calls, progress, cancel/resume and receipt references. Swap the orchestration implementation against the same fixtures and show that model providers can change through Continuum's routing without changing tool or memory contracts. Then add a conditional dependency, bounded parallel reads or delegation, and interruption before approval and after a simulated write. Extend to Prepare only after the Home comparison passes. Home remains the primary conversational entry for memory, integrations, settings, workflows, browser automation and coding delegation as each becomes supported.
  - **Acceptance and decision record.** Run a versioned, labeled suite including ambiguous projects, conflicting evidence, unsupported requests, revised approvals, revocation and restart. Pair scenarios on the same snapshots, tools, approval policy, model and budgets where supported. Report any model or deployment differences. Publish verified completion and partial outcomes, planning and project-resolution accuracy, scoped precision/recall@k, citation grounding, user interventions, token and cache use, p50/p95 latency, peak memory/CPU, process and storage footprint, recovery and duplicate rates, and maintenance burden such as adapter size, service count and upgrade effort. Use P2-15, predeclare tolerances against the baseline and identify tested versions and environments. Require zero unauthorized actions, cross-scope disclosures, unapproved cloud transfers, duplicate side effects or false completion in the gate suite. Exercise the existing review and read-back contract through both implementations. Record the ownership and adopt/integrate/build/defer/reject decision using the criteria below.

- [ ] **P3-10 · External Agent Harness and Protocol Evaluation** — Not started / Proposed
  - **Priority and prerequisites.** Evaluate T3 Code and ACP first, side by side with the existing runner, before committing to custom external execution. Use P1-13 for scoped bidirectional memory, P1-19 for authenticated provider acceptance, P0-05/06 and P2-17 for trust boundaries, and P0-08 for any real browser or desktop use. This decision precedes architecture choices for P1-20–23, P2-01/02/13/14 and P3-06/07. P3-07 remains the implementation home for third-party registration and tool invocation. Continue existing runner and shared-memory acceptance independently.
  - **Repository baseline at `36e439c`.** Implemented with fixture evidence are the pinned runner and scratch worktrees, independent concurrent checkouts, ordered coding reports, cancellation tests and scoped MCP/HTTP memory with attributed contributions. Home has fixture coverage for a single coding step. The workflow API accepts ordered coding-only steps and rejects mixing coding with personal-action steps. Phase 9 and the December 9 ledger distinguish fixture runner behavior, historical authenticated Codex handoff, current independent MCP transport/persistence and pending authenticated provider journeys. Capability-based routing and manual override have fixture coverage. Live quota calibration, scoped context portability and reviewed artifact consumption are partial or unvalidated. Cursor launcher/memory access, host Codex/Claude CLIs and Grok/Antigravity adapters have different coverage. General third-party discovery, interoperable provider-session resume, durable remote workers and browser/desktop execution are missing or lack an acceptance path. The file connector already indexes authorized Obsidian Markdown with provenance and note links. [Coding](backend/coding.go), [routing](backend/coding_routing.go), [host runner](runner/host.mjs), [launcher](scripts/agent_launcher.py), [memory MCP](scripts/continuum_mcp.py), [Phase 7A](docs/execution/PHASE_7A.md), [Phase 9](docs/execution/PHASE_9.md).
  - **Candidates and capability matrix.** Compare [T3 Code](https://github.com/pingdotgg/t3code) and similar multi-provider interfaces such as [Zed's external agents](https://zed.dev/docs/ai/external-agents) for reusable components or integration surfaces. Assess [ACP](https://agentclientprotocol.com/protocol/v1/session-setup) for client–agent sessions, capability negotiation, progress, cancellation and resume, [MCP](https://modelcontextprotocol.io/) for external tool discovery and invocation alongside the existing memory server, and [A2A](https://a2a-protocol.org/latest/) for remote agent discovery and asynchronous task exchange. Check where native SDKs, CLIs or app interfaces are needed for Codex, Claude Code, Gemini CLI, Cursor, Google Antigravity and Grok. Record version and license, authentication and credential custody, subscription versus API billing, known versus unknown quotas, reported usage, capability differences, and execution restrictions per provider and environment. Keep unknown quota explicit and fallback within the approved pre-launch choices.
  - **Execution and context comparison.** Compare local, paired remote and explicitly authorized cloud environments for long-running jobs. Evaluate tmux or equivalent for process attachment, Tailscale/SSH or comparable secure transport, and worktree isolation plus sandbox policy for concurrent tasks. Verify the distinct guarantees of terminal persistence, provider session persistence and durable outcome tracking. Compare reusable browser and computer-use harnesses, including Playwright-based and host accessibility adapters, against P0-08 and P2-17. Test portable project instructions through Markdown, AGENTS.md, CLAUDE.md and existing Obsidian ingestion. Use authorized project context with stable evidence references, and validate provider instruction precedence and the trust boundary between instructions and imported context.
  - **Comparative prototypes.** Compare a pinned native runner baseline with T3 Code and a thin ACP path on the same disposable repositories and read-only or explicitly reviewed tasks. Record unsupported features against actual versions and test a substitute only where the needed capability exists. Use the same provider-independent request and lifecycle contract for capability descriptors, scoped context, approved snapshot/model, session identity, progress, cancellation, recovery, artifacts and receipts. Exercise registration and discovery of an agent and a scoped MCP tool, capability-based selection, manual override and routing with known/unknown/exhausted quota fixtures. Run two overlapping requests in isolated worktrees, disconnect and reattach during a long-running task, cancel active and queued work, and test interruption and reconnect where supported. Use the existing shared-memory surface to hand off a unique project marker across independent sessions and return decisions, artifact digests, execution receipts and verified outcomes with their provenance.
  - **Acceptance and decision record.** Require independent read-back of outputs, unchanged original checkout for report-only work, conflict blocking on overlapping integration, no duplicate run on reconnect, and confirmed stop or explicit uncertainty. Require zero unauthorized operations, secret disclosures, cross-project reads or automatic promotion of agent claims in the gate suite. Demonstrate bound grants, revocation and redacted audit trails. Record lifecycle coverage per provider, correctness, p95 progress and recovery latency, resource use for concurrent runs, tokens, available quota/billing evidence, and operational and adapter effort. Deliver a dated harness/protocol/provider matrix, repeatable prototype results, a responsibility map assigning capabilities to Continuum, established protocols, external runtimes or thin provider adapters, and the decision below. Gate real account use on the existing safety and authorization items.

**Ownership and decision criteria for P3-09 and P3-10.** Continuum owns authoritative personal and project memory, task-specific project-scoped retrieval, the knowledge graph and evidence-backed relationships, provenance and citations, conflict resolution and verification, shared memory across apps and agents, Home reasoning and personalization, agent/model routing, permissions, approvals, outcome verification and execution receipts, proactive preparation and user-controlled autonomy. Keep primary data and default inference local, with explicit consent for optional hosted processing. Framework history, generic vector memory and provider sessions can carry transient execution state. Authoritative records stay in Continuum's PostgreSQL/pgvector-backed memory and workflow contracts. Require exportable or disposable runtime state and a demonstrated fallback to the existing path.

| Decision | Required evidence |
|---|---|
| **Adopt** | A replaceable runtime passes all gates and meets predeclared correctness, resource and maintenance targets, with a material measured improvement over the existing path on representative tasks. |
| **Integrate** | A protocol, external runtime or component fills a measured gap through a thin adapter, with tested lifecycle support and enforceable Continuum policy and verification. |
| **Build** | Comparative prototypes show mature options cannot meet a required contract or impose greater verified cost/risk. Extend the smallest missing part of the existing system. |
| **Defer** | Representative evidence, provider access, owner demand or prerequisite safety coverage is insufficient. Record triggers for reconsideration and retain the working path. |
| **Reject** | The candidate fails privacy, authorization, isolation, recovery, portability, maintenance or local resource gates and the shortfall cannot be contained by an adapter. |

## Execution order and phase coverage

| Phase | Remaining closure IDs |
|---|---|
| 1 · foundation/privacy | P0-01–06, P2-09 |
| 2 · ingestion/imports | P1-14/15, P2-04/06 |
| 3 · retrieval/decisions | P1-10–12, P2-04/12 |
| 4 · Personal Actions | P0-03/04/07, P1-01/04/05 |
| 5 · proactive/shared memory | P1-06–09/13, P2-05 |
| 6 · Home and 6A–D | P1-01–03/06–09/18 |
| 7A–C · integrations/memory/UI | P1-14–17, P2-06/07 |
| 8 · personalization | P1-09, P3-03 |
| 9 · coding | P0-06, P1-13/19–21, P2-01–03 |
| Cross-cutting · computer use/delegation | P0-08, P1-22/23, P2-13/14/17, P3-06/07 |
| Cross-cutting · personal agent completeness | P1-24/25, P2-15/16, P3-08 |
| Cross-cutting · runtime and external execution decisions | P3-09 before new general runtime work, P3-10 before new external execution infrastructure |

**Architecture evaluation gate.** Schedule P3-09 and P3-10 after establishing the Home and shared-memory baselines. Their comparisons can proceed independently against common contracts. For mixed delegation, use P3-09 for planning and bounded composition and P3-10 for the external lifecycle and integration choice. Apply both decisions before extending P1-23 into mixed execution. Keep protocol extensibility in P3-07, computer-use security in P0-08/P2-17, and provider acceptance in P1-19. These gates apply to new architecture choices while existing implementation and phase acceptance continue.

**Roadmap sequence beyond the active cycle:** (1) verify installed state, CI and safety gates; (2) parallelize Home, connection/onboarding, memory evaluation and shared-agent acceptance against disposable environments; (3) collect real observation feedback while independent work proceeds; (4) close Prepare/personalization and live provider acceptance; (5) apply the architecture evaluation gate to new coding execution infrastructure, then integrate artifact-aware delegation and DAG/session refinements. No need to freeze all development while the trial runs; do not alter the trial baseline without approval. (6) after existing Home/action reliability is established, implement scoped browser automation with P0-08 gating real use; follow with computer-use recovery and desktop automation. Recurring tasks, knowledge capture, outcome metrics and notifications can advance independently after their dependencies. P3 requires explicit prioritization, not blanket implementation.

**Deferred decisions:** scope and semantics of memory restoration; safe settings/action automation policy; portable versus full backup format; reviewed coding artifact/patch contracts and parallel dependencies; provider session portability and quota reporting; hosted disclosure and model routing boundaries; device/remote synchronization; browser runtime/profile and desktop OS trust model; API-first tool selection; recurring schedule semantics; third-party tool sandbox; multimodal capture and retention. Resolve at the relevant task rather than preemptively redesigning working components.

## Repository reconciliation

The original audit used `b26dbc3` and migrations 001–026. `main` is now at `29adf61` (migrations 001–028, PRs #2–#6 merged; [HEAD CI green](https://github.com/rokohli/continuum/actions/runs/48958819750)), plus local P0-05/P0-06 hardening. The December 2–3 provider, model, and owner-trial observations are historical. Candidate branch names and installed schema 019 in execution reports describe older environments.

| ID | Implementation and outstanding dependencies |
|---|---|
| P0-01 | Main contains migrations 001–028 (`29adf61`). Hosted CI on `29adf61` passed. The installed stack remains on 026. Owner-data restore, 026-to-028 upgrade rehearsal and rollout require operator approval. |
| P0-02 | Merged Home and Memory use one-use exact payload review with dispatch rechecks. Local alias guards and intercepted-provider tests passed. Live hosted acceptance remains open. |
| P0-03 | Migration 027 stores per-step daily reservations independently of history. Policy is rechecked at dispatch. Calendar deletion requires the sealed event and verification against the selected account. Live owner acceptance remains open. |
| P0-04 | Standalone recovery supports read-only reconciliation under the original approval. Disposable Gmail restart and Calendar/GitHub lost-response fixtures passed. Live and partial-completion coverage remains open. |
| P0-05 | Scoped grants, fresh project search/planning, cached Home turns, derived recommendations/ranking, remaining `source_entities` consumers, coding handoffs/exports, embeddings, retention (`home_turns`/`enforceRetention`), and audit/diagnostics redaction all have disposable verification. Live upstream provider revocation stays in P0-07. |
| P0-06 | `f7fdca2` and `685a57f` added host CLI and mounts alongside the isolated runner. `P0-06a` hardened and tested `local-cli` env/config/symlink/cancellation boundaries, Docker smoke, and host file hardlink/traversal/symlink guards; live provider auth and kernel `EXDEV` bind-mount integration remain open. |
| P0-07 | Google/GitHub connector and file paths are implemented. Historical DecisionCore is a single journey. Fresh release matrix requires named disposable destinations and OAuth approval. |
| P0-08 | The planner and runner provide existing trust boundaries. Shared browser/desktop policy is future work and gates P1-22/P2-13 only. |
| P1-01 | `home.go` composes bounded tools, `baa41b6` handles checklist and revision, and `b26dbc3` adds agenda-first and duplicates checks. Verify one-prompt fixtures and verified receipt UX after P0-02–04. |
| P1-02 | Home exposes approval control and settings navigation; `models.go` validates typed Settings. Conversational review and read-back of permissible setting changes depend on P0-03. |
| P1-03 | `026.sql` and Home API/UI persist, bound and clear owner turns. Retry, project isolation and revoked evidence need P0-05 plus a continuity matrix. |
| P1-04 | Workflow receipts and linked task changes exist. Actual task achievement, resync and memory propagation remain distinct; depend on P0-04 and P1-01. |
| P1-05 | Home tool registry, run handlers and workflow allowlist exist separately; Calendar deletion now spans all three. Build capability inventory from them before owner-prioritized additions; provider acceptance depends on P0-07. |
| P1-06 | Observation instrumentation and feedback exist. Historical trial totals measure activity. Labels, owner feedback and healthy installed sync are the gate. |
| P1-07 | Existing source-level dedupe and shadow scoring give a baseline. Cross-source rules need P1-06 labels with trial order held fixed. |
| P1-08 | Prepare already uses workflow review and now checks multiple calendars. Live end-to-end Prepare and new preparations depend on P0-07/P1-06. |
| P1-09 | Opt-in ranking, reversal and trial holdout exist. Owner-labeled chronological comparison follows P1-06/07. |
| P1-10 | Synthetic retrieval and grounded answer harness exist, with historical 70/70 recall. Expanded owner-approved corpus depends on P0-05. |
| P1-11 | Explicit/recent project resolution and import associations exist. Use P1-10 ambiguity labels before adding evidence-backed relation types. |
| P1-12 | Reversible resolution in 022 already reaches parts of project review, evidence, exports and agent context. Verify all consumers after P0-05/P1-10. |
| P1-13 | `057b31b` shipped stdio MCP and owner review; `685a57f` added Cursor/Grok grant support. December 2 authenticated Codex handoff used synthetic data and predates the current MCP path. Independent fixture client replay and isolation first; other live agents depend on provider auth and P0-05/06. |
| P1-14 | Settings Connections, recovery and host folder selection exist. Fresh onboarding and upstream revoke depend on P0-07. |
| P1-15 | Import parsers and malformed-format fixtures exist; actual variants require owner-selected local archives. |
| P1-16 | Graph, timeline, paging and export exist. Owner-scale navigation and better scope validation follow P1-10/11. |
| P1-17 | `aa05c02` simplified the Home review layout. Whole-product usability needs P1-01/14/16 and an owner walkthrough. |
| P1-18 | Structured local plan and answer requests plus historical Ollama results exist. Benchmark updated journeys after P0-02 with appropriate local models and tasks. |
| P1-19 | Routing, overlap protection and provider adapters exist. Authenticated runs and matched quality/cost need P0-06 and named disposable repos. |
| P1-20 | Existing Activity sequence runs pinned steps under one review. Home coverage and dependency semantics follow P1-01/13/19. |
| P1-21 | Runner emits reports and patch downloads. Verified downstream artifact use and reviewed integration remain open after P0-06/P1-20. |
| P1-22 | Playwright infrastructure tests the product. Home has no general browser action provider; P0-08 and P1-01/05/18 gate implementation. |
| P1-23 | Home planner, per-tool schemas and workflow engine are the starting point. Mixed capability execution depends on P1-01/05/20/22. |
| P1-24 | Durable jobs and monitoring exist. User-authored schedules depend on P0-03/04 and P1-06/08. |
| P1-25 | Home turns and authored sources coexist. Explicit selective capture and retention semantics depend on P0-05/P1-03/12/16. |
| P2-01 | Runner supports separate checkouts and workflow order. DAG and overlap rules need P1-20/21 artifact semantics. |
| P2-02 | Runner markers and terminal receipts exist. Session resumption and cancellation diagnostics depend on P1-19 provider behavior. |
| P2-03 | Per-call reservations, runner limits and token receipts exist. Owner windows and quota signals need P1-18/19 measurements. |
| P2-04 | Incremental index paths and historical file benchmarks exist. Representative retrieval profiling depends on P1-10 data. |
| P2-05 | Conditional/delta sync and retry backoff exist. Representative 24-hour evidence needs P0-07/P1-06. |
| P2-06 | Host folder sync and note links exist. Isolated mount and indexing fidelity checks follow P0-06/P1-14. |
| P2-07 | Project reference export exists. Restoration scope requires a decision after P1-12/16. |
| P2-08 | CI has a pgvector service and split Chromium batches. Current fixtures run independently of a release; stable matrix and upgrade coverage remain after P0-01. |
| P2-09 | Readiness, diagnostics and sync status exist. Last verified backup and safe diagnostic export depend on P0-01/05. |
| P2-10 | Existing lockfiles and runner tests establish a baseline. The runner still resolves cross-spawn 7.0.6. [Current advisory metadata](https://github.com/advisories/GHSA-ghv9-86vm-4v8m) lists 7.1.0 as fixed on the 7.x line. Historical platform analysis applies to Windows batch-file execution. Broader dependency triage and compatibility checks remain. |
| P2-11 | Several execution reports describe older branches and migrations. Update current API contracts alongside code; release-status and capability matrix follow P0-01/P1-05. |
| P2-12 | Ollama discovery and embedding identity exist. Model-switch and reindex lifecycle benchmarks depend on P1-18. |
| P2-13 | Host runner handles coding only. Desktop access requires P0-08/P1-22/23 and OS permissions. |
| P2-14 | API recovery is a reusable pattern. Browser sessions and recovery depend on P0-08/P1-22, with desktop separately gated by P2-13. |
| P2-15 | Retrieval metrics, provider receipts and fixture journeys exist. Outcome scoring depends on P1-01/06/10/18 and P2-08. |
| P2-16 | Home briefing and Activity already aggregate events. Optional notifications depend on P1-06/07/17/24 and platform permissions. |
| P2-17 | Planner instructions label retrieved content untrusted and server-side tools validate typed payloads. Broader fixture testing depends on P0-05/06/P1-13/18. |
| P3-01 | Observe and Prepare are the current autonomy modes. Expansion needs P0 gates and P1-06–09 plus owner prioritization. |
| P3-02 | Reuse the existing connector and cursor contracts after fresh onboarding and sustained sync evidence, P1-14/P2-05. |
| P3-03 | Graph and reversible feedback form the baseline. Richer exploration depends on owner evidence from P1-09–12/16. |
| P3-04 | Trusted localhost is the documented deployment boundary. Device, encryption and conflict semantics require decisions after P0-05/P2-07/09. |
| P3-05 | Existing coding routing and Ollama checks form the comparison baseline. Optimize after P1-18/19/P2-03/12 measurements. |
| P3-06 | No paired remote computer worker. Depends on P3-04, P0-08, P1-22, and P2-13/14. |
| P3-07 | Existing MCP is a project memory server. Third-party tool execution requires P1-23, P2-17, and relevant P0-06/08 gates. |
| P3-08 | Existing document extraction is text-oriented. Multimodal capture needs product scope, model/hardware fit and P0-02/05/P1-10/18/25. |

**Active order.** Establish disposable baseline and CI evidence. Independently address hosted disclosure, exact approval limits, standalone recovery and scoped agent-memory privacy. Then run Home and Codex fixture journeys on the combined tree, including process separation. Live OAuth, release and owner-corpus checks remain separate gates. Lower-priority work outside the two cycle deliverables follows the dependency rows above in later cycles.

**Continuation after integration.** `main` is at `29adf61` (PRs #2–#6 merged, schema 028). Disposable verification for `P0-05` (`P0-05a`–`P0-05d`) and `P0-06a` (`local-cli` + Docker runner + host file boundaries) is in place; remaining `P0` items (`P0-01`, live `P0-02`/`03`/`04`/`07`, and `P0-06` live provider/kernel `EXDEV` checks) are gated on external credentials, operator approval, or Linux mount privileges. The next unblocked cycle priorities are `P1-01`/`P1-02`/`P1-03` (Home task orchestration and continuity) and `P1-13` (shared agent memory validation). Preserve the Home planner, Personal Actions engine and scoped Codex MCP.

## Evidence and maintenance

### December 13 expanded Claude Design verification

- Passed the standalone production build, TypeScript, Oxlint, and all 25 Chromium scenarios against a disposable API and worker. The browser journeys covered project-to-Threads handoff, decision conflict resolution, standalone Agent recovery, Sources and model navigation, indexed-file revocation, and an approved file write with read-back.
- Go vet and the Go race suite passed against PostgreSQL 17 with pgvector, with 250 passing tests and subtests and seven opt-in skips. Added regression coverage for one conflict per active group, owner isolation, and filtering project evidence before paging.
- Captured sixteen side-by-side export comparisons for the expanded screens. Live-account acceptance and the remaining design gaps stay open under P0-07 and P1-17.

### December 13 Claude Design redesign verification

- Reviewed all 32 exported artboards and compared eight desktop and mobile screens in Chromium using synthetic data. The [capability map](docs/claude-design-redesign.md) records the retained workflows, consolidation decisions, and remaining design gaps.
- The standalone production build, TypeScript, Oxlint, Go vet and the Go race suite passed. The backend suite recorded 250 passing tests and subtests and seven opt-in skips against disposable PostgreSQL 17 with pgvector. The Home agenda fixture now places its event inside the week it queries.
- All 23 Chromium scenarios passed against the standalone frontend and an isolated API. The mounted-file scenarios verified indexing, source revocation, and a versioned file write with worker read-back. Provider demonstrations and hosted consent used fixtures, so live release acceptance remains under P0-07.

### December 9 verification ledger

Implementation commit `4729168` and browser fixture follow-up `56be34d` on `codex/continuum-backlog-p0`. The release-wide checkboxes stay open. The local suite ran with PostgreSQL 17 and pgvector against a clean disposable database. Go race testing passed 207 named tests and subtests in 158.8 seconds, with seven opt-in tests skipped in that run. Five skipped Ollama tests passed in the separate local-model run. Two observation shadow checks still require a deliberately selected corpus. Go vet, frontend and runner TypeScript, the production Next standalone build and loopback smoke, 11 Python launcher/MCP tests, 21 Node runner tests and the isolated Docker runner smoke passed. All 20 Chromium scenarios passed across the two local batches and dedicated import and mount runs. The writable-file browser case ran the actual disposable worker, and a separate file read confirmed the exact approved content.

| ID | Date | Revision | Environment and result | Remaining blocker |
|---|---|---|---|---|
| P0-01 | 2026-12-09 | `b26dbc3`, `4729168` | [Baseline CI](https://github.com/rokohli/continuum/actions/runs/47789593969) green. Installed schema 026 and API readiness confirmed. Installed image ID prefixes: API `f38a1b2c59f5`, worker `5676a9bc1a47`, web `bcc4e0e22bfd`. Disposable clean migration and an independent 023 dump restore to 026 passed. | Installed source revisions and runner readiness, owner-data restore, release and rollback approval. |
| P0-02 | 2026-12-09 | `4729168` | [Intercepted provider request](backend/memory_answer_test.go) matched the reviewed bytes. Old consent, endpoint drift, source revocation and token replay failed closed. [Browser review](frontend/tests/assistant.spec.ts) tested re-consent when excerpts changed. | Hosted Home iteration and live hosted acceptance. |
| P0-03 | 2026-12-09 | `4729168` | [PostgreSQL and provider fixtures](backend/personal_actions_test.go) covered exact Calendar deletion, default policy gates, per-step reservations, competing final-slot requests and downgrade before provider contact. | Live disposable Calendar and retention edge cases for the cap. |
| P0-04 | 2026-12-09 | `4729168` | [Same-run Gmail fixture](backend/continuum_test.go) recorded one provider write across a lost response, four inconclusive reads and a successful manual check. Original hash, account, destination, grant and replay gates exercised. [Browser](frontend/tests/plain-language.spec.ts) sent the original hash and showed the verified receipt. | Live provider matrix and older unpinned history. |
| P0-05 | 2026-12-09 | `4729168`, `56be34d` | [Agent fixtures](backend/agent_memory_test.go) tested owner/project scope, suppression and owner-reviewed replay. Separate MCP processes verified revocation and redacted auditing across restart. [Mounted-file browser test](frontend/tests/files.spec.ts) verified index removal and search exclusion. | Full derived/cache revocation coverage and retention semantics. |
| P0-06 | 2026-12-09 | `4729168` | [Runner adapter, CLI and service fixtures](runner/cli.test.mjs) and [isolated Docker smoke](runner/sandbox-test.mjs) passed. | Host-mode and live-provider trust boundaries remain unverified. |
| P1-01 | 2026-12-09 | `4729168` | [Home integration](backend/home_test.go) preserved named project scope through a shortened query and verified a file and draft after approval. Local Qwen3 4B produced an exact file and 25-minute Calendar plan from one prompt in one call (1,679 tokens, 8.2 s); disposable worker verified the file and provider fixture receipt. | Owner-task suite and live provider read-back. |
| P1-10/18 | 2026-12-09 | `4729168` | [Synthetic evaluation](backend/memory_evaluation_test.go) with installed all-minilm and Qwen3 4B returned scoped recall@5 of 70/70 at 33.7 ms p95. Answer evaluation passed 30/30 supported, 15/15 abstention and 5/5 conflict cases. | Owner-reviewed tasks and corpus. |
| P1-13 | 2026-12-09 | `4729168`, isolated changes `bbe5477` | [MCP contract](docs/execution/AGENT_MEMORY.md) exercised through independent real stdio writer and reader processes, a local API restart and a durable pgvector fixture. The reader recovered a unique marker absent from its input. Project and grant boundaries, persistence and reviewed replay checked. | Fresh authenticated Codex and other supported model sessions. |
| P2-08/11 | 2026-12-09 | `4729168`, `56be34d` | Browser, Go, Node, Python and typed contract checks above. API and privacy docs match this implementation slice. | New hosted CI and complete release capability matrix. |

### December 9 release acceptance follow-up

| Check | Revision and environment | Result |
|---|---|---|
| Hosted CI | Public main `b26dbc3` | [Exact CI run](https://github.com/rokohli/continuum/actions/runs/47789593969) green. Candidate `f52e94a` is local and has no hosted result. |
| Installed provenance and readiness | Installed local stack, read-only | API and worker binary hash matched a clean `b26dbc3` rebuild. All nine static web chunks matched the same revision. Schema 026, API readiness, web route and local runner heartbeat passed. Runner source revision was unavailable. |
| Candidate production artifacts | Exact Git archive of `f52e94a` | API/worker image `9baee7c378eb` and web image `23aa524a231b` built and ran in an internal-only fixture network. |
| Backup restore and rollback | Synthetic 026 data, isolated PostgreSQL | Fresh install applied all 26 migrations. A checksum-verified 026 backup restored successfully. Home history, scoped grants, sessions and observation configuration survived candidate startup and the installed API-image rollback. The worker verified an exactly approved synthetic task. The receipt survived rollback. The only sentinel field changed by normal startup was the worker's retention-check timestamp. |
| Live integration gate | Installed local stack, read-only | Gmail and both connected Calendar records need reauthorization. One file connection has a missing mount or account binding. GitHub and the other file connection synced recently. The runner registry heartbeat was fresh. Provider write acceptance and authenticated Codex handoff remain open. |

The candidate adds no migrations relative to `b26dbc3`, so the tested rollback reused the restored 026 database. For a future incompatible migration, stop workers and writes, retain the failed volume for inspection, and restore the verified pre-release snapshot into a separate volume before starting the prior images. Owner-data restore, rollout, and live provider acceptance remain separate gates.

### December 9 Memory dispatch verification

| ID | Revision | Environment and result | Remaining limitation |
|---|---|---|---|
| P0-02a | `36e439c` plus working-tree changes | Disposable PostgreSQL 17 with pgvector and an intercepted HTTPS transport. [Dispatch regression](backend/memory_answer_test.go) verified zero sends when source suppression commits before the dispatch lock. The exact-byte fixture still sends once after approval and rejects endpoint drift and token replay. | Live hosted provider, hosted Home consent and concurrent changes to derived facts or project links remain in P0-02. |
| P1-01/13 | Same working tree | Go race suite passed 208 tests and subtests, including the Home workflow and scoped agent-memory fixtures. Go vet, frontend and runner TypeScript, all five Home/Memory Chromium scenarios and 11 Python launcher/MCP tests passed. | Five local-model and two observation-corpus opt-ins were skipped in this run. Browser fixtures and local tests do not establish authenticated provider or Codex-session acceptance. |

### December 9 hosted Home and Memory follow-up

Published on `codex/continuum-backlog-p0` at [`787701c`](https://github.com/rokohli/continuum/commit/787701cbd8caa29707fd0934b01686d90fe27810). The backend and web jobs passed on that revision. [Hosted CI](https://github.com/rokohli/continuum/actions/runs/48466182016).

| ID | Revision | Environment and result | Remaining limitation |
|---|---|---|---|
| P0-02b | `36e439c` plus working-tree changes | Disposable PostgreSQL 17 with pgvector. Concurrent correction, project unlink and source suppression each led to zero intercepted model requests and zero reserved cost after rejection. | Live hosted-provider acceptance. |
| P0-02c | Same working tree | The hosted Home fixture covered exact bytes, fresh consent after search output changed, replay, and a separately approved and verified demo draft under full approval policy. Six Chromium scenarios passed, including the check for consecutive hosted reviews and local fallback. Go race suite passed 212 tests and subtests with seven opt-ins skipped. The final disclosure fixtures, Go vet, and both TypeScript checks passed. | Hosted reads cover indexed Memory search and calculation. Live provider testing and rollout require authorization. |

### December 14 Home task-entry and safe settings verification

Verified on branch `codex/continuum-p1-01-home` (stacked on `codex/continuum-p0-05-06` `d90d5d8`, after `61f52ec`) against disposable PostgreSQL 17 with pgvector: `go vet ./...`, `CGO_ENABLED=1 go test -race -count=1 ./...` (`ok continuum 215.377s`), focused `TestHome*` race suite (14 active tests passed, opt-in `TestHomeWithLocalOllama` skipped, `ok continuum 28.088s`), and `npm --prefix frontend run check` (`tsc --noEmit` exit 0).

| ID | Date | Revision | Environment and result | Remaining limitation |
|---|---|---|---|---|
| P1-01 | 2026-12-16 | Working tree on `23e9692` | [Home planner](backend/home.go) + [Assistant context](backend/assistant_context.go) + [Home fixture](backend/home_test.go) + [Assistant UI](frontend/app/assistant.tsx): live local-Ollama `qwen3:4b` `TestHomeWithLocalOllama` (4/4 subtests x3 consecutively under `-race`, `203.772s`), `TestHomeFindWorkWithoutProjectAndGuards`, `go vet ./...`, full `CGO_ENABLED=1 go test -race -count=1 ./...` with live `HOME_TEST_OLLAMA` (`ok continuum 253.728s`), and frontend `tsc --noEmit` + `next build` (exit 0). | Marked `[x]` complete; ongoing owner trial tracked in P1-06. |
| P1-02 | 2026-12-14 | Working tree on `61f52ec` | [Home planner](backend/home.go) + [Settings action](backend/models.go) verified read-only settings/monitoring inspection, approval-gated `settings.update`, persistence readback, and 400 rejection of `approvalPolicy`/inference/monitoring escalation (`TestHomeSettingsInspectionAndSafeUpdates`). | Live owner settings prompts; policy/inference/monitoring edits stay routed to `Settings`. |
| P1-03 | 2026-12-14 | Working tree on `5774ac0` | [Home planner](backend/home.go) + [Assistant UI](frontend/app/assistant.tsx): verified `acquireHomeRequest` + `requestId` concurrent retry dedup/conflict, UI `Retry` request retention, project switch isolation, revoked/deleted source invalidation in `homeModelHistory`, replacement approval invalidation, and `<=8` exchange history bound (`TestHomeConcurrentRetryExecutesSideEffectsOnce`, `TestHomeContinuityRetryProjectSwitchAndRevokedSource`). | None for P1-03 acceptance criteria. |
| P1-13 | 2026-12-14 | `593553f` + working tree | [MCP server](scripts/continuum_mcp.py) + [Agent memory](backend/agent_memory.go): **Live authenticated 2-session `codex exec` MCP E2E** (`codex-cli 0.174.0`, `gpt-6.3-astra`) recalled `CODEX-LIVE-ATLAS-9472` across independent sessions with owner verify & `401` grant revoke; 11 Python tests (`1.556s OK`), 25 runner tests, and full Go race suite (`ok continuum 236.153s`) passed. | Live Claude Code CLI (`loggedIn: false`) and Cursor/Grok CLI auth remain unverified. |
| P1-04 | 2026-12-14 | Working tree on `ea8cab6` | [Worker](backend/worker.go) + [Home planner](backend/home.go) + [Runs](backend/runs.go) + [Providers](backend/providers.go) + [Gmail](backend/gmail_sent.go) + [Workflows](backend/workflows.go): closed task-status transitions, Home standalone `run` lookup, and verified receipt ingestion/invalidation via `ingestSyncedSource` / `reconcileVerifiedReceiptMemory` preserving tombstones, bound workflow hashes, and proactive `related` checks (`TestHomeAndRunTaskLoopSemantics`, `TestVerifiedReceiptIngestsAndInvalidatesWithoutDuplicates`, `TestProactiveConflictWorkflowChecksRelatedAfterReceiptMutation`, `CGO_ENABLED=1 go test -race -count=1 ./...`: `ok continuum 227.731s`). | Marked `[x]` complete. |
| P1-05 | 2026-12-14 | Working tree on `db62bac` | [Runs](backend/runs.go) + [Workflows](backend/workflows.go) + [Home planner](backend/home.go) + [API documentation](docs/api.md) + [Personal actions UI](frontend/app/personal-actions.tsx): documented verified 18-tool capability matrix (`read`/`prepare`/`execute`/`verify`/`reverse`), added `calendar.update` and `github.issue.update` with Home/UI support, and enforced unsupported-operation rejection (`TestCalendarUpdateAndGitHubIssueUpdate`, `TestHomeSupportsCalendarUpdateAndIssueUpdateAndRejectsUnsupported`: `ok continuum 4.531s`; full `CGO_ENABLED=1 go test -race -count=1 ./...`: `ok continuum 228.702s`; frontend `tsc --noEmit` + `next build` exit 0). | Marked `[x]` complete. |

Primary repository sources: [product vision](docs/PRODUCT_VISION.md), [acceptance matrix](docs/execution/ACCEPTANCE.md), [completion audit](docs/execution/COMPLETION.md), [status](docs/execution/STATUS.md), [roadmap](docs/execution/ROADMAP.md), [decisions](docs/execution/DECISIONS.md), [handoff](docs/execution/HANDOFF.md), [Home](docs/execution/HOME.md), [agent memory](docs/execution/AGENT_MEMORY.md), [Phase 6C](docs/execution/PHASE_6C.md), [Phase 7B](docs/execution/PHASE_7B.md), [Phase 8](docs/execution/PHASE_8.md), [Phase 9](docs/execution/PHASE_9.md). Prior owner discussions establish the local-first second-brain, simplified UI, prompt-to-settings, optional cloud and token/quota-efficiency goals. They are intent evidence, not proof of implementation.

For each closure append: `ID | date | commit | environment (fixture/live) | evidence link | remaining limitation`. Update status in place; keep completed IDs in history. If an item is already satisfied at a newer revision, record the evidence rather than implementing again. Add newly discovered gaps under a fresh stable ID. Keep production enablement and feature implementation distinct.
