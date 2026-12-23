# Continuum

Consult [the product vision](docs/PRODUCT_VISION.md) before planning major changes. Check the existing implementation against it and build on working components.

Limit the next implementation cycle to two deliverables:

1. Reliable one-prompt task execution through Home, including approvals and outcome verification.
2. A minimal shared-memory integration for Codex that proves it can contribute and retrieve project context across sessions.

---

## Mandatory Live Browser Testing & End-to-End Verification

Every coding agent (Codex, Claude Code, Cursor, Antigravity, or external verification/orchestration agents) MUST follow this verification contract. Detailed setup and environment instructions live in [docs/testing/LIVE_VERIFICATION.md](docs/testing/LIVE_VERIFICATION.md) and [.agents/skills/live-browser-verification/SKILL.md](.agents/skills/live-browser-verification/SKILL.md).

### 1. Distinguish Verification Stages
Never conflate these stages in status updates, PRs, or backlog entries:
1. **Implementation:** Code changes written.
2. **Automated Testing:** Unit, integration (`go test`, `tsc --noEmit`, Python/Node tests), and mocked browser specs (`page.route`).
3. **Live Browser Verification:** Interactive and unmocked Playwright/MCP verification against the actual running application stack (`make dev` or target URL) confirming the updated revision, backend persistence, console, and network behavior.
4. **Deployment:** Pushing/deploying an exact revision to a target environment (local installed stack, preview, staging, or production).
5. **Production Acceptance:** Safe post-deployment smoke verification against the live deployed URL confirming revision match and clean behavior.

Successful builds, passing CI, mocked tests (`page.route`), API health checks alone, or static inspection are **never** substitutes for live browser verification.

### 2. Mandatory Live Verification Workflow
For every change affecting user-facing functionality, agents MUST:
1. Run relevant unit and integration tests (`cd backend && go test ./...`, `npm --prefix frontend run check`, `npm --prefix runner run check`, `python3 -m unittest discover -s scripts -p "test_*.py"`).
2. Launch or deploy the updated application (`make dev`, which embeds `CONTINUUM_REVISION`) and confirm the running web `<meta name="continuum-revision">` / `X-Continuum-Revision` and API `/health/ready` (`GET /api/health/ready`) include the current revision.
3. Open the actual running application in a real browser (using Playwright MCP `playwright`, Chrome DevTools MCP `chrome-devtools`, or unmocked Playwright E2E) and interact with it as a real user.
4. Exercise affected workflows including loading states, error states, edge cases, and persistence across full page reloads (`page.reload()`).
5. Verify actual backend behavior and resulting state (API/DB/worker receipts), not just visual appearance.
6. Inspect browser console errors (`console.error`), uncaught `pageerror` exceptions, and failed/unexpected network requests (HTTP `>= 400`, excluding expected pre-auth `GET /api/me -> 401` before sign-in).
7. Capture screenshots, Playwright traces (`trace: "retain-on-failure"`), or verification logs into `.continuum/verification/` (never commit secrets or gitignored artifacts).
8. Fix any discovered issues and repeat live verification from step 2.
9. Add or update deterministic Playwright regression tests in `frontend/tests/` (`tests/live-smoke.spec.ts` for unmocked journeys; feature specs for focused UI cases).

### 3. Browser Automation & Safety Rules
- Use configured isolated browser MCP servers (`playwright` and `chrome-devtools` in `.mcp.json`, `.cursor/mcp.json`, `.codex/config.toml`; run `python3 scripts/setup_browser_mcp.py` for machine-level registration).
- Use isolated test accounts (`smoke-*@example.test` with `DELETE /api/me` cleanup, or dedicated `CONTINUUM_TEST_EMAIL` / `CONTINUUM_TEST_PASSWORD`) and isolated test data.
- Against production URLs, run non-mutating read-only smoke checks (`CONTINUUM_SMOKE_READONLY=1`).
- Never trigger unauthorized destructive actions, real emails/messages, external GitHub submissions, payments, or side effects on personal accounts.
- Never expose passwords, bearer tokens, cookies, `CONTINUUM_KEY`, or sensitive user data in screenshots, traces, logs, or commits.
- Avoid brittle CSS/XPath selectors, arbitrary `waitForTimeout` sleeps, excessive retries, or assertion-free tests.

### 4. Required Completion Report Format
Every applicable agent completion report MUST include these exact sections:
- **Tested environment and application revision:** (e.g., local Docker Compose / staging / production, URL, web & API revision/schema)
- **Actual user workflows exercised:** (exact unmocked journeys exercised)
- **Expected versus observed behavior:** (concise comparison)
- **Console and network errors:** (explicit counts and any errors observed)
- **Verification evidence:** (commands run, pass counts, screenshot/trace/report paths)
- **Regression tests added or updated:** (exact test file paths and test names)
- **Remaining blockers:** (infrastructure, auth, deployment, or untested surfaces)
- **Verification status:** `PASS` | `FAIL` | `BLOCKED` | `NOT APPLICABLE`

Never claim functionality is fully verified if live browser testing was skipped or blocked.
