# Continuum execution roadmap

The first cycle started at `85fa738` with Home execution and Codex shared memory. The owner later authorized Phases 7–9. For the next session, start with [the exact worktree and ordered verification plan](HANDOFF.md). The milestones below describe dependency and acceptance criteria. The installed stack remains on migration 019.

| Milestone | Depends on | Acceptance |
| --- | --- | --- |
| Home and Phase 6A baseline | Existing workflows, jobs, source indexing | Home preserves the intended destination through review. Approval binds the exact payload. Verified receipts distinguish completion, partial completion and recovery. File sync diagnosis preserves the observation settings and feedback. |
| Codex shared memory | Existing project links, agent grants and source store | Independent processes can contribute and retrieve the same persisted handoff. Scope, revocation, replay and agent attribution are checked. |
| 6B Prioritization | Healthy source sync and reproducible observation baseline | Compare contextual order to baseline on labeled observations in shadow mode. Report precision, recall, noise, latency and resources. |
| 6C Preparation | 6B and durable Personal Actions | Prepare a private evidence-backed workflow once. Stale evidence invalidates it. External changes still require exact approval. |
| 6D Adaptation | 6C and existing observation feedback | Explicit feedback changes future proposals where warranted. Owners can correct or reverse it. An ignored item has no negative label. |
| 7A Onboarding and vaults | Existing provider authorization and file mounts | A fresh account reaches usable synced context and can recover or revoke each connection. An approved vault indexes through the file connector, preserves normal Markdown, and resolves unambiguous wikilinks and backlinks without reading unapproved files. |
| 7B Memory exploration and portability | Sources, project relationships and 7A document references | A bounded project page joins objectives, state, decisions, blockers, commitments, activity and evidence. Graph, search and timeline lead to the original evidence. Markdown and JSON exports preserve provenance and relationships with explicit restoration limits. |
| 7C Unified experience | 7A, 7B and Home | Browser journeys cover Home, Projects, Memory, Activity and Settings, including direct navigation to evidence and actions, keyboard use and mobile layouts. |
| 8 Personalization | 6D and 7B | Correctable learning from explicit feedback and evidence-backed relationships improves relevance against a fixed baseline. Source facts retain their original provenance. |
| 9 Coding orchestration | Shared memory, bounded execution, documented provider capabilities and Phase 8 context | Compare routing to a fixed provider. Verify cancellation, isolation, handoffs, safe fallback and accounting with explicit unknown quotas. |

The lead owns schema changes, integration and acceptance. The first three independent read-only workstreams cover Home routing and approval, agent grants and retrieval, and file sync and trial health. Parallel writers require disjoint files and isolated worktrees. Provider documentation research can run independently before orchestration contracts are chosen.

Run integration against disposable data first. Record live verification separately and keep the installed observation trial and its feedback intact. Run the relevant backend, browser, permission and recovery gates before committing an accepted milestone.

## December 2 supplemental scope and subsequent implementation

- The file connector already chunks Markdown, extracts explicit project labels and preserves source paths, versions and citations. `c274eed` added bounded frontmatter, wikilinks, backlinks and attachment references during existing scans. Resolution stays within indexed sources on the same authorized connection. Preserve original text and receipts. Prefer changed files or an explicit reindex to an automatic corpus-wide backfill.
- The database already has owner-scoped entities, source-to-entity relationships with exclusion overrides, historical decisions, source provenance and editable preferences. The project timeline already includes linked evidence, status statements, decisions, handoffs and commitments. Build outward from this projection and the existing Memory surface. Apply decision and source filters before pagination. Add a relationship schema only where an evidence-backed relation cannot be represented by what exists.
- A portable export is a local account download with versioned IDs and relation references. It needs consistency, privacy and integrity checks. Markdown can remain independently readable. Restoring credentials, live provider bindings or workflow approval state is outside memory reimport unless explicitly implemented and validated.
- The trial collects explicit ratings, and the initial ranker can be compared in shadow. Build inspection and correction before using those labels for learning. Compare learned ranking to the same candidate baseline and keep personal preferences distinct from source facts by provenance.
- The new work extends the plan after the Home and Codex deliverables. Independent work can advance against disposable fixtures while live trial activation and live provider approvals remain owner-controlled. Phase 9 still requires verified provider isolation, cancellation, accounting and a fixed-provider comparison.

The next integration order is Phase 7B dirty verification, committed Phase 7A and Phase 8 integration, then completing and integrating the dirty Phase 9 linear workflow branch. Verify fresh and upgraded databases through migrations 021 and 022 and full product fixtures before any rollout review.
