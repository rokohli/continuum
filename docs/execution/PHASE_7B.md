# Phase 7B project memory and portability

The existing Memory surface now exposes a compact project overview from indexed evidence. Explicit vault objectives link to their source. The related-entity view shows one hop through shared evidence with the referenced person or project type. The existing timeline shows decisions, status, activity and commitments. The Decisions and Sources views filter before pagination.

**Verified synthetic.** An older decision became visible on the first Decisions page behind 52 unrelated entries. Sources yielded 53 distinct evidence records across pages despite one source carrying two memories. The database checks verified objective and relationship provenance, including account boundaries. Chromium opened the imported project and decision, then downloaded and decoded its JSON export.

JSON and Markdown exports include active project memory, typed source and entity links, confidence, provenance, and decision references within the snapshot. The export fixture verifies correction and deletion, closed note and entity references, account isolation, and explicit refusal above the size limit. Note exports include explicit or same-folder links whose targets are in the project. Markdown includes a readable memory list and the structured data.

Exports are reference snapshots. Original source bodies, raw metadata, attachments, off-project note links, sessions, credentials, approvals and execution history are outside the snapshot. Authored titles and statements are included. Reimport and workspace restoration remain unimplemented.

The graph is a bounded one-hop view. Multi-hop exploration, relationship correction beyond existing project reassignment, and graph usability at larger scales remain unevaluated.

## Follow-through candidate

`d9ffbf6` adds paginated, multi-hop related entity navigation with filters and stale-answer clearing. Uncommitted migration 022 and UI work add explicit pan, evidence confidence and conflict indicators, and reversible decision conflict review. A focused DB suite passed before the final evidence metadata was added. The combined browser stack failed to reserve its port, so final browser and database evidence for this candidate remain pending. [Preserved worktree and recovery copy](HANDOFF.md)
