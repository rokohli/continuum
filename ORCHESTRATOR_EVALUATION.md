# Agent Orchestrator Runtime Evaluation

**Date:** 2026-12-10 · **Objective:** Adopt, extend, fork, or reject open-source agent orchestrators for autonomous, backlog-driven engineering while keeping Continuum (Go + PostgreSQL + pgvector) as the authoritative project memory and intelligence layer.

This report records a point-in-time evaluation. Candidate recommendations are proposals. Adoption remains subject to the evaluation gates in [the Continuum backlog](CONTINUUM_BACKLOG.md).

---

## 1. Executive Summary & Verdicts

**None of the originally listed five repositories satisfies the complete backlog-to-verified-merge lifecycle out of the box.** Extending the search to the wider open-source ecosystem surfaced **[`vnovick/itervox`](https://github.com/vnovick/itervox)** (`2e20ae1`, Go `1.26.11`, Apache-2.0), which fills the exact gap between `oh-my-symphony` (Markdown DAG scheduling, missing GitHub PR loop) and `OrchestratorInc/agent-orchestrator` (Go + GitHub PR review/CI/merge loop, too monolithic and missing backlog DAGs).

| Repository | Language / Stack | License | Commit Evaluated | Verdict | Primary Rationale |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **[vnovick/itervox](https://github.com/vnovick/itervox)** *(Ecosystem Discovery)* | Go 1.26.11 / React / atomicfs JSON | Apache-2.0 | `2e20ae1` | **Extend** *(New Top Recommendation)* | Go-native (`chi/v5`) Symphony runtime combining Markdown `blocked_by` DAG issues, worktrees, Codex/Claude/Cursor + `custom` JSONL protocol, OS sandboxing (`sandbox-exec`/`bwrap`/`landlock`), tamper-resistant `referee` verification, rate-limit backend switching, AND GitHub PR/CI/review/merge event automations (`pr_opened`, `pr_check_completed`, `pr_review_submitted`, `pr_synchronized`, `pr_mergeable_changed`, `pr_merged`, `merge-bot` + `merge_pr`). Needs an `agy` adapter, `CONTINUUM_BACKLOG.md` sync, and Continuum MCP/PostgreSQL bridge (~1–2 weeks). |
| **[cskwork/oh-my-symphony](https://github.com/cskwork/oh-my-symphony)** | Python 3.12+ / SQLite WAL / aiohttp | Apache-2.0 | `10b4ecc` | **Extend** *(Best Python Fallback)* | Smallest reliable runtime with Markdown board + `blocked_by` DAG scheduling, SQLite crash-safe leases, git worktree isolation, host-executed `verify:` gates, auto-continuation, and local `--no-ff` merge. Needs a `CONTINUUM_BACKLOG.md` sync adapter, Cursor backend, and automated GitHub PR review/CI/merge loop (~2–3 weeks). |
| **[OrchestratorInc/agent-orchestrator](https://github.com/OrchestratorInc/agent-orchestrator)** | Go 1.27.4 / TS / Electron / SQLite | Apache-2.0 | `9a56cfe` | **Reject full adoption / Selective Fork** | Go-native and implements strong GitHub PR review, CI-failure nudge, comment remediation, SHA-guarded merge, and Codex/Claude/Cursor/Agy adapters, plus usage-limit account handoffs. Too monolithic (~3,981 Go + ~4,383 TS/TSX files, 310 SQLite migrations, Electron app) and lacks Markdown backlog ingestion, DAG scheduling, task-to-task continuation, and anti-tamper host verification. |
| **[Enderfga/claw-orchestrator](https://github.com/Enderfga/claw-orchestrator)** | TypeScript / Node 22+ / JSON files | MIT | `ee1ab46` | **Reject as orchestrator / Borrow verification & failover patterns** | Best-in-class multi-engine CLI runtime (Codex, Claude, Cursor, Agy, ACP, A2A), cross-provider usage-limit failover, budget caps (`maxBudgetUsd`), and anti-tamper `verify/` runner (canary tests + source test-ref scan). Zero Markdown backlog ingestion and zero GitHub PR/CI/merge automation. |
| **[Augani/agent-orchestrator](https://github.com/Augani/agent-orchestrator)** | Python 3 / JSON files (Codex plugin) | MIT | `8d9b897` | **Reject** | Lightweight Codex-driven coordinator with clean CLI profiles (`agy`, `codex-cli`, `claude-code`, `cursor` + `cursor-guard` hook) and compact `plan-checkpoint`, but no git worktree provisioning, no GitHub/PR/merge automation, no backlog DAG, and no autonomous daemon loop. |
| **[jchristn/Armada](https://github.com/jchristn/Armada)** | C# (.NET) / React / SQLite & PostgreSQL | MIT | `c2b530b` | **Reject** | Feature-rich .NET server with PostgreSQL support, bare-repo git worktree docks, `gh pr create`, read-only GitHub PR/Actions polling, and `DefinitionOfDoneGate`. Massive C#/.NET footprint incompatible with Go embedding, no Markdown backlog ingestion, and no automated post-PR comment remediation loop. |

**Recommended Strategy:**
1. **Primary Recommendation (~1–2 weeks):** **Extend `vnovick/itervox`** (Go `chi/v5`, Apache-2.0) as Continuum's execution runtime—wired to Continuum via [scripts/continuum_mcp.py](scripts/continuum_mcp.py) / `/api/agent-memory`, adding an `agy` backend (or `backend: custom` wrapper) and a `CONTINUUM_BACKLOG.md` → `.itervox/issues/*.md` sync adapter while disabling or bridging `itervox`'s own memory store so Continuum's PostgreSQL/pgvector remains the single source of truth.
2. **Smallest Non-Go Alternative (~2–3 weeks):** **Extend `cskwork/oh-my-symphony`** if a minimal Python sidecar is preferred over `itervox`.
3. **Pure Continuum Go Backend Option (~4–6 weeks):** Selectively fork/port Go packages from `vnovick/itervox` (`internal/prwatch`, `internal/referee`, `internal/orchestrator/automation_pr_events.go`) and `OrchestratorInc/agent-orchestrator` (`internal/adapters/agent/agy`, `internal/lifecycle/reactions.go`) directly into Continuum's Go backend + PostgreSQL schema.

---

## 2. Evaluation Baseline & Methodology

- **Continuum Architecture Inspected:**
  - Product directive and constraints: [docs/PRODUCT_VISION.md](docs/PRODUCT_VISION.md), [AGENTS.md](AGENTS.md), [docs/architecture.md](docs/architecture.md), [CONTINUUM_BACKLOG.md](CONTINUUM_BACKLOG.md).
  - Backend & runner integration points: Go 1.25 + PostgreSQL + pgvector (`backend/go.mod`, 27 SQL migrations `001.sql`–`027.sql`), scoped agent memory API ([backend/agent_memory.go](backend/agent_memory.go)), coding spool & routing ([backend/coding.go](backend/coding.go), [backend/coding_routing.go](backend/coding_routing.go)), isolated runner ([runner/host.mjs](runner/host.mjs)), and stdio MCP bridge ([scripts/continuum_mcp.py](scripts/continuum_mcp.py)).
  - Continuum explicitly mandates: *"Reuse Go/PostgreSQL/pgvector, Home, Personal Actions, existing owner-scoped source/decision contracts and runner. No second orchestrator or memory database."* ([CONTINUUM_BACKLOG.md](CONTINUUM_BACKLOG.md#L12)).
- **Host Toolchain Used for Hands-On Evaluation:**
  - Available: `git` 2.50.1, `gh` 2.86.0, `node` v22.19.0, `npm` 10.9.3, `python3` 3.12.7, `uv` 0.12.0, `codex` 0.174.0, `claude` 2.1.332, `agy` 1.5.14, `docker` 29.9.2.
  - Unavailable on host (explicit blockers): `dotnet` SDK (blocks building/testing `jchristn/Armada`), `go` toolchain (blocks building/testing `OrchestratorInc/agent-orchestrator` and `vnovick/itervox`).
- **Safety Boundaries:** All candidate repositories were cloned and executed strictly in isolated scratch directories (`scratch/eval-repos/` and `scratch/eval-repos-extra/`) against disposable local git repositories (`scratch/smoke-repo/`, `scratch/smoke-symphony/`, `scratch/smoke-claw/`). Neither Continuum nor Sift was modified, no real PRs were opened or merged, and no credentials were exposed.

---

## 3. Comparative Capability Matrix

Legend: **Implemented** = verified in source (and executed where toolchain exists) · **Partial** = core primitives exist, missing end-to-end automation or one sub-capability · **Unsupported** = absent in inspected source.

| Capability | `jchristn/Armada` | `Augani/agent-orchestrator` | `Enderfga/claw-orchestrator` | `cskwork/oh-my-symphony` | `OrchestratorInc/agent-orchestrator` | `vnovick/itervox` *(Discovery)* |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Codex Integration** | **Implemented** (`CodexRuntime.cs`: `codex exec` + `--json`) | **Implemented** (`codex exec --sandbox workspace-write --json`) | **Implemented** (`persistent-codex-session.ts`, `codex-app-client.ts`, `codex-quota.ts`) | **Implemented** (`backends/codex.py`: `codex app-server` JSON-RPC v2) | **Implemented** (`adapters/agent/codex`, `chatdriver/codexappserver`) | **Implemented** (`internal/agent/codex.go`: `codex exec --json` + `resume`) |
| **Claude Code Integration** | **Implemented** (`ClaudeCodeRuntime.cs`) | **Implemented** (`claude -p --permission-mode acceptEdits --output-format stream-json`) | **Implemented** (`persistent-session.ts` + `claude-accounts.ts`) | **Implemented** (`backends/claude_code.py`) | **Implemented** (`adapters/agent/claudecode`, `chatdriver/claudeacp`) | **Implemented** (`internal/agent/claude.go`) |
| **Cursor Integration** | **Implemented** (`CursorRuntime.cs`: `cursor-agent -p --output-format text`, no resume) | **Implemented** (`cursor-agent --print --sandbox enabled` + `cursor-guard` hook) | **Implemented** (`persistent-cursor-session.ts` + `.cursor/cli.json` deny guard) | **Partial** (custom `agent.profiles` only; no built-in Cursor adapter) | **Implemented** (`adapters/agent/cursor`, `chatdriver/cursoracp`, isolated profile dir) | **Implemented** (`internal/agent/cursor.go`: `cursor-agent -p --output-format stream-json --resume`) |
| **Antigravity (`agy`) Integration** | **Implemented** (`AntigravityCommandBuilder.cs`: `agy --output-format stream-json --print <arg>`) | **Implemented** (`agy --print --input-format stream-json --output-format stream-json --sandbox`) | **Implemented** (`persistent-agy-session.ts`: `--conversation` continuity, `agy-quota.ts`, `agy-goal-session.ts`) | **Partial** (`backends/agy.py` via `PlainCliBackend`: plain text `agy --print`, no stream-json) | **Implemented** (`adapters/agent/agy`, `chatdriver/agyacp`, SQLite/hook tracking) | **Partial** (no built-in `agy` runner; supported via `backend: custom` JSONL `ITERVOX_AGENT_PROTOCOL=1`) |
| **Markdown Backlog Ingestion** | **Unsupported** (DB `Objective` records / GitHub Issue import only) | **Partial** (parses `- [ ]` checklist inside Codex-authored plan MD only) | **Unsupported** (JSON `WorkflowSpec` graphs only) | **Implemented** (`trackers/file.py`: YAML-frontmatter `*.md` tickets; not single-file `CONTINUUM_BACKLOG.md`) | **Unsupported** (GitHub/GitLab tracker adapters only; no Markdown backlog parser) | **Implemented** (`internal/tracker/local/file.go`: YAML-frontmatter `*.md` issues + `tasks.go` hybrid local tasks; not monolithic `CONTINUUM_BACKLOG.md`) |
| **Dependency-Aware Scheduling** | **Partial** (`Mission.DependsOnMissionId` stage chains; `ArchitectPlanParser` rejects `dependsOn`) | **Partial** (`--depends-on <job_id>` at launch; blocks until review accepted) | **Implemented** (Workflow kernel DAG `conditions.ts` / `engine.ts`; not backlog-driven) | **Implemented** (`blocked_by` frontmatter + body refs, cycle check, topological dispatch in `dispatch.py`) | **Unsupported** (Session/PR stack ordering only; no backlog task DAG) | **Implemented** (`blocked_by` frontmatter, `internal/depsanalysis/`, `blockers_resolved` automation) |
| **Persistent Lifecycle, History & Crash Recovery** | **Implemented** (SQLite/PostgreSQL, `AdmiralRecoveryPhases.cs`, BlackBox diagnostics) | **Implemented** (JSON state files + `plan-checkpoint` + file locks) | **Implemented** (`kernel/store.ts`: immutable `spec.json` + atomic `run.json` + `events.jsonl` replay) | **Implemented** (SQLite WAL `run_registry.py` leases + crash/interrupt recovery; **verified hands-on**) | **Implemented** (SQLite + goose + CDC `change_log` + detached chat hosts + `review` reaper) | **Implemented** (`persist_ledger.go` atomicfs coalesced ledgers, `reconcile.go`, `--resume`, stall detection) |
| **Independent Evidence-Based Validation** | **Implemented** (`DefinitionOfDoneGate.cs` host build/test + 3-lens `JudgeContract.cs`) | **Partial** (`record-review` requires `--test` string, but coordinator runs tests manually) | **Implemented** (`verify/runner.ts`, `protected-tests.ts`, `tamper.ts` canary + source scan; **verified hands-on**) | **Implemented** (`workflow/verify.py`: host-run lane `verify:` commands, rewinds on non-zero; **verified hands-on**) | **Partial** (GitHub CI checks + LLM reviewer agent; no host-side anti-tamper test gate) | **Implemented** (`internal/referee/`: `lanes`, `audit`, `envcheck`, `diff`, `pin`, Ed25519-signed `run`/`verify`) |
| **Git Worktrees, Commits & PR Creation** | **Implemented** (`GitWorktreeProvisioner.cs`, `GitService.CreatePullRequestAsync`) | **Unsupported** (reads `git status`/`diff` only; no worktree or PR creation) | **Partial** (`swarm-git.ts` + `isolation.test.ts` worktree/merge; no PR creation) | **Implemented** (`symphony/<ID>` worktrees, `auto_commit`, local `--no-ff` merge; `gh pr create` is manual UI route only) | **Implemented** (`gitworktree/workspace.go`, `claim_pr.go`; worker runs `gh pr create`) | **Implemented** (`internal/workspace/{worktree,bare,commit,pr,restack}.go`, PR detection/creation) |
| **Automated PR Review → Comment → Fix → CI → Merge** | **Partial** (`GitHubIntegrationService` reads PR reviews/comments/checks; `gh pr merge --auto`; no post-PR remediation loop) | **Unsupported** | **Unsupported** | **Partial** (local `auto_merge.py` + manual UI `POST /api/v1/git/pr`; no automated PR review/comment/CI/merge loop) | **Partial / Strongest of original 5** (`autoreview` triggers `codex` reviewer; `lifecycle/reactions.go` nudges on CI fail, unresolved comments, `CHANGES_REQUESTED`, conflicts; SHA-guarded `MergePullRequest` is manual/API-triggered) | **Implemented** (`automation_pr_events.go` for `pr_opened`, `pr_check_completed`, `pr_review_submitted`, `pr_synchronized`, `pr_mergeable_changed`, `pr_merged`; `prwatch`; `merge-bot` + `merge_pr` action with CI/guardrail/second-opinion checks) |
| **Auto-Continuation to Next Backlog Task** | **Partial** (Voyage dispatches queued dependent missions) | **Partial** (relies on Codex native `create_goal` / `plan-checkpoint`) | **Partial** (`goal` node loops on one objective, not a multi-task backlog) | **Implemented** (continuous poll loop dispatches newly unblocked tickets; **verified hands-on**) | **Unsupported** (session terminates on PR merge; no next-ticket backlog loop) | **Implemented** (continuous Symphony poll/dispatch loop + `blockers_resolved` + `pr_merged` automations) |
| **Cross-Provider Handoffs, Quotas & Budgets** | **Implemented** (Captain tier/escalation routing + `ProviderResetParser.cs`) | **Implemented** (pool exhaustion → feedback → pre-approved Terra fallback; `--max-budget-usd` for Claude) | **Implemented** (`failover.ts`, `claude-accounts.ts`, `codex/agy-quota.ts`, `budget.ts` `maxBudgetUsd`) | **Partial** (per-lane/per-ticket `agent_kind` routing + turn/retry budgets; no quota failover) | **Implemented** (`account_handoff.go` multi-account failover + `provider-switch` + `nativetransfer`) | **Implemented** (`automation_rate_limited.go`, `backend_health.go`, `backend_switch_notice.go`, `ratelimit_gate.go`, `session_cost.go`) |
| **Extensibility (API/CLI/MCP/ACP/Plugins)** | REST, CLI, WebSocket, MCP server, Harbor remote host | CLI, Python adapters JSON, loopback Web UI | CLI, TS SDK, MCP (`clawo-mcp`), ACP (`clawo-acp`), A2A, OpenAI HTTP, OpenClaw plugin | CLI, TUI, aiohttp REST (`/api/v1/*`), Web UI, `agent.profiles` (text/ACP), optional packages | CLI (`ao`), chi REST/SSE/WS, MCP (`ao-mcp`), ACP (`coder/acp-go-sdk`), webhooks/cron | CLI (`itervox`), chi REST/UI, `internal/mcpserver` (scoped viewer/operator), webhooks, `custom` JSONL protocol, standalone `referee` |
| **Continuum Go / PG / pgvector Fit** | **Low** (C# .NET monolith; has PG driver but separate DB schema) | **Low** (Python Codex plugin; JSON state) | **Medium-Low** (TS/Node sidecar via MCP; JSON state) | **Medium-High** (Clean Python sidecar via `continuum_mcp.py`; SQLite internal state) | **Medium** (Go 1.27 + `chi` + `mcp-go-sdk`; SQLite/sqlc only, no PG; massive codebase to strip) | **High** (Go 1.26 + `chi/v5`; clean modular packages; atomicfs JSON state easy to bridge/replace with PG) |

---

## 4. Source-Level Deep Dives

### 4.1 `jchristn/Armada` (`c2b530b`)
- **Architecture:** Multi-project .NET solution (`src/Armada.Core`, `src/Armada.Runtimes`, `src/Armada.Server`, `src/Armada.Helm`, `src/Armada.Harbor`, `src/Armada.Tui`, `src/Armada.Dashboard`, `src/Armada.Mobile`, `src/Armada.VSCode`).
- **Agents & Runtimes:** `AgentRuntimeEnum.cs` supports `ClaudeCode`, `Codex`, `Gemini`, `Cursor`, `Mux`, `OpenCode`, `ApiEndpoint`, `Custom`, `Pi`, and `Antigravity`.
  - `AntigravityCommandBuilder.cs` invokes `agy --output-format stream-json [--dangerously-skip-permissions] [--model M] [--effort E] --print <prompt>` (prompt passed as CLI argument).
  - `CursorRuntime.cs` invokes `cursor-agent -p [--model M] [--force] --output-format text` via stdin with `SupportsResume => false`.
  - `CodexRuntime.cs` invokes `codex exec` (`SupportsResume => false`).
- **Backlog, Dependencies & Persistence:**
  - `DatabaseDriverFactory.cs` switches between `SqliteDatabaseDriver` and `PostgresqlDatabaseDriver` (`src/Armada.Core/Database/Postgresql/PostgresqlDatabaseDriver.cs`).
  - `docs/BACKLOG.md` describes `Objective` records managed via React Dashboard/TUI/REST or imported via `GitHubIntegrationService.ImportObjectiveAsync`. There is **no Markdown backlog file parser**.
  - `MissionHandoffService.cs` gates pending pipeline missions on `DependsOnMissionId`, while `ArchitectPlanParser.cs` explicitly rejects `dependsOn` in Architect `armada-plan` JSON blocks (per design decision D-026).
- **Verification, Git & GitHub:**
  - `DefinitionOfDoneGate.cs` runs host-serialized (`SemaphoreSlim(1,1)`) build and test commands inside the mission worktree (`EvaluateAsync` / `EvaluateOnHostAsync`). `JudgeContract.cs` enforces a 3-lens (`Correctness`, `Blast Radius`, `Source Fidelity`) review structure with concrete `Affected Case` citations.
  - `GitService.cs` creates PRs (`CreatePullRequestAsync` via `gh pr create`), enables auto-merge (`EnableAutoMergeAsync` via `gh pr merge --auto`), and checks merge status (`IsPrMergedAsync`).
  - `GitHubIntegrationService.cs` is **pull-based/read-only** for PR reviews, comments, checks, and GitHub Actions sync (`EnumerateMissionPullRequestReviewsAsync`, `EnumerateMissionPullRequestCommentsAsync`, `EnumerateMissionPullRequestChecksAsync`). There is **no automated loop** that invokes Codex review on a GitHub PR, fetches review comments back into the worker for remediation, re-reviews, and merges.
- **Security & Unresolved Issues:** `SECURITY.md` and `docs/SECURITY_REVIEW.md` document PBKDF2-HMAC-SHA256 auth, mission-scoped MCP tokens (F-36), and open finding **O-20** (loopback MCP `Mcp.AllowUnauthenticatedLoopback` defaults `true`, allowing local processes to act as default tenant admin).
- **Test Coverage:** `Test.Automated`, `Test.Nunit`, `Test.Xunit`, `Test.Smoke` exist in `src/`, **unexecuted** here because `.NET` (`dotnet`) is not installed.

### 4.2 `Augani/agent-orchestrator` (`8d9b897`)
- **Architecture:** Compact Codex CLI plugin (`plugins/agent-orchestrator/scripts/cli_agent_job.py` ~4,297 lines, `dashboard_server.py`, `cursor-guard/hooks/deny-subagents.py`, `SKILL.md`).
- **Agents & Safety Controls:**
  - `BUILTIN_PROFILES` in `cli_agent_job.py` supports `antigravity` (`agy --print --input-format stream-json --output-format stream-json --sandbox --print-timeout 120m`), `codex-cli` (`codex exec --sandbox workspace-write --add-dir {channel_dir} --ephemeral --json -`), `claude-code` (`claude -p --permission-mode acceptEdits --output-format stream-json`), `cursor` (`cursor-agent --print --output-format stream-json --sandbox enabled --plugin-dir {plugin_root}/cursor-guard`), plus `devin`, `grok`, `gemini`, `opencode`, `kimi-code`, `deepseek-harness`, and custom argv adapters (`~/.config/agent-orchestrator/agents.json` with `ALLOWED_PLACEHOLDERS` check).
  - `cursor-guard/hooks/deny-subagents.py` intercepts `subagentStart` to prevent hidden nested subagents.
  - Enforces `--allow-path`, `--deny-path`, `--max-changed-files`, clean-workspace checks, one-writer locks, and fail-closed cost/quality routes (`cost-first`, `quality-first`, `maximum-quality`, `economy-first`) with `record-review` requiring `--test` evidence.
- **Critical Gaps:**
  - **No git worktree creation/management:** Despite `workspace_mode: "worktree"` in preferences, `cli_agent_job.py` only runs `git rev-parse` and `git diff --stat`; the coordinator or user must create worktrees manually.
  - **No GitHub/PR/CI/merge automation:** Zero `gh` or GitHub API support.
  - **No standalone backlog/daemon loop:** `create-plan` only parses `- [ ]` checklists from Codex-authored plan files; continuation relies on Codex's interactive `create_goal`/`get_goal` and `plan-checkpoint`.
  - **Hardcoded model names** (`gpt-5.6-terra`, `gpt-5.6-luna`, `gpt-5.6-sol`, `gpt-6-astra`) in `AUTO_EXECUTOR_CANDIDATES`.
- **Security:** Loopback-only (`127.0.0.1`) dashboard with random per-server bearer/fragment token, CSP, origin checks, and `flock` record locking.

### 4.3 `Enderfga/claw-orchestrator` (`ee1ab46`)
- **Architecture:** Mature TypeScript / Node 22+ runtime (`src/`) exposing CLI (`clawo`), MCP server (`clawo-mcp`), ACP agent (`clawo-acp`), A2A 1.0 server (`src/a2a/`), OpenAI-compatible `/v1/chat/completions`, TS SDK (`SessionManager`), and OpenClaw plugin.
- **Agents & Multi-Engine Capabilities:**
  - `persistent-agy-session.ts` wraps `agy --output-format stream-json` with `--conversation <id>` multi-turn continuity, real token usage parsing, `--print-timeout`, `agy-quota.ts`, and `agy-goal-session.ts`.
  - `persistent-cursor-session.ts` wraps `cursor-agent` and implements **verified read-only enforcement** via temporary `.cursor/cli.json` deny rules (`Write(**)`, `Edit(**)`, `Shell(**)`), documenting empirically that Cursor's `--mode plan` does not block file writes.
  - `persistent-codex-session.ts`, `persistent-codex-app-session.ts`, `persistent-session.ts` (Claude), `persistent-acp-session.ts`, `persistent-a2a-session.ts`.
- **Verification Plane (`src/verify/`):**
  - `runner.ts` (`runContract`), `contract.ts`, `protected-tests.ts` (`snapshotTests`, `checkProtectedTests`), `tamper.ts` (`runCanaryCheck`, `checkSourceTestRefs`), `metric.ts`, `evidence.ts`.
  - Runs caller-declared checks (`command`, `http`, `screenshot`, `diff_policy`, `file`, `metric`) with `mustFailOnBase` vacuity checks, canary test-runner tampering checks (injects a guaranteed-failing canary test into a temp copy), and diff scans for newly added test-env references (`VITEST`, `PYTEST_CURRENT_TEST`, etc.).
- **Durability, Handoffs & Budgets:**
  - `kernel/store.ts` stores immutable `spec.json` + atomically renamed `run.json` + append-only `events.jsonl` replay for crash recovery under `~/.claw-orchestrator/wf/<runId>/`.
  - `failover.ts` + `claude-accounts.ts` + `usage-limit.ts` automatically move sessions/goals to `fallbackEngines` or rotate Claude accounts on usage limits while checking `fallbackEnginesToolsProblem` so tool-denial boundaries are preserved.
  - `budget.ts` enforces `maxBudgetUsd` across delegation trees.
- **Critical Gaps:**
  - **Zero GitHub / PR / CI / merge lifecycle:** `swarm-git.ts` creates/merges local worktrees for swarms, and `fromPr` is merely a passthrough flag for Claude (`types.ts:651`); there is no PR creation, PR review comment retrieval, CI polling, or GitHub merge.
  - **Zero Markdown backlog ingestion or dependency backlog scheduler:** Orchestrates JSON `WorkflowSpec` graphs (`agent`, `goal`, `fanout`, `council`, `verifier`, `human_gate`, `router`, `map`, `swarm`), not project Markdown backlogs.
  - **JSON-file storage only**; Node.js/TypeScript stack cannot be directly embedded in Go.

### 4.4 `cskwork/oh-my-symphony` (`10b4ecc`)
- **Architecture:** Clean, modular Python 3.12+ orchestrator forked from OpenAI's Symphony (`src/symphony/`), with optional distributions under `packages/{pm,chat,release}`.
- **Markdown Backlog & Dependency Scheduling:**
  - `trackers/file.py` scans `kanban/*.md` Markdown tickets with YAML frontmatter (`id`, `title`, `state`, `priority`, `labels`, `blocked_by`) and `ticket_markdown.parse_body_dependency_ids`, validates DAGs against cycles and dangling blockers (`trackers/validate.py`), and dispatches unblocked tickets in `orchestrator/dispatch.py`. Linear and Jira trackers also exist.
  - `factory/sync.py` idempotently syncs structured Wayfinder ticket specs into the file board with SHA-256 markers (`<!-- symphony-factory-source: ... -->`).
  - *Gap:* Does not directly ingest a single monolithic checklist file like Continuum's `CONTINUUM_BACKLOG.md` without an adapter generating/syncing `kanban/*.md`.
- **Agents:**
  - `backends/__init__.py` (`build_backend`) supports built-in `codex` (`codex app-server` JSON-RPC v2 in `backends/codex.py`), `claude` (`backends/claude_code.py`), `agy` (`backends/agy.py` via `PlainCliBackend` text mode—lacks stream-json `--conversation` resume), `gemini`, `kiro`, `opencode`, `pi`, `prime_agent`, `acp` (`backends/acp.py`), plus declarative `agent.profiles` (`format: text` or `acp`) in `WORKFLOW.md`.
  - *Gap:* No built-in Cursor backend (requires `agent.profiles` or a dedicated `cursor.py` with `.cursor/cli.json` guard).
- **Persistence, Worktrees & Verification:**
  - `orchestrator/run_registry.py` holds SQLite (WAL) dispatch leases (`acquire_run`), attempt history, continuation checkpoints, and stale-lease expiration across crashes/restarts.
  - `scripts/symphony-setup-worktree.sh` / `workspace.py` isolates every ticket in its own `git worktree` on `symphony/<ID>`.
  - `workflow/verify.py` executes host-side `verify.commands` whenever a ticket transitions forward across lanes; non-zero exit rewinds the ticket and appends `## Verify Failure` with stdout/stderr tails.
  - `utils/auto_merge.py` runs `auto_merge_on_done_best_effort` (`--no-ff` merge onto target branch with excluded-path guards, dirty-host checks, and optional `push_target`).
- **Critical Gaps:**
  - **No automated GitHub PR lifecycle:** `utils/git_ops.py` (`create_pull_request` via `gh pr create`) is wired only to manual web UI route `POST /api/v1/git/pr` (`webapi/git_routes.py`), not to the autonomous orchestrator loop. There is no automated PR creation, Codex PR review invocation, GitHub review comment retrieval/remediation, CI check gating, GitHub PR merge, or post-merge verification.
  - **No usage-limit cross-provider failover:** Supports per-lane/per-ticket routing and retry backoff, but not automatic mid-run provider/account failover on quota exhaustion.
- **Security:** Token-gated HTTP API (`webapi/security.py`), `git_sandbox.py` writable-root scoping (`$SYMPHONY_GIT_WRITABLE_ROOTS`), diagnostic redaction (`redact_text`), and `approval_policy.py`.

### 4.5 `OrchestratorInc/agent-orchestrator` (`9a56cfe`)
- **Architecture:** Large Go 1.27.4 + TypeScript/React/Electron + SQLite (`modernc.org/sqlite`, `goose`, `sqlc`, 310 SQLite migrations) desktop/daemon platform (`backend/`, `frontend/`, `packages/`).
- **Agents:** Deepest agent coverage evaluated (30+ harnesses). Dedicated adapters & chat drivers for **Codex** (`adapters/agent/codex` + `chatdriver/codexappserver` + `codexops`), **Claude Code** (`adapters/agent/claudecode` + `chatdriver/claudeacp`), **Cursor** (`adapters/agent/cursor` + `chatdriver/cursoracp` with isolated `cursorDataDir`), and **Antigravity** (`adapters/agent/agy` + `chatdriver/agyacp` + SQLite conversation probing). Detached persistent chat hosts survive daemon/UI restarts; `service/chat/account_handoff.go` rotates accounts on usage limits and auto-resumes failed turns; `provider-switch` + `nativetransfer/` hand off sessions across providers.
- **GitHub PR Review, Remediation & Merge Lifecycle:**
  - Workers create PRs in `gitworktree` worktrees via `gh pr create`, tracked automatically via `domain/pr_command.go` (`claim_pr.go`) or branch polling (`observe/scm/observer.go`).
  - `autoreview/coordinator.go` automatically triggers a read-only reviewer session (e.g. `adapters/reviewer/codex` running `codex --sandbox read-only`) on the PR head SHA after the worker goes idle (`DefaultIdleThreshold = 1m`).
  - `lifecycle/reactions.go` (`ApplyPRObservation`) queues independent, deduplicated nudges back to the worker when:
    1. CI checks fail (`domain.CIFailing`),
    2. Unresolved PR review comments exist (with live `dropResolvedThreads` re-read before sending, capped at `reviewMaxNudge = 3`),
    3. Reviews request changes (`domain.ReviewChangesRequest`), or
    4. Merge conflicts appear (`domain.MergeConflicting`, with `rearmMergeConflict`).
  - `adapters/scm/github/merge_action.go` (`MergePullRequest`) and `service/pr/action_service.go` (`readyToMerge`) enforce head-SHA compare-and-swap, CI passing, review approval, no unresolved human comments, and merge-queue support (`merge_queue.go`).
  - `reactions.go` tears down the session once PRs merge and the worker quiesces (`TerminateOnPRMerge`).
- **Critical Gaps & Trade-offs:**
  - **Not small or lightweight:** ~3,981 Go files and ~4,383 TS/TSX files across backend, Electron desktop, mobile bridge, browser/CUA runtime, and Cloud client.
  - **No Markdown backlog ingestion or dependency-aware task queue:** `adapters/tracker/` only wraps GitHub/GitLab issues; there is no Markdown backlog parser, no task-dependency DAG, and no automatic continuation to the next backlog item after a PR merges.
  - **PR creation & merge require glue/triggers:** Workers must run `gh pr create` via prompt instructions, and `MergePullRequest` is an explicit HTTP/UI/CLI action rather than an autonomous merge-and-post-merge-verify state machine.
  - **No independent host-side anti-tamper test verification:** Relies on GitHub CI + LLM reviewer rather than an immutable local `verify:` / canary gate.
  - **SQLite-only persistence:** Heavily coupled to SQLite triggers (`change_log` CDC) and `sqlc`-generated SQLite queries; no PostgreSQL support.

### 4.6 `vnovick/itervox` (`2e20ae1`, Ecosystem Discovery)
- **Architecture:** Single-binary Go `1.26.11` daemon (`cmd/itervox`, `internal/`, `chi/v5` REST server + React dashboard, 1,801 `.go` files, 963 `*_test.go` files) implementing the OpenAI Symphony and Orchestrated Coding specs.
- **Agents & Sandboxing:**
  - Built-in runners: `internal/agent/codex.go` (`codex exec --json` + `exec resume`), `internal/agent/claude.go`, `internal/agent/cursor.go` (`cursor-agent -p --output-format stream-json --resume <id> --force --trust`), `internal/agent/opencode.go`, `internal/agent/omp.go`, and `internal/agent/custom.go` (`ITERVOX_AGENT_PROTOCOL=1` JSONL protocol supporting `session`, `usage`, `rate_limit`, `input_required`, `done`, `failed`).
  - OS-level process sandboxing (`internal/agent/isolation_sandboxexec.go` for macOS `sandbox-exec`, `isolation_bwrap.go` + `isolation_landlock_linux.go` for Linux, plus `internal/egress`).
  - *Gap:* No built-in Antigravity (`agy`) Go runner yet; requires either a thin wrapper using `backend: custom` or adding `internal/agent/agy.go`.
- **Markdown Backlog, Dependencies & Crash Recovery:**
  - `internal/tracker/local/file.go` parses Markdown files with YAML frontmatter (`state`, `priority`, `labels`, `blocked_by`, `branch`, `## Comments`), and `internal/tracker/local/tasks.go` joins local `TASK-*` files with GitHub/Linear trackers (`WithTasks`).
  - `internal/depsanalysis/` runs incremental dependency inference and pairs with `blockers_resolved` automations.
  - `internal/orchestrator/persist_ledger.go` writes dirty-checked, coalesced, crash-consistent JSON ledgers via `atomicfs`, paired with `reconcile.go`, `--resume`, and stall recovery.
- **Independent Verification (`internal/referee/`) & GitHub PR → Review → CI → Merge Loop:**
  - `internal/referee/` (`lanes`, `audit`, `envcheck`, `diff`, `pin`, Ed25519-signed `run`/`verify`) ensures an agent cannot weaken CI checks or tamper with test configuration.
  - `internal/workspace/` (`worktree.go`, `bare.go`, `commit.go`, `pr.go`, `restack.go`, `safety.go`) isolates branches and PRs.
  - `internal/orchestrator/automation_pr_events.go`, `automation_pr_merged.go`, and `internal/prwatch/` (`client.go`, `review.go`, `watcher.go`, `webhook.go`) react to `pr_opened`, `pr_check_completed`, `pr_synchronized`, `pr_review_submitted`, `pr_mergeable_changed`, and `pr_merged`.
  - Built-in `merge-bot` profile + `POST /api/v1/agent-actions/{identifier}/merge_pr` (`internal/server/merge_pr.go`, `internal/guardrails/lanes.go`) enforces required checks (`gh pr checks --required`), block labels, head-SHA matching (`gh pr merge --match-head-commit`), and `second_opinion` reviewer quorum on guarded files.
- **Rate Limits, Security & Continuum Fit:**
  - `internal/orchestrator/automation_rate_limited.go`, `backend_health.go`, and `backend_switch_notice.go` handle rate-limit detection and backend switching (`MultiRunner` in `internal/agent/multi.go`).
  - Bearer token scopes (`viewer`, `operator`, admin bootstrap token in `internal/server/auth.go`), scoped `internal/mcpserver/tools.go`.
  - *Gaps for Continuum:* Needs an `agy` runner, a `CONTINUUM_BACKLOG.md` → `.itervox/issues/*.md` sync adapter, and bridging `internal/memory` / `internal/knowledge` to Continuum's PostgreSQL/pgvector `/api/agent-memory` so Continuum stays authoritative.

### 4.7 Additional Ecosystem Candidates Screened
- **[`mikeyobrien/ralph-orchestrator`](https://github.com/mikeyobrien/ralph-orchestrator)** (`ae9b696`, Rust, MIT): Hat-based autonomous loop with task `blocked_by` CLI (`crates/ralph-cli/src/task_cli.rs`), worktrees, and backpressure gates, but Rust stack and lacks `itervox`'s full GitHub PR/CI/review/merge event engine.
- **[`dlorenc/multiclaude`](https://github.com/dlorenc/multiclaude)** (`dfad1a5`, Go): Lightweight tmux + git worktree + `gh` merge-queue daemon ("Brownian ratchet"), but Claude-Code-centric, tmux-dependent, no Markdown backlog DAG, and inactive since Jan 2026.
- **[`gastownhall/gastown`](https://github.com/gastownhall/gastown)** (`94cc822`, Go, MIT): 1,232 Go files using Mayor/Polecat/Witness/Refinery swarm roles and Beads/Dolt; high operational complexity for a single-user local-first platform.
- **[`jayminwest/overstory`](https://github.com/jayminwest/overstory)** (`ff38f3f`, TypeScript, MIT): Explicitly archived/unmaintained (`docs: mark overstory as no longer maintained / archived`).

---

## 5. Hands-On Smoke Test & Automated Suite Results

| Candidate | Automated Tests Run | Hands-On Smoke Test Against Disposable Repo | Observed Outcome / Blocker |
| :--- | :--- | :--- | :--- |
| **`Augani/agent-orchestrator`** | `python3 -m unittest discover -s plugins/agent-orchestrator/tests -v` → **39 passed, 0 failed** (35.55s) | `choices --json` (detected `agy`, `claude`, `codex`, `cursor-agent`) → `create-plan` → `validate-task` → `launch` (custom `smoke-mock`) → `wait` → `record-review` (`--test "unittest: passed"`) → `plan-checkpoint` against `scratch/smoke-repo` | **Passed.** Confirmed clean-checkout guard (correctly refused launch on untracked `__pycache__`), durable JSON state, and `plan-checkpoint` transitioning to `complete: true`. |
| **`cskwork/oh-my-symphony`** | `pytest tests/test_tracker_file.py tests/test_orchestrator_reconcile.py tests/test_auto_merge.py tests/test_git_sandbox.py tests/test_verify_commands.py tests/test_verify_integration.py tests/test_agent_profiles.py -q` → **199 passed** (49.74s) | `symphony board init` → `board new TASK-1` & `TASK-2 --blocked-by TASK-1` → `board graph` → `doctor ./WORKFLOW.md --run-verify` → live headless `symphony ./WORKFLOW.md` with `smoke-mock` across two runs (including `SIGTERM` mid-`TASK-1` recovery) | **Passed.** Verified dependency graph, `verify:` command execution (`exit_code=0`, 74ms), crash recovery from SQLite WAL (`TASK-1` resumed after `shutdown_interrupted`), isolated `symphony/TASK-1` & `symphony/TASK-2` worktrees, dependency gating (`TASK-2` waited for `TASK-1`), and `--no-ff` auto-merge onto `main` (`app.py` gained `sub` and `mul`). Noted UX quirk: `agent.kind: mock` is rejected by `WORKFLOW.md` validation; a `format: text` custom profile is required for local mock runs. |
| **`Enderfga/claw-orchestrator`** | `npx vitest run src/__tests__/verify/ src/__tests__/kernel/engine.test.ts src/__tests__/kernel/isolation.test.ts src/__tests__/failover.test.ts` → **10 files, 223 passed** (10.24s) | Executed `runContract()` + `snapshotTests()` via `tsx` (`scratch/claw-smoke.mts`) on `scratch/smoke-claw` | **Passed.** Verified `PASS_CONTRACT` (`passed: true`) on clean repo, and verified `TAMPER_CONTRACT` (`passed: false`, `protected-tests` caught modification of `test_app.py` even when `unittest` still exited 0). `clawo capabilities` CLI failed cleanly when daemon (`127.0.0.1:18796`) was not started. |
| **`jchristn/Armada`** | Not executed | Not executed | **Blocked on host:** `dotnet` SDK not installed on this machine. Inspected source only. |
| **`OrchestratorInc/agent-orchestrator`** | Not executed | Not executed | **Blocked on host:** `go` toolchain (requires `go 1.27.4`) not installed on this machine. Inspected source only. |
| **`vnovick/itervox`** *(Discovery)* | Not executed (963 `*_test.go` files present) | Not executed | **Blocked on host:** `go` toolchain (requires `go 1.26.11`) not installed on this machine. Inspected source only. |

---

## 6. Architectural Trade-offs & Continuum Integration

### Continuum Architecture Fit
Continuum already implements:
- PostgreSQL + pgvector scoped memory with `agent_memory_grants` (`GET/POST /api/agent-memory` in [backend/agent_memory.go](backend/agent_memory.go)),
- A stdio MCP server ([scripts/continuum_mcp.py](scripts/continuum_mcp.py)) providing `memory_search`, `project_context`, `memory_contribute`, `decision_record`, `agent_handoff`, and `task_status` while marking agent outputs as untrusted `agent_reported` / `proposed`,
- Exact-payload approval workflows in Go ([backend/workflows.go](backend/workflows.go), [backend/runs.go](backend/runs.go)), and
- A local-cli / Docker coding spool ([backend/coding.go](backend/coding.go), [runner/host.mjs](runner/host.mjs)) that currently stops at `observed` diffs without PR creation, review loops, or backlog progression.

### Trade-offs & Integration Effort

1. **Recommended Option — Extend `vnovick/itervox` alongside Continuum (Go + MCP, ~1–2 weeks)**
   - *How it integrates:* Same Go + `chi/v5` stack as Continuum. Continuum stays the authoritative second brain and approval surface (PostgreSQL/pgvector, OpenLoop, Home), while `itervox` executes approved backlog tasks via [scripts/continuum_mcp.py](scripts/continuum_mcp.py) and `/api/agent-memory` (disabling `itervox`'s built-in `internal/memory` or mirroring verified receipts back to Continuum).
   - *Required extensions:*
     1. **Antigravity (`agy`) Adapter (~1–2 days):** Either wrap `agy --output-format stream-json --conversation <id>` behind `backend: custom` (`ITERVOX_AGENT_PROTOCOL=1`) or add `internal/agent/agy.go` alongside `codex.go` / `cursor.go`.
     2. **`CONTINUUM_BACKLOG.md` / OpenLoop Sync (~2–3 days):** Sync Continuum tasks / `CONTINUUM_BACKLOG.md` items (and `Dependencies/blockers`) into `.itervox/issues/*.md` (`blocked_by` frontmatter) so `itervox`'s scheduler dispatches them in dependency order.
     3. **Codex PR Review & Post-Merge Receipt Wiring (~3–5 days):** Configure `pr_opened` / `pr_review_submitted` / `pr_check_completed` / `pr_merged` rules to invoke Codex review, remediate PR comments, merge via `merge_pr` once CI + reviews pass, run post-merge checks on `main`, and post a verified receipt to Continuum.
   - *Trade-off:* Keeps `itervox`'s `atomicfs` run-state files separate from PostgreSQL initially (cleanly replaceable later behind `itervox` store interfaces if desired).

2. **Python Fallback — Extend `cskwork/oh-my-symphony` as Continuum's Execution Sidecar (~2–3 weeks)**
   - *How it integrates:* Continuum stays the authoritative brain (PostgreSQL/pgvector, Home approvals, OpenLoop tasks). `oh-my-symphony` runs as a dedicated headless execution runtime (invoked per approved backlog batch or project), injecting `continuum_mcp.py` into worker sessions so Codex/Claude/Agy fetch `project_context` before work and submit `agent_handoff` after verification.
   - *Required extensions:*
     1. **Backlog Ingestion Adapter (~2–3 days):** Sync `CONTINUUM_BACKLOG.md` (checkbox items + `Dependencies/blockers`) or Continuum `/api/agent-memory?view=tasks` into `kanban/*.md` with `blocked_by` frontmatter.
     2. **Cursor Adapter (~2–3 days):** Add `src/symphony/backends/cursor.py` wrapping `cursor-agent --print --output-format stream-json --sandbox enabled` plus `.cursor/cli.json` deny rules and subagent guard. Upgrade `backends/agy.py` from `PlainCliBackend` to `agy --output-format stream-json --conversation <id>`.
     3. **Automated GitHub PR → Codex Review → Remediation → CI → Merge Loop (~7–10 days):** Extend the `Done` / `Review` lane transition so instead of only running local `auto_merge.py`, Symphony: (a) pushes `symphony/<ID>`, (b) opens PR via `gh pr create` idempotently, (c) triggers Codex PR review, (d) dispatches remediation turns into the same worktree on unresolved review comments or failing GitHub Actions checks (bounded retries), (e) executes SHA-guarded `gh pr merge` once CI + reviews are green, and (f) runs post-merge verification on `main` and emits a verified receipt back to Continuum's `/api/agent-memory` / Home inbox.
   - *Trade-off:* Introduces a Python/SQLite worker process alongside Go and requires building the entire GitHub PR review/CI/merge event engine that `itervox` already ships.

3. **Pure Continuum Go Backend Option — Selective Go Package Fork from `itervox` & `OrchestratorInc` (~4–6 weeks)**
   - *How it integrates:* Zero external orchestrator sidecar; all orchestration state lives directly in Continuum's PostgreSQL `runs` / `workflows` / `tasks` tables.
   - *What to port (Apache-2.0):* `itervox`'s `internal/prwatch`, `internal/referee`, and `internal/orchestrator/automation_pr_events.go`, plus `OrchestratorInc`'s `internal/adapters/agent/{codex,claudecode,cursor,agy}` and `internal/lifecycle/reactions.go` (or `claw-orchestrator`'s `src/verify/tamper.ts` inside [runner/host.mjs](runner/host.mjs)).
   - *What must still be built from scratch:* Markdown backlog parser (`CONTINUUM_BACKLOG.md`), dependency DAG scheduler, autonomous task-to-task continuation, and `pgx/v5` PostgreSQL persistence adapters.
   - *Trade-off:* Purest long-term single-binary architecture for Continuum, but 2–3× higher upfront engineering cost than extending `itervox`.

---

## 7. Final Candidate Recommendations

| Candidate | Decision | Role in Continuum |
| :--- | :--- | :--- |
| **`vnovick/itervox`** *(Discovery)* | **Extend** *(Top Choice)* | Best overall backlog-to-verified-merge runtime: Go (`chi/v5`), Markdown `blocked_by` DAG scheduling, OS sandboxing, `referee` anti-tamper CI verification, rate-limit backend switching, and GitHub PR/CI/review/merge automations (`pr_opened`, `pr_check_completed`, `pr_review_submitted`, `pr_synchronized`, `pr_mergeable_changed`, `pr_merged`, `merge_pr`). Add `agy`, `CONTINUUM_BACKLOG.md` sync, and Continuum MCP memory bridge. |
| **`cskwork/oh-my-symphony`** | **Extend** *(Python Fallback)* | Smallest non-Go codebase with Markdown DAG scheduling, crash-safe SQLite leases, worktrees, independent host verification, and continuous next-task execution; requires building Cursor adapter and the GitHub PR review/CI/merge loop. |
| **`OrchestratorInc/agent-orchestrator`** | **Reject full adoption / Selectively Fork Go packages** | Reject running the full desktop/Electron/SQLite monolith; use as Apache-2.0 Go reference/source for `agy`/`cursor`/`codex` drivers and PR reaction loops if consolidating purely inside Continuum's Go backend later. |
| **`Enderfga/claw-orchestrator`** | **Reject as orchestrator** | Reject as backlog orchestrator (no backlog, no GitHub PR loop, Node/JSON state); port its `src/verify/tamper.ts` & `protected-tests.ts` anti-tamper design and `persistent-agy`/`cursor` flags. |
| **`Augani/agent-orchestrator`** | **Reject** | Reject as runtime; borrow `cursor-guard/hooks/deny-subagents.py` and compact `plan-checkpoint` patterns. |
| **`jchristn/Armada`** | **Reject** | Heavy .NET stack mismatch, no Markdown backlog ingestion, no automated post-PR comment remediation loop. |
