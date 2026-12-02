# Phase 5.5 acceptance and reliability

The audit started from `4b483b1` and used the [product vision](PRODUCT_VISION.md), [architecture](architecture.md), [Phase 5 report](phase-5-proactive.md), and [assistant verification report](phase-6-assistant.md). Earlier acceptance records showed approved Gmail draft, Calendar, GitHub and local file writes with read-back, plus a Codex contribution and retrieval through a temporary local bridge. This run used the current checkout in disposable stacks. The main running instance was checked read-only.

## Implementation audit

| Area | Current implementation and limit |
| --- | --- |
| Home | Explicit requests can reach the existing action forms and approval review directly. Evidence-backed answers and project task lookup can carry a reference into a proposal. The dedicated checklist workflow needs one resolved project, an indexed and writable `checklist.md` or `checklist.txt`, local Ollama, and an available selected Calendar. Ambiguous destinations require clarification. The flow covers these supported patterns and destinations. |
| Memory | PostgreSQL stores sources, revisions, project links, and task evidence. Retrieval combines text and optional matching embeddings with project and time scope. Answering uses checked evidence spans and preserves conflicts or abstains. The benchmark measures retrieval and answer support on labeled fixtures. |
| Monitoring | Opt-in scans use a bounded source cursor, owner serialization, rules, quiet hours, a confidence threshold, deadline ordering, stable keys and suggestion limits. Prepare mode can stage a small set of private workflows. Feedback can dismiss, snooze, mark useful or incorrect, and update a linked task. |
| Execution | Workflow approval binds version, hash, and destination. Lease-protected workers verify each step before releasing the next. Provider identity markers and read-only reconciliation handle lost replies. File edits require a writable grant and matching version. Some outcomes can remain uncertain until a provider can reconcile them. |
| Agent memory | The HTTP API and Python client use expiring, revocable, project-scoped grants, plus an explicitly approved workspace scope. The service filters personal mail and Calendar evidence from project reads. Handoffs deduplicate by content, keep provenance and remain agent-reported. The desktop Launcher is a convenience path. |

## User journey results

| Journey | Status | Evidence |
| --- | --- | --- |
| Incoming information → evidence → recommendation | **Pass, synthetic** | A simulated direct Gmail request produced one source-linked suggestion and private draft proposal. Historical mail, unchanged reads and replays were checked. Separate Gmail rule fixtures found all 4 expected positives and emitted 0 suggestions for 18 negatives. |
| Project context → grounded answer → proposal | **Pass, synthetic** | Chromium took a project issue and preserved it through the start-work follow-up. Go verified project-scoped context, source links, and the checklist plan. The live local model answered synthetic project questions. The Home checklist browser tests intercepted provider-facing responses. |
| Commitment → prioritized Open Loop | **Pass, synthetic** | Worker fixtures verified task signals, confidence, quiet hours, and limits. Chromium surfaced a high-priority fixture task, opened the commitment, and recorded feedback. Replaying mail from the same thread kept one persisted Open Loop. |
| Approved workflow → execution → verification → Memory | **Pass, synthetic** | A file and Calendar workflow rejected a stale approval, performed the edit before the Calendar write, produced two verified receipts, and exposed both in project recap. Separate Chromium coverage used a real disposable file mount and checked file read-back and indexing. Provider simulator suites checked Calendar, Gmail and GitHub. Gmail drafts are represented by verified receipts and excluded from source sync. |
| Approved workflow on real provider accounts | **Blocked, current write acceptance** | The running stack recorded successful syncs within 24 hours for both connected Calendar and file entries and the connected GitHub and Gmail entries, with no active sync errors. Previous reports recorded real write verification. A new full Home-origin write needs a named test destination and approval for its exact payload before execution. |
| Independent coding agent → shared context | **Pass, real Codex with synthetic data** | Two independent authenticated Codex sessions used a temporary loopback bridge. The first stored a handoff with HTTP 201 and the second retrieved one handoff with HTTP 200. Independent Python CLI processes verified that replay preserved the source ID and that a separate Claude-scoped grant retrieved the handoff. Backend tests verified isolation, expiry and revocation. |
| Codex → actual Claude Code model session | **Blocked** | Claude Code reported logged out. The separate Claude-scoped Python client passed the protocol check. |
| Failed or interrupted workflow → safe recovery | **Pass, synthetic** | The Calendar lost-reply fixture ended with one create and five reads after restart and reconciliation. A failed Calendar step retried without replacing the completed file. Simulators exercised Gmail and GitHub recovery and Calendar unavailability. A 503 at local model discovery returned the existing fallback without a chat call. |

The first Chromium run **failed** the opt-in notification check. The worker and briefing API produced a suggestion, but the redesigned Home stopped displaying the notification. The fix restored the existing signal with a screen reader status. Explicit Home actions now resolve before invoking the optional classifier, avoiding an extra inference pass and preserving user-entered fields. Startup agent context now drops older whole records when over the size limit, keeping the document valid JSON. The default sandbox denied Docker and loopback access. Narrow sandbox approval allowed those checks, and Codex's normal approval review allowed the scoped bridge calls after the initial noninteractive policy denied them.

## Measurements

| Slice | Result |
| --- | --- |
| Retrieval baseline, automatic project scope | Recall at 5 **70/70** labeled passages, MRR at 8 **0.938**, correct first project **50/50**, abstention **10/10**, p50 **10.4 ms**, p95 **12.5 ms**. Answers covered all expected evidence in **40/40** eligible cases. The stricter fully-supported-or-conflicting criterion held for **35/40**. |
| Installed all-minilm, retrieval comparison | Recall at 5 was **62/70** for lexical retrieval without project resolution and **70/70** for hybrid retrieval with resolution. Hybrid with resolution had MRR at 8 **0.963** and p95 **32.4 ms**. Across its 50 queries it used **50** embeddings, **700** embedding tokens and **100** model checks for locality and identity. |
| Installed Qwen3 4B, source-backed answers | **30/30** positives, **15/15** abstentions, **5/5** conflicts, **70/70** labeled citations. **10** model calls for **50** requests, all accepted, **2,473** input and **365** output tokens. Request mean **235 ms**, p95 **1.27 s**. Another structured answer sample accepted **8/8** calls. |
| Installed Qwen3 4B, one workflow | **1/1** verified local file workflow, **3.99 s** planning and **4.22 s** for the integration test, **1** call and **307** tokens. |
| Project checklist and Calendar simulator | **1/1** completed workflow, **2/2** steps verified, **6 ms** planning, **270 ms** integration test wall time, **1** simulated call and **330** fixture tokens. |
| Background preparation simulator | **3** scans produced **1** proposal, then **1/1** approved workflow and **2/2** verified steps. **11 ms** mean scan, **2 ms** preparation, **0** calls, **0** tokens, **0** duplicate proposals and **0** preapproval writes. The replayed Gmail thread had **0** duplicate task rows and generated **0** extra drafts. |
| Browser sample | One review opened in **68 ms** and its evidence in **36 ms**. The proactive browser scenario took **17.2 s** including registration, monitoring settings, a background scan and feedback. The routing scenario made **0** classifier requests for its explicit commands and **1** for an ambiguous repository request. |

These are fixture measurements and one-machine latency samples. Owner-rated recommendation relevance, real workflow completion rates, live-tail latency, and sustained resource use remain unmeasured.

## Remaining owner involvement

- Approve a bounded, attendee-free Calendar event and disposable checklist edit from Home to verify the current live journey. Use explicitly named test resources for any fresh Gmail draft or GitHub issue.
- Authenticate Claude Code if an actual Codex-to-Claude model-session handoff is required. The Claude CLI reported logged out. A project-scoped client can verify the service contract independently.
- Review a bounded sample of live recommendations with the owner to measure usefulness, missing opportunities, false positives, and interruptions.

## Phase 6 plan

1. Run an owner-approved observation trial first. Reuse ingestion, revision hashes, task derivation and the current briefing. Count correct actionable events, misses, and unnecessary suggestions by source. Exercise event redelivery, replay after cursor reset, edits, and repeated replies before widening coverage.
2. Reuse the current context and preparation paths for a small set of high-signal workflows. Persist the source revision, due date, reason, rule score, decision and proposed action as the evidence for each decision. Calibrate confidence against owner feedback. Define deterministic ordering among deadline, priority, confidence and whether the task is blocked, and use a stable identity to suppress equivalent proposals across related sources and manual preparation.
3. Keep exact approval, account binding, destination revalidation and uncertain-write reconciliation in the existing engine. Reuse verified receipts and sync checkpoints for feedback. Track provider verification and Memory visibility separately. Define explicit success, partial, waiting, superseded and unavailable outcomes before adding more workflow types.
4. Track time from observation to verified outcome, per-source volume, user feedback, and model time and tokens for every planning stage. The current background limits count scans, candidates, attempts and suggestions. Add a bounded foreground call and token budget shared across routing, retrieval and planning before enabling model-based background decisions. Follow configured local-model and privacy policies.
5. Expand Prepare only after the observation trial meets owner-agreed relevance, duplication, recovery and latency thresholds. Keep consequential writes approval-gated. Any preauthorized execution policy requires a separate scope, expiry, revocation and audit decision.

## Test runs

The Go database integration suite, race detector, and vet ran with disposable PostgreSQL 17 and pgvector. Model-dependent tests used the installed local models in separate runs. Frontend and runner TypeScript, the Next.js production build, the Python launcher suite, and all 13 Playwright Chromium scenarios passed across the fixture runs. A fast single-stack rerun hit the existing registration rate limit from repeated synthetic sign-ups, so the final Home and proactive tests ran in a fresh fixture stack with that limit enabled. The test fixtures and the running workspace used separate databases.
