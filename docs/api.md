# Local API

Browser writes require the configured Origin and use an HTTP-only session cookie. The agent handoff endpoint uses project bearer tokens and accepts requests without an Origin. Errors return an `error` string. See the [OpenAPI contract](openapi.yaml) for the core client workflow.

| Routes | Purpose |
| --- | --- |
| GET /health/live, /health/ready, /api/health/live, /api/health/ready | Process, database readiness, and revision/schema metadata (`ok`, `revision`, `build_time`, `schema`) |
| POST /api/auth/register, /api/auth/login | Create account or authenticate with email and password |
| GET /api/me, POST /api/me/logout, DELETE /api/me | Account ID, logout, or delete with confirmation |
| GET /api/overview, POST /api/demo | Dashboard counts and synthetic workspace |
| GET/POST /api/tasks, GET/PATCH /api/tasks/{id} | Filtered 50-item pages, task creation, detail and status changes |
| PUT /api/tasks/{id}/dependencies | Replace prerequisites with owner-scoped, cycle-checked IDs |
| POST /api/memory/search | Supply a question and optional kind, provider, entity ID, and RFC3339 boundaries. Cloud synthesis returns an exact `cloudDisclosure` preview. Resubmit the same search with its one-use token in `cloudApproval` within five minutes. |
| POST /api/assistant/turn | Home uses local reasoning by default. With configured cloud inference and `hosted:true`, a response can return `cloudDisclosure` and an opaque `continuation`. Resubmit the same message, thread selection, project, and title with that `continuation` and the preview token in `cloudApproval`. A new preview requires another approval. The continuation expires 15 minutes after the turn starts. |
| GET/POST /api/assistant/threads | List 50 owner-scoped threads in recent order with count and project metadata, or create a thread with optional `title` and `project`. The list accepts `offset`, `project`, and `id`. |
| PATCH/DELETE /api/assistant/threads/{id} | Rename with `{ "title": "..." }` or delete the selected thread and its turns. |
| GET/DELETE /api/assistant/turns | Read the last 20 turns or clear the selected thread using `?thread=<uuid>`. Omission selects the owner’s latest thread. |
| POST /api/assistant/turns/{turn}/promote | Promote a Home turn's user statement into `user_note` memory (and optional `includeAssistant` reply into isolated `assistant_claim` memory). |
| GET/POST /api/memory, PATCH/DELETE /api/memory/{id} | Timelines (`category`, `history`, `view=review\|decisions`, `offset`), `user_note` capture, correction, and deletion |
| GET/POST/DELETE /api/memory/{id}/resolution | Inspect competing decisions, record reversible owner supersession (`supersede`), or undo resolution |
| GET/DELETE /api/sources/{id}, GET /api/entities | Suppress source and derived records or browse entity references |
| GET/POST /api/imports | List batches or preview a binary upload with provider and filename query parameters |
| GET /api/imports/{id}, /memories | Read preview, progress, or extracted memory with evidence |
| POST /api/imports/{id}/start, /retry, /reprocess, /cancel, /delete | Select items, control the worker, or remove the batch and exclusive evidence |
| GET /api/import-conversations/{id} | Read normalized conversation and paged turns |
| GET /api/projects, GET /api/projects/{id}, PATCH /api/sources/{id}/project | Browse project timelines and correct a cited source association. Use `entity_kind`, `relationship`, and `entity_query` on the project detail endpoint to filter related entities by type, source link, and name |
| GET /api/projects/{id}?view=decisions, current-decisions, blockers, backlog-items, or sources | Choose a timeline view and optionally match titles, statements, and source text with `entry_query` before applying `offset`. The independent `task_query` matches commitment titles and descriptions before `task_offset` pages the results in groups of 25. The response includes `open_task_count`, up to four ready `next_tasks`, and up to four `blocked_tasks`. The `backlog_items`, `open_pulls`, and `reported_follow_ups` previews link to indexed evidence. |
| GET /api/projects/{id}?view=sources or files | Local files are grouped by connection and path before pagination. The `sections` array includes each section’s source ID and preview. With `entry_query`, only matching sections are included. |
| GET /api/entities/{id}/related | Browse up to 12 evidence-linked people, projects, or repositories. Supports the project relationship filters and `offset`, with `has_more` for the next page |
| GET /api/projects/{id}/export?format=json or format=markdown | Download an owner-scoped portable v1 project snapshot |
| POST /api/projects/restore | Strictly validate, dry-run preview (`dryRun: true` default), or additively restore a v1 portable project snapshot (`conflictMode`: `report`, `skip`, or `new-copy`; optional `targetProjectId`). Returns `409` on conflicts in `report` mode when `dryRun` is `false`. |
| GET /api/sources/{id}/note | Retrieve properties, indexed note links and backlinks, and attachment references for a Markdown source |
| GET/PUT /api/proactive/settings, GET /api/proactive/briefing, /metrics, /priority-preview | Configure monitoring/Prepare/personalization, inspect active Home briefing cards, scan metrics, and shadow ranking comparison |
| GET /api/proactive/feedback, POST /api/proactive/suggestions/{id} | Inspect the latest ratings on previously surfaced trial observations or submit `useful`/`resolved`/`clear`/triage feedback with revision lock |
| GET /api/agent-contributions | Owner review queue. Defaults to `state=pending` and returns `{ count, events }` with a 50-item page and the total matching count. Each contribution includes its project ID and name. Supports `offset` and an optional `project` filter. |
| POST /api/agent-contributions/{id}/{decision} | Verify or reject a handoff, or approve or reject a proposed decision. |
| GET /api/agent-grants | List the signed-in owner’s agent grants with project scope and expiry |
| POST/DELETE /api/agent-grants/{agent} | Issue or revoke one agent’s workspace grant (`codex`, `claude-code`, or `cursor`). It covers current and future projects. |
| POST/DELETE /api/projects/{id}/agent-grants/{agent} | Issue or revoke one project's grant for `codex`, `claude-code`, or `cursor`. Issuing a token replaces that agent's previous token |
| GET/POST /api/agent-memory | Read recent handoffs with optional `q` search or contribute a handoff using a project bearer token |
| GET /api/connections/files/folders, PUT /api/connections/files/permissions, GET /api/connections/files/document | Browse mounted folders, configure per-folder write permissions, and read an approved document snapshot |
| GET /api/connections/files/host-state, POST /api/connections/files/host-sync | Inspect host-sync folder state and push host-synced local text files when container mounts are absent |
| POST /api/connections/files/connect | Approve relative folder paths with `selected` inside the read-only mount. Omit `selected` to resume the saved selection |
| POST /api/connections/files/pause, /reindex | Pause scheduled indexing or force a new reconciliation of the selected folders |
| GET /api/connections/files/indexed | List indexed files by path with their type, modification time, section count and first citation. Supports `offset` in pages of 100 |
| GET /api/connections, GET /api/connections/providers, POST /api/connections/{provider}/start | Inspect connection health, check boolean-only OAuth provider readiness (`gmail`, `calendar`, `github`), or start OAuth with optional write authorization. Health includes lease-backed `sync_state`, `sync_at`, `sync_attempts`, `backfill_pending`, `indexed_count`, `initial_indexing` and `needs_reconnect`. Cursor, credentials, and OAuth values stay on the backend |
| GET /api/oauth/{provider}/callback | Validate state, exchange tokens and redirect back to Connections |
| GET /api/connections/{id}/options, PATCH /api/connections/{id} | List authorized sources or save exclusions, history and preferences |
| POST /api/connections/{id}/sync, /cancel-sync, DELETE /api/connections/{id} | Schedule or cancel a sync, or disconnect with optional deleteData. Revoking a file connection requires `deleteData: true` |
| GET/POST /api/runs, GET /api/runs/{id} | Preview or create a proposal, list runs or retrieve progress and outcome |
| POST /api/runs/{id}/approve, /reject, /cancel | Approve the exact payload with hash, reject, or cancel |
| POST /api/runs/{id}/reconcile | With the original hash, check the outcome of an uncertain standalone provider action in the originally reviewed account |
| GET/POST /api/workflows, GET /api/workflows/focus, GET /api/workflows/{id} | List workflows, create multi-step or project-review plans, inspect focused active approval, or read workflow detail |
| POST /api/workflows/{id}/approve, /reject, /cancel, /retry, /reconcile | Approve, reject, cancel, retry, or check uncertain receipts with exact `hash` and `version` |
| GET/PATCH /api/settings, PUT /api/settings/approval | Preferences (`timezone`, `inference`, `model`, `embeddingModel`, `retentionDays`, `syncMinutes`, `dailyCents`, `codingProvider`, `codingMinutes`, `weekdayHours`) and three-tier `approvalPolicy` (`ask`, `local`, `full`) |
| GET/PUT /api/computer-use/policy, POST /api/computer-use/stop, GET/POST /api/computer-use/hosts, DELETE /api/computer-use/hosts/{id}, POST /api/computer-use/evaluate | Pre-enablement [computer-use security gate](computer-use-security.md): scoped site/app allowlists, isolated profile enforcement, trusted host pairing/revocation, persistent emergency stop, exact-payload seal evaluation, and receipt/audit redaction |
| GET /api/audit, GET /api/diagnostics, GET /api/diagnostics/bundle, GET /api/coding | Audit log, subsystem health (`migrations`, `sync`, `queues`, `runner`, `models`, `storage`, `backup` with `ok`/`warning`/`error`), secret-redacted diagnostic bundle download, and coding runner registry/provider status |

Send `thread` with the thread ID in a Home turn. Use `"new"` to start a separate thread and optionally supply a `project` ID to scope it and a `title`. Home derives a title from the first question when one is omitted. If `thread` is omitted, Home continues the latest thread or creates the first one. Completed turn responses include the thread and `turnId`. Use a prior `turnId` as `replyTo` within the same thread. A hosted preview's continuation is bound to the same thread selection and resolved thread.

Active standalone coding runs include a short `phase` in the run list when the runner has emitted a milestone. Detail events include a phase, summary and runner timestamp. The milestone stream uses predefined text.

Create a proposal with `tool`, `payload`, and optional `task` or `connection` ID. Set `preview` to true to obtain a draft without creating an approval. Creation persists the payload and returns an ID and hash. The UI polls run detail. Verification appears in `provider_ref` and `outcome`. A run that offers `can_reconcile` can be checked up to twice after background verification ends. The worker looks for the original receipt without repeating the write. If the action is still uncertain, check the original account before making another proposal.

Automatic approvals use the policy in effect during preparation and again when the action is queued. Before execution starts, queued actions check the current policy. Full-mode actions reserve one slot per external step across workflows and standalone runs for a rolling 24-hour limit. The local tier includes saving Gmail drafts. Approval provenance is recorded in the queued event.

Coding workflows prepared in Home or Activity use the current approval policy. An eligible workflow starts automatically under Full approval, subject to the existing checks and limits. Each step has a sealed repository snapshot, provider, model, prompt and bounded project context. When `dependsOn` is omitted on all steps, the workflow runs sequentially (`step N` after `step N-1`). Supplying `dependsOn` (1-based prerequisite step numbers) on coding steps constructs a bounded coding DAG: cycles are rejected at preparation/validation, independent ready steps execute concurrently within runner and per-checkout concurrency limits, dependent steps wait until all upstream prerequisites return matching `observed` receipts, and terminal failure, cancellation, or expiration propagates to cancel unstarted descendant steps. Cancelling an active workflow stops all queued/unstarted steps and active children cleanly. Home shows `reports_ready` after every report arrives. Applying suggested changes via `coding.apply` requires a separate manual review and enforces overlap protection across approval, dispatch, and runner checkout locks.

Cancelling a workflow stops its queued and unstarted steps. A step already in progress can still produce a receipt. If an external outcome remains uncertain, the workflow stays in `waiting`. A step with `can_check_after_cancel` can be checked using `POST /api/workflows/{id}/reconcile` with the original `hash` and `version`. This checks the reviewed provider account for the original outcome and leaves downstream steps cancelled. For external provider recovery, both run and workflow endpoints return HTTP 409 before reserving a check when the reviewed account, required scope, or selected destination is unavailable. Legacy actions without a recorded reviewed account require a manual provider check. The worker rechecks access before contacting the provider.

After a workflow approval expires, recovery can still verify changes already made. Unstarted steps, including staged filesystem changes that have yet to be applied, expire without writing. The workflow shows `partially_completed` when some results were verified and the remaining steps expired.

GitHub issue and comment approvals seal the repository and owner IDs alongside the reviewed name and account. If GitHub reports a rename before dispatch, prepare a fresh proposal under the new name. After a write with an uncertain outcome, receipt checks use the sealed repository ID. A same-owner rename is eligible when the current name is selected in Connections or the selected original name still redirects to the sealed repository. Continuum compares the redirect destination against the verified repository identity and keeps authenticated requests on its fixed GitHub API endpoints. The original approval, repository name and issue number remain in history. Older GitHub actions without pinned IDs require a manual receipt check or fresh review for an unstarted action.

## Project Markdown

An authorized Markdown source can declare `project: owner/repo` and `project_memory: decisions` or `project_memory: backlog` in frontmatter. Decision notes use top-level bullets under a Decisions or Execution decisions heading. Backlogs use top-level unchecked items, with blocker details read from the Dependencies/blockers line of an item marked Blocked. Backlog entries retain their original file evidence and appear separately from ready tasks.

## Tool capability matrix

Every registered tool (21 total) in `toolRegistry` (`backend/runs.go`) enforces typed payload validation, explicit destination/folder authorization, approval hashing, and post-write verification. Requests for tools outside this registry return HTTP 400 (`"Choose a supported tool or link a task"` / `"Choose supported Personal Actions tools"`); Home reports unsupported operations without substituting another action. `PUT /api/settings/approval` selects `ask` (manual all), `local` (auto-approves the 9 `Local` tools), or `full` (additionally auto-approves the 8 `Full` external tools up to 25 actions per rolling 24 hours; `settings.update` and `coding.apply` stay `Manual`; `browser.inspect` and `browser.submit` are gated loopback capabilities that are never auto-approved across `ask`/`local`/`full`). `coding.run` supports `codex`, `claude`, `auto` (pre-start fallback), and optional experimental read-only `grok` / `antigravity` adapters.

| Tool | Surface (`Home` / `Workflow` / `Run`) | Policy Tier | Read / Evidence | Prepare | Execute | Verify | Reverse |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `task.update` | Home (`run`), `POST /api/runs` | Local | `tasks` / Home `work` | Valid status + non-empty reason bound to task UUID | Update `tasks.status` + `task_events` | Transaction commit + verified run receipt | Re-propose `task.update` |
| `settings.update` | Home (`run`), `POST /api/runs` | Manual | Current `users.settings` | Safe fields only (never policy/model/monitoring) | Update `users.settings` in `applySettingsAction` | Read-back returned settings in outcome | Re-propose `settings.update` |
| `email.draft` | Home (`plan`), `Workflow`, `Run` | Local | Gmail sync, optional thread/message evidence | Recipient/subject/body + thread evidence match, `gmail.compose` | `POST /gmail/v1/users/me/drafts` | `GET .../drafts/{id}` checks `Message-ID` header | Delete draft in Gmail |
| `email.send` | Home (`run`), `Run` | Full | Gmail sync, optional thread/message evidence | Recipient/subject/body + thread evidence match, `gmail.send` | `POST /gmail/v1/users/me/messages/send` | `GET .../messages/{id}` checks `Message-ID` + `SENT` label, ingests receipt | Not reversible |
| `calendar.create` | Home (`plan`), `Workflow`, `Run` | Full | Calendar `agenda` + `freeBusy` | Calendar selection, timezone offsets, conflict check / free slot search | `POST .../events?sendUpdates=all` | `GET .../events/{id}` checks `continuum` tag + fields, ingests receipt | `calendar.delete` |
| `calendar.update` | Home (`plan`), `Workflow`, `Run` | Full | Calendar `agenda` + `events` lookup + `freeBusy` | Resolves unique active target, preserves omitted fields/duration, checks conflicts excluding self | `PATCH .../events/{eventId}?sendUpdates=all` | `GET .../events/{eventId}` checks `continuum` tag + updated fields, ingests receipt | Re-propose `calendar.update` |
| `calendar.delete` | Home (`plan`), `Workflow`, `Run` | Full | Calendar `agenda` + `events` lookup | Resolves unique active event by ID/title/window + calendar selection | `DELETE .../events/{eventId}?sendUpdates=all` | `GET .../events/{eventId}` (`cancelled` or `404`/`410` + writer access), ingests cancellation tombstone | `calendar.create` |
| `github.issue` | Home (`plan`), `Workflow`, `Run` | Full | GitHub sync + repository selection | Selected repo + non-empty title/body | `POST /repos/{repo}/issues` with action marker | `GET .../issues/{number}` + marker scan fallback, ingests receipt | `github.issue.update` (`status: "closed"`) |
| `github.issue.update` | Home (`plan`), `Workflow`, `Run` | Full | GitHub issue `GET` check | Selected repo, exact issue number, confirms target is an issue, resolves omitted fields | `PATCH /repos/{repo}/issues/{number}` | `GET .../issues/{number}` checks the reviewed issue number, title, body and state, ingests receipt & supersedes memories | Re-propose `github.issue.update` (`status: "open"`) |
| `github.comment` | Home (`run`), `Run` | Full | GitHub sync + coding run summary link | Selected repo + issue/PR number + non-empty body | `POST .../issues/{number}/comments` with marker | `GET .../issues/comments/{id}` + marker scan, ingests receipt | Edit/delete comment on GitHub |
| `coding.run` | Home (`plan`), `Workflow`, `Run` | Full | `coding` registry, repo allowlist, git `HEAD`, optional reviewed `sourceRunId` artifact | Sealed snapshot + verified `artifactDigest` (when consuming upstream), workspace policy, overlapping-run check | Spools signed task for runner | Runner `observed` receipt + SHA-256 `artifact` manifest ingested into `sources`/`memories` | Review/revert proposed diff manually |
| `coding.apply` | `Run` (`POST /api/runs`, `Prepare patch apply`) | Manual | Observed `coding.run` artifact manifest, `coding` registry `HEAD` | Sealed `sourceRunId`, `base`, `artifactDigest`, `artifactBytes`, `artifactFiles`; refuses base drift or tampered/omitted artifacts | Spools signed `apply` request for runner (`git apply --check -p2` + `git apply -p2`) | Verifies clean checkout, `HEAD == base`, `diffVerified`, symlink & file-set match; records verified outcome in `sources`/`memories` | `git apply -R` / revert in repository |
| `file.create` | Home (`plan`), `Workflow` | Local | Authorized folder (`filesAccess`), `read` | Non-existing text path, write grant, valid JSON if `.json` | Exclusive file create via sandboxed openat | Re-stat/read-back inode + version hash | Delete manually on disk |
| `file.edit` | Home (`plan`), `Workflow` | Local | `read` required in Home, `files` sync | Existing file, destructive grant, expected version + parent dir | Atomic write/replace of reviewed version | Re-stat/read-back version hash | `file.restore` |
| `file.replace` | Home (`plan`), `Workflow` | Local | `read` required in Home, `files` sync | Same as `file.edit` | Atomic replace | Re-stat/read-back version hash | `file.restore` |
| `file.rename` | Home (`plan`), `Workflow` | Local | `read` required in Home, `files` sync | Same-directory destination of same extension, unused target | Non-overwriting rename within directory | Re-stat destination + missing source | Reverse `file.rename` |
| `file.move` | Home (`plan`), `Workflow` | Local | `read` required in Home, `files` sync | Authorized destination folder, same extension, unused target | Non-overwriting move across authorized folders | Re-stat destination + missing source | Reverse `file.move` |
| `file.mkdir` | Home (`plan`), `Workflow` | Local | Authorized folder | Non-existing directory path without text extension | Directory create (`mkdirat`) | Re-stat directory | Remove empty directory manually |
| `file.restore` | `Workflow` (`restore` ID API/UI) | Local | Verified prior `file.*` run (<30d) | Current file version matches verified prior outcome | Atomic restore of `Previous` contents | Re-stat/read-back version hash | `file.restore` / `file.edit` |
| `browser.inspect` | Home (`browser_inspect`, read-only) | Gated read (never auto-approved) | Enabled `computer-use` policy, paired `browserAllowed` host/profile, verified isolated Chromium runtime, exact authorized loopback origin | Rechecks policy, emergency stop, host/profile, exact loopback origin, and `registry` readiness at dispatch | Spools `browser-inspect` to runner (`playwright-core`, isolated profile, SW/mutations/redirects/transfers blocked) | Redacted `observed` or `owner_takeover_required` receipt (`url`, `origin`, `title`, bounded text/fields/forms, `domHash`, `blockedRequests`, `takeoverRequired`) | Read-only (no side effects) |
| `browser.submit` | Home (`browser_submit`), sealed `POST /api/runs` | Manual gated write (never auto-approved) | Enabled `computer-use` policy with `allowWrites: true`, paired `browserAllowed` host/profile, verified isolated Chromium runtime, persisted `browser.inspect` receipt from same owner/origin/URL/host/profile/`policyVersion`/`domHash` | Rechecks policy, `allowWrites`, emergency stop, host/profile, `policyVersion`, observation binding, exact canonical SHA-256 `actionHash`, and expiry at approval and dispatch | Spools `browser-submit` to runner (`playwright-core`, single-shot `POST` gate, `maxRedirects: 0`, live `domHash` and unique visible enabled control checks) | Redacted `verified` receipt with post-submit read-back (`preDomHash`, `postDomHash`, `resultUrl`, `statusText`/`confirmation`, `readBackVerified`, `submittedFields`), `owner_takeover_required`, or `uncertain` | Not automatically reversible; inspect target fixture page |

Send observation feedback to `POST /api/proactive/suggestions/{id}` with the version from the surface that displayed it.

- To rate a Home card, send `{"decision":"useful","revision":"<feedback_revision>"}` using the card's `feedback_revision` from `GET /api/proactive/briefing`.
- To correct or clear a saved rating, send its `rating_revision` from `GET /api/proactive/feedback` as `ratingRevision`. For example, send `{"decision":"clear","ratingRevision":"<rating_revision>"}`.

Missing or outdated observation versions return HTTP 409. Reload the page or fetch the current record before trying again. A cleared observation can appear in Home while its evidence remains current.

A project export preserves source, memory, provenance and relationship references within its scope. Markdown includes the same structured snapshot. Its limits are 1,000 combined records and 1 MiB. Oversized exports return HTTP 413 and contain no partial download. Continuum does not restore workspaces from these snapshots.

## Shared project handoffs

On macOS, install the launcher once from the Continuum checkout.
```sh
python3 scripts/agent_launcher.py install
```

Open **Memory → Agent shared memory** and choose **Connect Codex** or **Connect Claude Code**. The launcher defaults to persistent MCP configuration and serves only the local Continuum web origin. Terminal launch remains available through the CLI. Install it again if the checkout, web port, or CLI paths change.

To connect without the launcher, use one of these commands from the Continuum checkout.

```sh
python3 scripts/agent_memory.py connect codex
python3 scripts/agent_memory.py connect claude-code
```

Continuum opens in your browser. Sign in if prompted, match the code shown in the terminal, and confirm access to all projects. The terminal launches the agent with its connection ready. Run the other command in a separate terminal to connect a second agent. Set `CONTINUUM_WEB_PORT` if your web app uses a port other than 3000.

A connected session reads project memory before its opening prompt and includes the command to contribute a handoff when the work is ready for another agent. Run `python3 scripts/agent_memory.py context` again to refresh that memory, using the path to this script if the session runs from another repository.

```sh
python3 scripts/agent_memory.py context
python3 scripts/agent_memory.py contribute <<'JSON'
{"project":"PROJECT_ID_FROM_CONTEXT","session":"example-codex-session","title":"Checklist review","summary":"Found one unchecked importer task.","artifacts":["work/checklist.md"],"tests":["Read checklist and compared it with Open Loops"],"remaining":"Test nested import fields."}
JSON
python3 scripts/agent_memory.py search 'importer'
```

The client uses the loopback API. Pass a session identifier with each contribution. Codex can also use `CODEX_THREAD_ID` when available. Workspace connections cover current and future projects in the signed-in account. The context command lists project IDs, and contributions must include the ID of the project they belong to. Use `search --project PROJECT_ID QUERY` to filter a search or `context --offset 100` to page through the project directory. Project-only tokens continue to support contributions without an explicit project ID. The grant determines which agent authored a contribution. Continuum keeps the first report when the same agent submits identical content again. Handoffs appear in the project timeline as agent reports.

Each grant expires after 30 days and can be rotated or revoked independently. Revocation preserves project history. The original Codex CLI, `CONTINUUM_CODEX_TOKEN`, and `/api/projects/{id}/codex-grant` remain supported. Cursor / Grok Build uses the `cursor` grant slug (`POST/DELETE /api/agent-grants/cursor`, `POST/DELETE /api/projects/{id}/agent-grants/cursor`) and MCP configuration. Antigravity shared-memory grant support remains pending.

For manual setup or revocation, open **Terminal setup and tokens** under **Agent shared memory**. Existing project-only grants can be managed in each project timeline. A manually issued token uses `CONTINUUM_AGENT_TOKEN` and `CONTINUUM_API_PORT`. Keep tokens out of prompts and repository files.
