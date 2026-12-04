# Phase 9 provider feasibility

Documentation checked December 2, 2026. Phase 9 now has an approval-bound runner, opt-in selection between Codex and Claude Code, and experimental Grok Build and Google Antigravity adapters. Authenticated provider acceptance remains open.

| Provider | Documented interface | Accounting and boundary |
| --- | --- | --- |
| Codex | Headless JSONL, final schema, thread resume and App Server interruption. | Turn usage includes tokens. ChatGPT rate windows apply to the corresponding ChatGPT-managed account. Continuum uses an API key. [Headless mode](https://learn.chatgpt.com/docs/non-interactive-mode) · [App Server](https://learn.chatgpt.com/docs/app-server) |
| Claude Code | Print mode and Agent SDK support typed results, sessions, tool permissions and cancellation. | The SDK reports estimated cost. Resumed totals can include earlier spend. [Headless mode](https://code.claude.com/docs/en/headless) · [Usage and cost](https://code.claude.com/docs/en/agent-sdk/cost-tracking) |
| Cursor / Grok Build | Cursor became Grok Build on November 30. The current CLI supports headless streaming. The official local TypeScript SDK supplies typed run, cancellation and resume operations. | Token usage is available from SDK runs. Billed local usage is account-gated. Quotas remain unknown absent verified account data. [Announcement](https://forum.cursor.com/t/cursor-is-now-grok-build/179623) · [TypeScript SDK](https://docs.grok.com/build/agents-window/sdk/typescript) |
| Google Antigravity | Headless JSON and NDJSON, structured results and resume. Gemini API-key mode has a documented custom inference endpoint. | Token results are available. Interactive subscription quota and API-key billing are separate. The adapter must verify expected artifacts because a denied tool can still leave a successful process exit. [Headless CLI](https://antigravity.google/docs/cli/headless/) · [Authentication](https://antigravity.google/docs/install) · [Changelog](https://antigravity.google/docs/changelog) |

New live proposals bind approval to the exact commit and configured model. The runner publishes a short-lived registry with checkout commit IDs and configured capability declarations. The API mounts the registry read-only. Proposals missing either pin need fresh approval. The runner ignores Git replacement refs and checks the sealed model before exporting a workspace.

The approval integration test moved the registered commit after proposal and verified the pinned spool request. The runner smoke test advanced the real fixture HEAD after taking the snapshot and verified both isolated modes still read the original committed text. It also exercised unpinned and changed-model refusals. Provider authentication is distinct from local configuration.

## Routing and execution

Codex remains the default. Choose **Automatic with approved fallback** in Settings or while preparing a run to route between the configured Codex and Claude Code adapters. Continuum filters unsupported intents, preserves an explicit provider selection, and compares operational success rate, reported cost, total tokens and elapsed time in that order when each measure is available. The history is owner-scoped, model- and intent-specific, and limited to the latest 100 matching runs in 90 days. Each comparable provider needs at least three receipts. An observed result shows that the runner produced a report. It carries no independent claim about report quality.

Token totals count cached input once. Claude totals include its separately reported cache reads and writes. Routing skips token comparison when a contender has an incomplete receipt history. Token counts describe provider-reported resource use. Billing remains a separate measurement. [Codex usage events](https://learn.chatgpt.com/docs/non-interactive-mode) · [Claude usage and cost](https://code.claude.com/docs/en/agent-sdk/cost-tracking)

The review shows the chosen provider, model, exact base, optional pre-start fallback and at most two handoffs from that repository. Handoffs carry a source or run ID and can include the summary of a prior completed report. The worker uses the sealed payload. A configuration change can trigger the approved fallback before launch. Provider failures after launch require reconciliation. Continuum records the actual provider, model, elapsed time and reported usage. Unavailable costs and quotas remain unknown.

The runner handles up to two separate checkouts concurrently. It serializes jobs that resolve to the same checkout, including two allowlist names for one directory. Running cancellation requests wait for the host to confirm the sandbox stopped, and time out as uncertain. The original checkout stays outside the agent container.

## Experimental CLI adapters

Grok Build and Antigravity are manual, read-only review and triage options. Provision a versioned, verified Linux executable in a separate build context and use the corresponding `runner/grok.Dockerfile` or `runner/antigravity.Dockerfile` with `GROK_SHA256` or `AGY_SHA256`. The Dockerfiles accept a `BASE_IMAGE` argument for combining both verified executables. Point `CODING_IMAGE` to the derived image and set `CODING_EXPERIMENTAL_PROVIDERS` to `grok`, `antigravity`, or both. The worker and API remain unchanged when running the optional image.

Grok requires `XAI_API_KEY` and `CONTINUUM_GROK_MODEL`. Antigravity requires `GEMINI_API_KEY`, a CLI model slug in `CONTINUUM_ANTIGRAVITY_MODEL`, and the Gemini wire model in `CONTINUUM_GEMINI_MODEL`. The gateway receives the real keys and exposes fixed model-specific routes behind the runner’s isolated network. The work containers use dummy credentials. The adapters refuse executable workspace configuration from `.grok` and `.agents`, respectively. Their native vendor CLIs and authenticated service behavior remain unevaluated. [Grok settings](https://docs.grok.com/build/settings/reference) · [Antigravity hooks](https://antigravity.google/docs/hooks/)

## Acceptance

- **Verified synthetic.** Automatic routing selected an available provider in 7 of 7 constructed cases. Fixed Codex was available in 4. The suite covers capability, readiness, hypothetical known quota, receipt comparison and manual override.
- **Verified synthetic.** The API sealed the snapshot, provider and fallback. The scoped handoff excluded corrected links, other repositories, failed summaries and patch contents. The smoke test advanced fixture HEAD, configured a replacement ref, exercised pre-start fallback and post-start failure, verified reported usage, and confirmed cancellation and separate-checkout concurrency. The original checkout remained intact.
- **Verified synthetic.** Twelve adapter and gateway tests cover fixed hosts and models, credential placement, denied callbacks, read-only policies, bounded usage and request limits. A packaged dispatch smoke test used checksum-pinned fixture executables to exercise both Dockerfiles, the actual agent dispatcher, the local gateway, read-only mounts and verified report collection. It made no external inference requests.
- **Verified synthetic.** The final Go race suite with pgvector and vet passed. All 14 Chromium journeys, frontend and runner TypeScript, and the Linux web and runner image builds passed.
- **Dependency advisory.** The unchanged runner lockfile contains `cross-spawn@7.0.6` via the MCP SDK. The verified advisory applies to Windows batch-file execution and lists `7.1.0` as the fixed release. The runner image executes on Linux. Lockfile SHA-256 `e7da2dbfadd162687ae56e0257703c07d14c5fb7ccc04cd1969142d89bcf922a`. [GHSA-ghv9-86vm-4v8m](https://github.com/advisories/GHSA-ghv9-86vm-4v8m)

Authenticated Codex and Claude gateway runs, native Linux Grok and Antigravity runs and a live fixed-provider comparison remain open. The comparison needs comparable quality ratings, usage, pricing and any authorized quota signals. Parallel execution covers independently approved runs on separate checkouts. Composing multiple runs from one approval and resuming a provider session remain deferred.

## Follow-through candidate

`d9ffbf6` adds keyword-ranked same-repository handoffs, confirmed cancellation states and intact-or-omitted patch receipts. The dirty `codex/phase9-coding-sequences` worktree adds migration 021, two to six sealed sequential coding steps and a workflow cancellation path. The browser review passed with fixtures. Confirm terminal backend, vetted migration, build and worker cancellation tests before integration. Parallel workflow branches, verified patch/artifact dependencies, session reconciliation and authenticated provider tests remain open. [Handoff](HANDOFF.md)
