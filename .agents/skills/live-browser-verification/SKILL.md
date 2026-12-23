---
name: live-browser-verification
description: Mandatory live browser testing, Playwright/DevTools MCP verification, deployment smoke checks, and structured completion reporting for Continuum.
---

# Live Browser Verification Skill

Use this workflow whenever validating user-facing changes, running pre-merge checks, or performing post-deployment acceptance on Continuum.

## Prerequisites
- Ensure browser MCP servers (`playwright`, `chrome-devtools`) are configured:
  - Repo configs: `.mcp.json`, `.cursor/mcp.json`, `.codex/config.toml`
  - Machine-level registration: `python3 scripts/setup_browser_mcp.py` (verify with `python3 scripts/setup_browser_mcp.py --check`)
- Refer to `docs/testing/LIVE_VERIFICATION.md` for environment variables and safety boundaries.

## Procedure

1. **Automated Pre-Checks**
   - Backend: `cd backend && go test ./...` (or via Docker `golang:1.25-alpine` if `go` is not on host PATH)
   - Frontend: `npm --prefix frontend run check`
   - Runner: `npm --prefix runner run check && node --test runner/*.test.mjs`
   - Scripts: `python3 -m unittest discover -s scripts -p "test_*.py"`

2. **Launch or Target Running Revision**
   - Local stack: `make dev` (sets `CONTINUUM_REVISION` to short Git SHA and `CONTINUUM_BUILD_TIME`).
   - Confirm running revision matches expected revision:
     - Web header `X-Continuum-Revision` and DOM `<meta name="continuum-revision">`
     - API `/api/health/ready` (or `$PLAYWRIGHT_API_URL/health/ready`) JSON `{ ok: true, revision, schema }`

3. **Interactive & Automated Live Browser Verification**
   - **Interactive via MCP (`playwright` / `chrome-devtools`):**
     - Navigate to `PLAYWRIGHT_BASE_URL` (default `http://localhost:3000`).
     - Sign in with dedicated test credentials or create a synthetic `smoke-*@example.test` account.
     - Exercise affected flows end-to-end (loading states, error states, persistence across `page.reload()`, backend/worker outcomes).
     - Inspect console messages (`error`), uncaught page errors, and network requests (`status >= 400`, ignoring only initial pre-auth `GET /api/me -> 401`).
     - Save screenshots/evidence under `.continuum/verification/` (never capture secrets).
     - Delete synthetic test accounts (`DELETE /api/me` with `{"confirmation":"DELETE"}`) when done.
   - **Deterministic Unmocked Suite:**
     - Run `./scripts/verify_live.sh` (or `npx --prefix frontend playwright test tests/live-smoke.spec.ts --grep @smoke`).
     - Add/update deterministic regression tests in `frontend/tests/` for any new user journey or bug fix.

4. **Post-Deployment Acceptance (Staging / Preview / Production)**
   - Trigger `.github/workflows/deploy-verify.yml` (or run `./scripts/verify_live.sh` with `CONTINUUM_SMOKE_READONLY=1`, `PLAYWRIGHT_BASE_URL`, `EXPECTED_REVISION`, and optional `CONTINUUM_TEST_EMAIL` / `CONTINUUM_TEST_PASSWORD`).
   - Never run mutating synthetic tests against production.

5. **Report Completion**
   - Emit all 8 required sections specified in `AGENTS.md` with honest `PASS` / `FAIL` / `BLOCKED` / `NOT APPLICABLE` status.
