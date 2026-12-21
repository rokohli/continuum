# Phase 7B project memory and portability

The existing Memory surface now exposes a compact project overview from indexed evidence. Explicit vault objectives link to their source. The related-entity view shows shared evidence, relationship type and recorded source time for people, projects and repositories. The existing timeline shows decisions, status, activity and commitments. The Decisions and Sources views filter before pagination.

## Index Continuum’s project notes

Use the [sibling-folder Compose example](../../compose.files-local.example.yaml) or an existing configuration that mounts each folder separately under `/local-files`. Add `-f compose.files-project.yaml` last. The override mounts the repository backlog and execution decisions as read-only files for the API and worker. Docker needs to create the `continuum-project` mountpoints, so this layout requires `/local-files` itself to be free of a read-only bind mount.

In **Settings → Connections and data → Local files**, add `continuum-project` alongside the folders you already index. If you approved the entire mounted folder, it already includes `continuum-project` after the mount is active. Use **Check for file changes** to refresh the index.

The two files declare `project: rokohli/continuum` and opt in to the [Project Markdown format](../api.md#project-markdown). Project Memory cites the original indexed sections for decisions, explicit blockers, and unchecked backlog entries. The backlog entries remain source evidence.

**Verified synthetic.** An older decision became visible on the first Decisions page behind 52 unrelated entries. Sources yielded 53 distinct evidence records across pages despite one source carrying two memories. The database checks verified objective and relationship provenance, including account boundaries. Chromium opened the imported project and decision, then downloaded and decoded its JSON export.

JSON and Markdown exports include active project memory, typed source and entity links, confidence, provenance, and decision references within the snapshot. The export fixture verifies correction and deletion, closed note and entity references, account isolation, and explicit refusal above the size limit. Note exports include explicit or same-folder links whose targets are in the project. Markdown includes a readable memory list and the structured data.

Exports are reference snapshots. Original source bodies, raw metadata, attachments, off-project note links, sessions, credentials, approvals and execution history are outside the snapshot. Authored titles and statements are included. Reimport and workspace restoration remain unimplemented.

Each related entity can become the root for another hop, including people. The view preserves the relationship path, supports keyboard traversal, zoom and pan, and pages 12 results at a time after filtering. A connection shows the linked source, its date when known, the confidence of a stored memory from that source, and whether that source contains an unresolved decision. Database fixtures verified stable pagination, evidence relationships, confirmed associations and account isolation.

An owner can review competing decisions, confirm one and restore the conflict later. Migration 022 records owner adjudication independently of source revision history. The review checks current membership before saving. Superseded evidence remains available in the timeline and carries its resolution in project-scoped agent context and search. Home excludes those exact decision statements from newly planned checklists and checks the decision state before approval and execution. The database fixture verifies retrieval, undo, malformed and foreign choices, and preservation of revision lineage.

Performance on large owner collections and workspace restoration remain open.
