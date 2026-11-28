# Phase 5 Proactive Open Loops

This guide records Phase 5 behavior. See [Phase 6](phase-6-assistant.md) for the current Home and autonomy settings.

Open **Settings → Proactive monitoring** to opt in. Choose Gmail, GitHub, Google Calendar, local files, or confirmed Open Loops. Provider monitoring uses the existing account permissions and sync schedule. The monitor reads changed records from the local index on its own schedule. Select both **Confirmed Open Loops** and the originating provider to include confirmed provider tasks in task monitoring. Manually created Open Loops need only the Open Loops selection.

**Overview → Daily briefing** links to the source or task behind each suggestion. An overlapping meeting links to both events. Confirm an Open Loop, mark an observation useful, snooze for 24 hours, dismiss, or report a false positive. **Plan next action** opens the existing Personal Actions editor with the source attached and a starting point for an applicable action. The editor supports up to six ordered steps. Calendar proposals use an editable time before a known deadline when there is room. Personal Actions checks Calendar availability when preparing the proposal.

## Defaults and evidence

Monitoring, source access, automatic proposal preparation, and the in-app notification are off by default. Once enabled, the defaults are a 60-minute scan interval, at most three new suggestions per local day, a minimum rule confidence of 75 out of 100, and quiet hours from 9 p.m. to 8 a.m. in the workspace time zone. The cap counts suggestions already surfaced that day, including ones dismissed later. Quiet hours defer new suggestions, proposals, and notifications. The briefing can still display previous items.

The monitor consumes source change records in bounded batches. The initial scan and source changes can replay up to seven days of indexed changes. Gmail rules look for an explicit action request or first-person commitment in unquoted text, or a sent request that has gone at least two days without a reply. Dates are taken from explicit phrases in the action itself. GitHub requires a current open assignment or review request. Calendar looks for explicit deadline labels and upcoming timed overlaps in selected calendars. Local files can surface explicit TODO or BLOCKED lines as observations. Confirmed tasks surface when high priority, due within a week or overdue, blocked, or unchanged for at least a week. Imported AI conversations retain their existing historical review path.

Rule confidence is a threshold for surfacing evidence. It is an ordinal score. Provider-discovered work stays unconfirmed until user confirmation is recorded. Closed issues, completed tasks, revoked sources, changed evidence, and newer Gmail replies suppress stale suggestions. Stable keys keep duplicate threads and dismissed tasks from returning. Timed conflict detection uses indexed events with explicit offsets and a bounded overlap search. Calendar availability for an action is checked through the existing Personal Actions validation.

Optional Gmail preparation creates a neutral acknowledgment with the indexed recipient and thread, saved in the local approval queue for up to 24 hours. It uses no background model calls or provider writes. Preparing an edited or multi-step workflow uses the same Personal Actions engine. A user must approve the exact plan version and payload before execution. Confirmation of an Open Loop is a separate local action. The worker rechecks linked evidence before starting an approved step.

The private metrics in Settings count suggestions surfaced, accepted, dismissed, flagged as false positives, and duplicate candidates skipped. They also show inspected revisions, scans, mean scan latency, and account-wide Personal Actions approval, completion, and execution outcomes. They are stored with the account in PostgreSQL. These counts measure interaction and execution. Assessing real usefulness requires reviewing the actual evidence and proposals with the account owner.

## Local and simulated verification

Start the local Compose stack with `make dev` and check `/health/ready` on the API port from `.env`. The API and worker apply the embedded migrations. The web app uses the internal API service and is published on loopback. To exercise PostgreSQL without touching connected accounts, point the Go tests at a disposable PostgreSQL 17 database with pgvector.

```sh
cd backend
TEST_DATABASE_URL='postgres://user:password@localhost:5432/continuum_test' go test -v -run '^TestProactive' ./...
TEST_DATABASE_URL='postgres://user:password@localhost:5432/continuum_test' go test ./...
```

The Phase 5 tests cover new and unchanged data, duplicate mail, historical mail, closed GitHub issues, conflicting evidence, quiet hours, daily limits, rejection, snooze, account isolation, and the exact approval boundary. The Gmail fixture verifies read-back after approval through a protocol simulator. The Chromium fixture exercises opt-in, a real background scan of a synthetic Open Loop, evidence inspection, prefilled workflow editing, and visible feedback counts.

```sh
npm --prefix frontend run check
npm --prefix runner run check
npm --prefix frontend run e2e -- proactive.spec.ts
```

The local audit confirmed the API readiness check, web HTTP response, PostgreSQL and pgvector, local Qwen3 4B planning with a synthetic prompt, and an all-minilm synthetic embedding. The active workspace had inference off. The database-backed Go suite, Go vet, TypeScript checks, and standard frontend Docker production build passed. Six Chromium tests passed with disposable accounts, covering the briefing, Memory and Open Loops, imports, file indexing and revocation, and exact workflow approval with local file read-back. The automated provider tests use synthetic accounts, temporary files, and protocol simulators.

## Opt-in live validation

Every item below is pending explicit authorization for the named test account, calendar, repository, or folder. Use a disposable workspace or resources labeled with a unique token such as `Continuum Phase 5 test <run ID>`. Connect only the services in scope. Follow the repository's Gmail, Calendar, and GitHub OAuth setup and the Phase 4 file-write setup. Use the callback port configured for the installation. Keep tokens and credentials out of logs. [Provider setup](../README.md) · [File permissions and workflow receipts](phase-4-personal-actions.md)

| Test | Approval and read-back |
| --- | --- |
| Gmail draft | Use a test inbox with Gmail read and compose access. Index a test message using an approved fixture already in the inbox. Open the exact draft proposal, check recipient, subject, body, and thread. After explicit approval, compare the verified receipt with the item in Gmail Drafts. Drafts are excluded from Memory sync. |
| Calendar event | Select a dedicated test calendar. Review the exact title, start, end, time zone, and calendar. Leave attendees blank. After explicit approval, compare the event in Calendar with the receipt and verify it is indexed after sync. |
| GitHub issue | Use a private disposable repository with the GitHub App installed and Issues write permission. Review the exact title, body, and repository. After explicit approval, compare the issue in the repository with the receipt and verify the indexed issue after sync. |
| Local file create and edit | Choose an empty approved fixture folder. Enable the file-write overlay and grant create and edit access to that folder. Review each exact path and content change. After explicit approval, check the contents on disk, the verified receipt, and the indexed document after sync. |
| Two-service workflow | Review a two-step workflow that creates a file in the fixture folder and adds an attendee-free event to the test calendar. After whole-plan approval, verify the file step precedes the event step and both receipts and sync records match. |

Record the workflow ID, approved version, receipt states, and sync evidence for each approved test. For a failed step, use the workflow's receipt and recovery controls. Obtain explicit approval for cleanup that deletes provider or filesystem resources.
