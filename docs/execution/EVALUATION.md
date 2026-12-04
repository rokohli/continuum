# Cross-phase evaluation

The initial checkout was `85fa738`. Historical evidence is in [Phase 5.5](../phase-5.5-acceptance.md) and [Phase 6A](../phase-6a-observation.md). The December 2 verification reused the same labeled fixtures in disposable databases and synthetic browser accounts.

| Slice | Evidence |
| --- | --- |
| Phase 6A trial | Eight of eight expected observations surfaced. Five scans inspected 22 revisions and 916 title and body bytes, averaged 3.8 ms and took at most 8 ms in a race-detector run. Replay and lease recovery did not publish another observation. Model use was zero. |
| Unchanged file scan | Three iterations on 500 synthetic files averaged 17.9 ms, with 4.9 MB of allocations per scan. This is allocation volume and a short benchmark, not resident or sustained memory use. |
| Retrieval | Lexical retrieval without resolution found 62 of 70 labeled passages at five results. Installed all-minilm hybrid retrieval with project resolution found 70 of 70, with p95 35.1 ms, 50 embeddings and 700 embedding tokens across the 50-query set. |
| Local answer model | Installed Qwen3 4B returned 30 of 30 expected positive outcomes, 15 of 15 abstentions, 5 of 5 conflicts and 70 of 70 labeled citations. Ten calls across 50 queries used 2,473 input and 365 output tokens. Request p95 was 1.14 seconds. The expanded no-model corpus retains two known gaps around distant paraphrase and implicit confirmation. |
| Local planning | Qwen3 4B produced one verified synthetic file workflow in 1.76 seconds of planning, one call and 307 reported tokens. The project-review provider simulator produced one verified file edit and one Calendar read-back. |
| Shared memory | Real authenticated Codex sessions transferred one synthetic handoff across independent processes. See [agent memory acceptance](AGENT_MEMORY.md). |
| Final Chromium suite | All 14 journeys passed on a disposable stack in 1.6 minutes. Coverage included a writable fixture, exact Home review, file revocation, vault links and backlinks, restored observation ratings, a project download and browser Back preserving the Home conversation. |
| Final build and backend | The integrated Go race suite with pgvector took 111.7 seconds. Go vet, formatting, frontend and runner TypeScript, the standard Linux production web build, three Python launcher cases and the isolated runner smoke checks passed. |
| Phase 9 routing | Automatic selection found an eligible provider for 7 of 7 constructed cases, compared with 4 for fixed Codex. The API and Docker fixtures verified approval binding, pre-start fallback, post-launch failure handling, cancellation, repository isolation and reported usage. These cases measure route availability and semantics. Live provider quality, cost and latency comparisons remain open. |
| Phase 9 regression | The Go race suite took 104.4 seconds with disposable pgvector. All 14 Chromium journeys passed in 1.5 minutes. The 12 adapter and gateway tests, packaged two-adapter fixture, three Python launcher tests, TypeScript, Go vet and Linux production builds passed. |

Current live file health was measured read-only. Live authorization flows, real provider writes from this Home revision, sustained trial CPU and memory, user relevance ratings, and provider billing remain unevaluated.

## December 3 follow-through

The installed stack verified the exact DecisionCore checklist and Test 1 Calendar workflow. Separate disposable suites verified one-click Google connection, first-run navigation and Memory correction at the follow-through baseline. Candidate artifacts and their verification limits are listed in [the handoff](HANDOFF.md). A pre-metadata Phase 7B database suite passed. Its final tree and dirty Phase 9 backend remain pending verification. A Phase 9 browser fixture passed coding review with intercepted runner-facing responses. No owner-rated uplift or authenticated multi-provider comparison is established.
