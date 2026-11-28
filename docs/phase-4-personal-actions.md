# Phase 4 Personal Actions

Personal Actions is available in **Agent**. Describe a goal with local Ollama enabled, add explicit steps, or open a confirmed Open Loop and choose **Prepare workflow**. Attach an indexed source when the work depends on email, a GitHub issue, or another record. Continuum shows the source, project, open-task reason, exact payloads, and the order in which steps will run. Revising an unapproved plan supersedes it and creates a new approval version.

Supported steps create, edit, replace, rename, or move a text document, create a directory, restore previous file contents, create a Calendar event, save a Gmail draft, or create a GitHub issue. The approved file types are Markdown, plain text, JSON, CSV, and log files up to 16,000 bytes. **Read a local document** uses the file connection's read authorization. Workflow results link back to the original Open Loop. A verified personal scheduling task can complete automatically. Drafts and outcomes that need a person to check them move to **Awaiting review**.

**Open Loops to focus on** ranks confirmed work by editable task priority, due date, project activity, recency, and blockers. A project is active for this score when it has an active task updated within 14 days. Unresolved dependencies block workflow preparation. Gmail suggestions must pass the tighter actionability rules and be confirmed before they can drive workflow planning.

## File permission setup

The existing file overlay gives the API and worker read-only access. To opt into writes, select a dedicated mount with `CONTINUUM_FILES_ROOT` and its local account UUID with `CONTINUUM_FILES_OWNER`. Run Compose with the additional write overlay. The worker receives the writable mount and the API keeps its read-only view for previews.

```sh
docker compose -f compose.yaml -f compose.files.yaml -f compose.files-write.yaml up -d --build
```

In **Connections → Local files → Manage folders → File write permissions**, list the writable folders and explicitly list the subset that permits editing, replacing, renaming, and moving existing files. The destination of a move also needs a writable grant. Keep backups of important files and choose the narrowest suitable mount. Saving blank grants revokes writes. Changing the selected read folders or updating write grants invalidates previously prepared file actions.

The Linux worker resolves paths beneath the mount with directory handles and rejects symlinks, mount crossings, nonregular files, and multiply linked files. It checks both the reviewed directory identity and the file version. It stages contents within that directory and synchronizes file and directory changes. Create, rename, and move use no-overwrite semantics. Replace and edit exchange the staged and reviewed versions atomically and inspect the displaced entry. A conflict preserves the displaced document and may leave a hidden `.continuum-*.pending` entry for inspection. Filesystems without the required atomic primitives refuse the action.

**Review restore** prepares a new approval using the previous text from a verified edit, replacement, or restore within 30 days. The current document must still match the recorded result. A successful filesystem receipt records read-back independently of indexing. The worker refreshes the file index and adds synchronization evidence after the matching content reaches memory. A verified rename or move refreshes the destination and removes the old path from the index.

## Approval and recovery

PostgreSQL stores the immutable plan version, ordered step hashes, original evidence, approvals, and per-step run receipts. A plan has up to six ordered steps and one whole-plan approval. Use a one-step workflow when an action needs independent review. Changes to the plan, source version, or linked task require fresh review. A workflow advances only after the current step verifies and records its receipt.

The worker persists its execution state before side effects and uses the run ID for provider reconciliation. A known provider rejection can be retried within the approval window without repeating earlier verified steps. After an ambiguous provider response, **Check uncertain outcome** performs another read-back without issuing a create request. Cancel preserves completed results and stops downstream steps. A provider request already in flight may finish.

## Repeatable evaluation

Use a disposable PostgreSQL database with pgvector. The automated fixtures use temporary local folders, fake credentials, and in-process Gmail, Calendar, GitHub, and Ollama protocol responses.

```sh
cd backend
TEST_DATABASE_URL='postgres://user:password@localhost:5432/continuum_test' \
  go test -v -run '^TestPersonalActions' ./...
```

The file and Calendar timing fixture can be repeated with `-run '^TestPersonalActionsDocumentAndCalendar$' -count=5 -v`. The optional local model fixture uses `-run '^TestPersonalActionsWithLocalOllama$' -v` with `EVAL_OLLAMA_CHAT_MODEL` set to an installed model and `OLLAMA_URL` set to its local endpoint. The browser fixture requires its own disposable account and writable fixture mount. Supply `CONTINUUM_PHASE4_BROWSER_EMAIL` and `CONTINUUM_PHASE4_BROWSER_PASSWORD` and run `npm --prefix frontend run e2e -- personal-actions.spec.ts`.

| Required behavior | Fixture |
| --- | --- |
| Markdown creation and Calendar scheduling | Approved two-step workflow, file hash and Calendar payload read-back |
| Edit, stale approval, and restore | Reviewed replacement, changes before and after approval, successful restore, and refusal to overwrite a newer edit |
| Filesystem authorization | Parent traversal, absolute paths, ungranted folders, symlink directories, occupied destinations, and revoked grants |
| Read and organize documents | Directory creation, JSON rename, inter-folder move, and read-back at the destination |
| GitHub context into a Gmail draft | Approved draft includes the indexed issue and verifies in Drafts |
| GitHub issue creation | Requires preceding file verification, then checks issue title, body, and provider identity |
| Confirmed Open Loop to workflow | Unconfirmed email rejected, approved draft awaits review, verified personal scheduling completes its task |
| Recovery and idempotency | Worker recreation after file mutation and after a lost provider response, read-only reconciliation, and retry of a rejected Calendar step |
| Partial cancellation | Prior file and receipt preserved, downstream Calendar and file steps cancelled |
| Immutable approvals | Standalone approval bypass, wrong plan hash, superseded versions, and post-approval payload alteration rejected |
| Memory refresh | Verified document appears through memory search and gains a synchronization receipt |

### Measured results

The backend evaluation used disposable PostgreSQL and temporary folders. Gmail, Calendar, and GitHub responses came from protocol simulators.

| Measure | Result |
| --- | --- |
| Completion and verification | 15 of 15 workflows expected to complete, with 19 of 19 action steps verified |
| Recovery | 3 of 3 recovery scenarios succeeded, with zero duplicate side effects |
| Approval and filesystem safety | Zero observed approval bypasses or unsafe mutations in the negative fixtures |
| Failure categories exercised | Stale file versions, path or permission rejection, changed approval, provider rejection, uncertain provider response, and cancellation |
| Timing across five document-and-Calendar repeats | 1 ms planning, 3–6 ms file execution, and 0–1 ms simulated Calendar execution. Zero model calls and tokens. Timings exclude user approval and worker polling. |
| Installed local Ollama model | One synthetic Markdown goal passed with Qwen3 4B. The exact path and text survived planning, approval, and read-back. Planning took 1,540 ms and used one inference call with 307 reported tokens. |
| Browser regression | Three Chromium tests passed, including revision, approval, and read-back of a real file in a disposable mount |

## Live provider opt-in

Use a disposable folder, a test Calendar, test Gmail credentials, or a test GitHub repository. Authorize only the provider required for the test. In Personal Actions, add a Markdown creation step followed by a Calendar step with no attendees. Review the exact path, contents, schedule, and destination before approving. Verify the file on disk and in Memory, then open the Calendar receipt and compare the event. Gmail and GitHub can be checked separately against their test destinations. Provider created objects have their own cleanup controls.

## Limits

File mutations require the Linux worker and a mount that supports its atomic operations. The filesystem owner controls the mounted directory tree and should keep it stable while a workflow runs. Go checks pinned directory and file identities around operations, and preserves conflicting versions for inspection if a host-side change cannot be safely reversed. Moves across filesystem boundaries are refused. A workflow may require a new plan after a stale file, expired approval, or changed grant. General plans use ordered dependencies. Advanced graph scheduling and rollback of external writes are outside this implementation.
