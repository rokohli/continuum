# Architecture

The Next.js client proxies same-origin requests to Go. Go API and worker processes share one PostgreSQL schema and run transactional, versioned migrations. The optional host runner dispatches coding work into per-run Docker sandboxes.

```mermaid
flowchart LR
  Web[Next.js] --> API[Go API]
  API --> DB[(PostgreSQL and pgvector)]
  DB --> Worker[Go worker]
  Worker --> Providers[Gmail, GitHub and Calendar]
  Worker --> Files[Authorized read-only folder]
  Worker --> Ollama[Optional Ollama]
  Worker --> Spool[Private spool]
  Spool --> Runner[Host runner]
  Runner --> Sandbox[Per-run Docker sandbox]
  Sandbox --> Gateway[Inference gateway]
```

## Ingestion and retrieval

Connections own encrypted credentials, scope information, source selections, and durable cursors. A sync adapter produces bounded batches. Source changes, derivation, and cursor advance share one transaction. Failed polls back off. Gmail uses mailbox history with resumable bounded backfill. Calendar stores per-calendar sync tokens and replaces the affected cache on HTTP 410. GitHub uses conditional metadata requests, an overlapping update watermark, and explicit repository selection. Direct REST transport makes provider protocol tests independent of client libraries. [Gmail synchronization](https://developers.google.com/workspace/gmail/api/guides/sync) · [Calendar synchronization](https://developers.google.com/workspace/calendar/api/guides/sync)

Local folder scans compare content hashes and update source sections and their checkpoint together. A separate worker job drains pending Ollama embeddings in bounded batches. Sources have a stable connection-scoped ID and content hash. Derived memory records include a source, confidence, provenance, and extractor version. User corrections supersede automatic extraction. Explicit provider IDs or addresses identify entities. Search blends PostgreSQL full-text rank, vector similarity for a matching model and dimension, kind and time filters, and recency. Real semantic vectors use Ollama. Demo vectors are deterministic.

Task candidates use provider metadata and explicit language patterns. Thread IDs and issue identifiers deduplicate evidence. Candidates stay suggested unless a lifecycle signal or the user changes the state. An action receipt and achievement of the linked task remain distinct.

## Approval and recovery

A stored proposal contains the reviewed payload, SHA-256 hash, and expiry. Approval checks ownership and hash, then enqueues a job in the same transaction. Workers lease jobs with `FOR UPDATE SKIP LOCKED`. They record intent before external writes. Recovery from executing state only reads the provider. Gmail uses an RFC Message-ID and reads saved drafts back by receipt or message identity. Calendar uses a generated event ID and private marker. GitHub uses a hidden marker. Verification is bounded and yields a receipt or explicit uncertainty. A crash before first contact can also result in uncertainty.

The host runner exports the committed base into a scratch branch and snapshot, uses either SDK, and compares the resulting trees in a fresh network-disabled container. Agent output is observational evidence. Coding results stay open for human review.

## Remaining breadth

Live OAuth and external writes require user-managed credentials. Live coding sessions require separate model credentials. Richer temporal relationships and extraction, automated planning across prerequisites, provider session continuation, and published PR workflows remain incomplete. The runner needs an operator-approved image with any project-specific test dependencies.
