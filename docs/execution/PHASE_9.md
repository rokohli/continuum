# Phase 9 provider feasibility

Documentation checked December 2, 2026. Continuum currently runs Codex and Claude through an isolated checkout export and a narrowly scoped inference gateway. The runner collects the actual patch, records usage events and marks interrupted outcomes uncertain. Provider routing and authenticated execution across the new adapters remain open.

| Provider | Documented interface | Accounting and boundary |
| --- | --- | --- |
| Codex | Headless JSONL, final schema, thread resume and App Server interruption. | Turn usage includes tokens. ChatGPT rate windows apply to the corresponding ChatGPT-managed account. Continuum uses an API key. [Headless mode](https://learn.chatgpt.com/docs/non-interactive-mode) · [App Server](https://learn.chatgpt.com/docs/app-server) |
| Claude Code | Print mode and Agent SDK support typed results, sessions, tool permissions and cancellation. | The SDK reports estimated cost. Resumed totals can include earlier spend. [Headless mode](https://code.claude.com/docs/en/headless) · [Usage and cost](https://code.claude.com/docs/en/agent-sdk/cost-tracking) |
| Cursor / Grok Build | Cursor became Grok Build on November 30. The current CLI supports headless streaming. The official local TypeScript SDK supplies typed run, cancellation and resume operations. | Token usage is available from SDK runs. Billed local usage is account-gated. Quotas remain unknown absent verified account data. [Announcement](https://forum.cursor.com/t/cursor-is-now-grok-build/179623) · [TypeScript SDK](https://docs.grok.com/build/agents-window/sdk/typescript) |
| Google Antigravity | Headless JSON and NDJSON, structured results and resume. Gemini API-key mode has a documented custom inference endpoint. | Token results are available. Interactive subscription quota and API-key billing are separate. The adapter must verify expected artifacts because a denied tool can still leave a successful process exit. [Headless CLI](https://antigravity.google/docs/cli/headless/) · [Authentication](https://antigravity.google/docs/install) · [Changelog](https://antigravity.google/docs/changelog) |

New live proposals bind approval to the exact commit and configured model. The runner publishes a short-lived registry with checkout commit IDs and configured capability declarations. The API mounts only the registry read-only. Older unpinned proposals need fresh approval. The runner rejects an unpinned request or a model change before exporting a workspace.

The approval integration test moved the registered commit after proposal and verified the pinned spool request. The runner smoke test advanced the real fixture HEAD after taking the snapshot and verified both isolated modes still read the original committed text. It also exercised unpinned and changed-model refusals. Provider authentication is distinct from local configuration.

Compare automatic routing to an explicit fixed provider. Fallback belongs before any possible changes and inside the provider and data scope the user approved. Interrupted execution remains uncertain until reconciled.

Antigravity is a candidate for the existing gateway boundary through its documented custom endpoint. Grok Build needs a verified credential and egress design. Keep provider credentials out of the work container. Validate pinned adapters on disposable repositories before offering them for approval. Live provider quality, quotas, cancellation, fallback and cost comparison remain unevaluated.

**Verified synthetic.** The existing runner smoke test passed writing inside the isolated Codex fixture, read-only enforcement inside the Claude fixture, independent diff collection, credential isolation, and preservation of the original checkout. The test supplies synthetic provider output.
