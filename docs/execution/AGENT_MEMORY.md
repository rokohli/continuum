# Codex shared memory acceptance

The existing bearer grant, contribution store and auditing stay in place. Context views exclude Gmail- and Calendar-derived tasks and require eligible, visible project sources for evidence-based task association. Owners can still share a manual task by assigning it to the project.

**Verified live with synthetic data.** On December 2, 2026 two independent authenticated Codex model sessions used a fresh local Continuum API and PostgreSQL with pgvector. A project-scoped writer found zero handoffs, created one handoff with HTTP 201, then exited. A separate reader retrieved one handoff with HTTP 200 and reported its unique marker, the `agent_reported` state, and the outstanding work. The reader prompt omitted the marker.

**Verified synthetic.** Separate Python client processes checked the persisted source identity across a replay and a Claude-scoped grant. Revoking the Codex grant stopped its reads while the Claude-scoped client retained access. The current PostgreSQL fixture also covers owner and project isolation, personally sourced task filtering, wrong-project access, expiry, attribution and unverified contribution states.

The two Codex sessions made three calls to Continuum. Their runtime reported 161,162 input tokens, including 123,008 cached, and 278 output tokens. Billing was not evaluated. These totals include Codex session overhead. A Claude Code model session remains unevaluated.

A project token now selects full project context and source search without an explicit project ID. Scoped reads include decision resolution and owner confirmation when available. An optional `CONTINUUM_AGENT_SESSION` label is recorded with the read scope and returned record IDs. Codex can supply its thread ID automatically. Audit records omit query text and source excerpts.

Use a disposable project token and run the existing `scripts/agent_memory.py` client with `contribute`, then `search` from another process. Keep the token in the environment or a private connection file. A synthetic contribution body is `{"session":"fixture-writer","title":"Pagination handoff","summary":"The second page has a test fixture.","artifacts":["backend/example_test.go"],"tests":["go test ./..."],"remaining":"Verify the empty page."}`.
