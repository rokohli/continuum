# Accelerated MVP status (historical baseline)

> **Historical note:** This table records the initial accelerated MVP baseline on local schema/ports at that time. For current `main` and installed release status (migrations `001.sql`–`039.sql`), see [execution status](execution/STATUS.md) and [the development backlog](../CONTINUUM_BACKLOG.md).

| Area | What works | Evidence and remaining work |
| --- | --- | --- |
| Local application | Next.js dashboard, Go API and worker, authenticated sessions, migrations, PostgreSQL and pgvector | The updated Compose stack built and ran locally. The web app serves port 3000 and this installation exposes API readiness on 8187. |
| Memory and Open Loops | Source-backed facts, corrections and search. Suggested tasks retain source evidence and can be reviewed before proposing actions. | A browser walkthrough indexed a temporary Markdown file and PDF, opened a file-backed task, approved a status change, and read the persisted result. Updating the file refreshed its evidence. |
| Files | Approved folder trees inside a read-only mount, pause and resume, periodic scans, reindexing, JSON and source-code indexing, PDF page citations and revocation | Playwright verified folder selection, PDF page citations, and revocation against the local API and worker. Database tests cover unchanged files, hidden files, outside symlinks, account isolation, and stale approvals. |
| Models | Ollama embeddings and optional Ollama AI-import extraction. Configurable OpenAI-compatible cloud inference with consent and budgets. | The installed `all-minilm` model enabled keyword-free retrieval. `qwen2.5:3b` processed a synthetic Claude summary. Cloud consent and budgeting passed against a protocol simulator. |
| AI memory import | ChatGPT and Claude history and memory formats, selection, provenance, review, correction, deletion, and resumable enrichment | Synthetic JSON archives and summaries exercised the workflow. Official exports from the user's accounts were unavailable for validation. [Import formats and limits](imports.md) |
| Approval and recovery | Durable proposals, payload hashes, expiring approval, worker leases, verification, and explicit uncertain outcomes | A real local task transition passed. An approved Gmail draft was created in a connected mailbox. A read-only recheck verified its receipt and contents after Gmail rewrote the Message-ID. Lost-response recovery was also exercised with a protocol simulator. |
| Gmail, GitHub and Calendar | OAuth, account and source selection, incremental sync, existing write adapters, and Gmail draft creation | Live Gmail connection, initial sync and draft creation were verified. Calendar connected and imported events. An approval-gated event without attendees was verified and indexed from the selected test calendar. GitHub connected and synced a test repository. An approved test issue was created, verified through GitHub, and indexed on the next sync. |
| Coding runner | Existing approval, delegation, patch and report surfaces | The accelerated MVP deferred runner expansion. The TypeScript check passed. |

## Remaining validation, in order

1. Exercise Gmail incremental sync after the initial import completes.
2. Test the supported export parsers on user-selected official ChatGPT and Claude exports. Keep cloud extraction off unless the user enables it for that import.

The connector supports up to 32 approved folder trees inside one read-only mount. PDF extraction requires embedded text. Gmail sync excludes drafts from Memory. Verified draft receipts remain visible in run history. Gmail backfill and other provider scans retain their documented bounds. [Local setup and provider permissions](../README.md)
