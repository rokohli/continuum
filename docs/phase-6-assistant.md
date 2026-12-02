# Phase 6 assistant experience

## UI audit

| Existing surface | Finding | Reuse |
| --- | --- | --- |
| Overview | Four counters compete with the briefing and repeat links found in the sidebar. Prepared actions are split between suggestion cards and a workflow list. | Keep the briefing, task detail and demo onboarding. |
| Open Loops | Filtering and dependencies are useful for task management. The user often has to leave the briefing to confirm a task or prepare follow-up work. | Keep the task drawer, filters and task editor. |
| Agent | Workflow planning, approval, execution history and standalone run proposals appear together. The approval bell leads to this same screen. | Keep the exact workflow and run review, revisions, recovery and receipts. |
| Coding Agent | Specialized repository controls occupy top-level navigation. | Keep the existing coding interface under Activity. |
| Memory | Search, citations, source inspection, projects, imports and curation are already connected. | Keep grounded search and source inspection. Use the same search API on Home. |
| Connections and Settings | Account, folder, model, privacy, import and diagnostic controls require two top-level destinations. | Group them under Settings and disclose configuration by topic. |

The primary destinations are Home, Activity, Memory and Settings. Review cards open a shared detail surface. The existing server contract binds an approval to the workflow version and hash.

## Daily use

- Ask a memory question, request a new task, or describe work to prepare in the Home composer. Home prepares explicit file, issue, or Calendar workflows directly and asks for missing fields in chat. Use the exact-payload review to authorize execution. Memory follow-ups can reuse an unambiguous project from the preceding answer. Home retrieves local evidence without cloud consent. The Memory page retains the explicit cloud opt-in for each request.
- Ask for the next open item in a project. Home checks ready tracked tasks and can check current GitHub issues for a selected repository. When Home shows an actionable item, ask to start that work or use **Prepare this work**. A GitHub-backed coding run needs the repository in the [isolated runner configuration](../README.md#coding-agents), and execution requires the exact approval shown in Home. Ask what’s on your Calendar for a date range to read your selected calendars directly.
- Ask Home to review unfinished project work, update its checklist, and schedule time to finish it. This Home flow uses local Ollama with a named or unambiguously resolved project, an editable folder grant, and a selected Google Calendar. One linked `checklist.md` or `checklist.txt` is used directly. When several are linked, Home asks which one to update and continues the same review. Ollama selects from bounded project evidence. Continuum writes the selected passages with their sources and uses recorded states for task checkboxes. It updates its project-review section and preserves the surrounding checklist. The exact edit and private work session are available together for approval in Home.
- Open the **Daily briefing** for deadlines, blockers and supporting context. Expand a suggestion for its sources, planning actions and feedback. **Not relevant** hides the suggestion for seven days. **Don’t suggest again** and **Incorrect** suppress it. **Already completed** also completes its linked task.
- Select **Review** to open exact steps in place. The review shows the account, message recipient and body, Calendar times and attendees, repository, or file diff as applicable. One **Approve exact workflow** authorizes the version and hash shown. **Revise plan** creates a new version that needs its own approval. A chat response never grants approval.
- Ask Home to open coding sessions, advanced Memory search, tasks, Activity, or Settings when a request calls for those views. Use **Activity** for completed work, verified receipts, retry, and uncertain-outcome checks. **More ways to work** contains the workflow planner, individual action proposals, Open Loop filters and coding sessions. Existing deep links still work.
- Open **Settings** to connect accounts, import conversations, set model and privacy preferences, and inspect diagnostics and audit history.

## Background preparation

Monitoring is opt-in. **Observe** surfaces evidence and creates a briefing. **Prepare** adds private proposals. The existing Phase 5 Gmail-only opt-in retains its existing scope until you save a mode. **Pause preparation** switches to Observe. **Pause monitoring** stops new scans. Existing reviewed payloads remain subject to source, task and permission checks. The backend and worker must be running for background work to continue when the browser is closed.

| Evidence | Private proposal |
| --- | --- |
| A recent actionable inbound message | Neutral acknowledgment with the indexed recipient, subject and thread. |
| A confirmed inbound request with a near-term deadline | Attendee-free 30-minute work session, followed by the acknowledgment draft. Requires authorized Gmail and Calendar access, a selected Calendar destination, and provider availability. |
| Confirmed task with a near-term deadline or a confirmed Calendar event labeled as a deadline | Attendee-free work session. Equivalent active work and existing indexed events with the same title and destination are suppressed. |
| User-created and confirmed task with an authorized exact file change | Sealed file edit with a diff. Enter `Update file work/status.md:` on the first line of the task description and the intended full contents on following lines. Select Confirmed Open Loops and Local files. The existing file grant must permit the operation. |

Other evidence, including assigned GitHub work and file observations, can start an interactive plan. Background planning does not infer a repository write or a document destination from imported content.

Scans reuse the PostgreSQL source cursor and leased Go worker jobs. Preparation is serialized per account and committed atomically with the scan. Defaults are two candidates per scan, two proposals per local day and two failed attempts per unchanged candidate. Settings allow up to three candidates, five proposals per day and three attempts. Monitoring keeps its own suggestion budget and quiet hours. The background planner uses deterministic rules with zero model calls and tokens. The existing foreground workflow planner can use local Ollama under its existing limits.

The worker only writes private workflow records during preparation. Exact version/hash approval queues the first step. Each verified step releases the next. Source changes, revocations, file-version changes and destination permissions can prevent approval or execution. The availability check is read-only during Calendar preparation and is repeated by the action worker before an approved write.

## Scope of verification

The browser uses disposable accounts and a temporary file mount. The browser approval/recovery presentation uses intercepted responses. The Go worker tests exercise real leasing, database persistence, approval and recovery, with Gmail and Calendar protocol simulators. No real account mutations or human usability sessions were part of this phase.

The deterministic planner chooses one work-session slot and skips unavailable slots. It supports a limited set of evidence patterns. Workflow and run history use the recent records returned by the existing APIs. Release decisions should use real proposal quality and owner feedback gathered with explicit authorization.

## Usability measurements

| Journey | Phase 5 | Phase 6 |
| --- | --- | --- |
| Primary navigation destinations | 7 | 4 |
| Approve a prepared workflow from Home | 2 clicks and 1 view change | 2 clicks in place |
| See the reason and source title for a prepared briefing suggestion | Visible on the Phase 5 suggestion card | 2 clicks from Home, including opening the review |
| Open an indexed source from a prepared briefing suggestion | 1 click on the card | 3 clicks from Home, including opening the review and expanding supporting evidence |
| Repeated shortcuts removed | 8 | The four dashboard counters, two dashboard panel shortcuts, toolbar search and approval bell were removed |

Phase 5 counts come from the previous UI structure. Phase 6 counts were exercised in Chromium. In the full synthetic browser run, opening a prepared workflow took 71 ms and expanding its supporting evidence took 37 ms. These are single fixture observations.

## Verification results

- Chromium passed all eight scenarios, including mobile keyboard navigation, grounded memory questions, task creation, briefing feedback, monitoring controls, exact file workflow revision and approval, simulated recovery, imports, demo actions, file indexing and revocation.
- The complete Go test suite and vet passed against disposable PostgreSQL with pgvector. Frontend and runner TypeScript checks and the Next.js standalone production build passed.
- A worker reclaimed an expired scan lease and persisted one private two-step proposal over three fixture scans, or 0.33 proposals per scan. The fixture averaged 7 ms per scan and spent 2 ms preparing the proposal, with zero background model calls and tokens. It produced zero duplicate proposals and unauthorized provider writes.
- The fixture blocked approval with a stale hash, a changed provider account, or revoked Calendar permission. Revocation after approval also stopped both writes. After the original permission was restored and the failed step was explicitly retried, the Calendar event was verified before one Gmail draft was created and verified. The fixture recorded one approval and zero rejections. That sample does not measure real acceptance.
- One Docker sample after the browser suite measured 0.23% CPU and 23.63 MiB resident container memory for the worker. This is a small-fixture snapshot. Sustained resource use under live load was not measured.

## Screenshots

[Home](phase-6-screenshots/home.png) · [Mobile Home](phase-6-screenshots/home-mobile.png) · [Workflow review](phase-6-screenshots/workflow-review.png) · [Activity](phase-6-screenshots/activity.png) · [Settings](phase-6-screenshots/settings.png)

The screenshots use synthetic accounts and proposal data. Earlier workflow seals remain compatible. The provider-account seal applies to newly prepared workflows.

## Next validation

Run an owner-approved walkthrough on a disposable connected account. Review whether each proposal is grounded, useful and free of duplicates, then record approval and dismissal rates and sustained worker usage. Use that evidence to decide whether additional autonomous GitHub or project-document patterns are warranted.
