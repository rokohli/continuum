# Live Browser Testing & End-to-End Verification

This guide defines Continuum's live browser verification architecture for coding agents (Codex, Claude Code, Cursor, Antigravity), CI/CD, and external verification agents.

## 1. Architecture Overview

| Layer | Mechanism | Purpose |
|---|---|---|
| **Revision Identity** | `CONTINUUM_REVISION` build arg -> `backend/main.go` (`GET /health/live`, `GET /health/ready`, `GET /api/health/live`, `GET /api/health/ready`) + `frontend/app/layout.tsx` (`<meta name="continuum-revision">`) + `X-Continuum-Revision` header | Proves the running web and API processes match the tested commit and DB schema. |
| **Agent Browser MCP** | `@playwright/mcp` (`playwright`) + `chrome-devtools-mcp` (`chrome-devtools`) in `.mcp.json`, `.cursor/mcp.json`, `.codex/config.toml`, and `scripts/setup_browser_mcp.py` | Enables interactive real-browser verification, console/network inspection, and screenshot capture with isolated headless profiles. |
| **Unmocked Smoke Suite** | `frontend/tests/live-smoke.spec.ts` + `frontend/tests/helpers/live.ts` | Deterministic zero-mock (`0` `page.route` stubs) E2E smoke suite asserting revision parity, persistence, worker execution, zero console/page errors, and zero unexpected HTTP `>= 400` responses. |
| **Verification Runner** | `scripts/verify_live.sh` (`make verify-smoke`) | Checks `/api/health/ready`, verifies `EXPECTED_REVISION`, runs `@smoke` tests, and saves a redacted evidence record in `.continuum/verification/`. |
| **CI & Deploy Gates** | `.github/workflows/ci.yml` + `.github/workflows/deploy-verify.yml` | Runs unmocked live smoke on every push/PR and safe read-only post-deployment smoke checks against staging, preview, or production URLs. |

## 2. Environments

| Environment | Typical `PLAYWRIGHT_BASE_URL` | API Health Endpoint | Mutation Policy |
|---|---|---|---|
| **Local Docker** | `http://localhost:3000` | `http://127.0.0.1:${API_PORT:-8080}/health/ready` or `/api/health/ready` | Synthetic `smoke-*@example.test` accounts allowed (`DELETE /api/me` cleanup). |
| **CI (GitHub Actions)** | `http://127.0.0.1:3000` | `http://127.0.0.1:8080/health/ready` | Synthetic accounts allowed; API restarted between large E2E batches due to 12/min auth rate limit. |
| **Preview / Staging** | `https://<preview-or-staging-url>` | `<baseURL>/api/health/ready` (or `PLAYWRIGHT_API_URL`) | Use dedicated test account (`CONTINUUM_TEST_EMAIL` / `CONTINUUM_TEST_PASSWORD`) or `CONTINUUM_SMOKE_READONLY=1`. |
| **Production** | `https://<production-url>` | `<baseURL>/api/health/ready` | **Strictly `CONTINUUM_SMOKE_READONLY=1`**. Never create synthetic users or mutate real user data. |

> **Note:** No remote staging or production hosting environment is provisioned in this repository yet (Continuum is local-first via Docker Compose). When hosted deployments are added, configure GitHub Environments (`staging`, `preview`, `production`) with `CONTINUUM_TEST_EMAIL` and `CONTINUUM_TEST_PASSWORD` secrets and trigger `.github/workflows/deploy-verify.yml`.

## 3. Machine-Level Setup (Cannot Be Committed Directly to Repo)

Some coding agent configs live in your home directory rather than the repository:
- **Codex:** `~/.codex/config.toml`
- **Claude Code:** `~/.claude.json` (user-scoped MCPs and project `.mcp.json` approval)
- **Cursor:** `~/.cursor/mcp.json`
- **Google Chrome / Playwright Chromium:** Installed locally (`npx --prefix frontend playwright install chromium` or `/Applications/Google Chrome.app`)

Run the idempotent setup script to register `playwright` and `chrome-devtools` MCP servers across Codex, Claude Code, and Cursor while preserving existing servers (such as `continuum`):

```sh
python3 scripts/setup_browser_mcp.py
python3 scripts/setup_browser_mcp.py --check
```

Optional machine-level items not automated by `setup_browser_mcp.py`:
1. **Claude Code authentication:** Run `claude` interactively and sign in if `claude auth status` reports `loggedIn: false`.
2. **Claude Code `.mcp.json` approval:** On first launch in this repo, approve project MCP servers (`playwright`, `chrome-devtools`).
3. **Codex workspace trust:** Trust `/Users/rohankohli/continuum` in `~/.codex/config.toml` so `.codex/config.toml` applies.
4. **Go toolchain (optional on host):** If running `go test` outside Docker on macOS, install Go 1.25+ (`brew install go`), or run tests via `golang:1.25-alpine` / CI.

## 4. Authenticated Browser Sessions & Credential Safety

1. **Dedicated Test Account:** Set `CONTINUUM_TEST_EMAIL` and `CONTINUUM_TEST_PASSWORD` in your environment (never commit them or add them to `.env.example`).
2. **Read-Only Smoke Mode:** Set `CONTINUUM_SMOKE_READONLY=1` for production or shared environments. `live-smoke.spec.ts` verifies unauthenticated load + revision parity and (when `CONTINUUM_TEST_EMAIL`/`PASSWORD` are provided) signs in, traverses Home, Threads, Memory, Agents, and Settings, asserts zero console/network errors, and signs out without mutating data.
3. **Isolated Synthetic Accounts (Local/CI/Disposable Staging):** When `CONTINUUM_SMOKE_READONLY=0`, `live-smoke.spec.ts` creates a unique `smoke-<timestamp>-<rand>@example.test` user, exercises Demo Workspace, Memory persistence/correction, unmocked Home query, worker-executed Commitments workflow, and Coding Agent token issue/revoke, and deletes the account via `DELETE /api/me` in `finally`.
4. **Mounted Host-File & Phase 4 Writable-File Specs:** `frontend/tests/files.spec.ts` requires a read-only mount and `CONTINUUM_TEST_FILES_*` credentials. `frontend/tests/personal-actions.spec.ts` is runnable repeatably against a disposable isolated Compose stack (`compose.yaml` + `compose.files.yaml` + `compose.files-write.yaml`) via `./scripts/verify_writable_files.sh` (or `make verify-writable-files`), which provisions a temporary `CONTINUUM_FILES_ROOT/work`, bootstraps a disposable `@example.test` account, sets `CONTINUUM_FILES_OWNER`, asserts read-only API / writable worker mounts, fails clearly if prerequisites are missing or the spec is skipped (`CONTINUUM_PHASE4_REQUIRE_LIVE=1`), and cleans up the account, temp dir, and Compose resources on exit.

## 5. Running Verification Locally

```sh
# 1. Start or rebuild the stack with current git revision embedded
make dev

# 2. Run unmocked live smoke + revision check (adjust PLAYWRIGHT_API_URL if API_PORT != 8080)
PLAYWRIGHT_API_URL="http://127.0.0.1:${API_PORT:-8080}" \
EXPECTED_REVISION="$(git rev-parse --short HEAD)" \
./scripts/verify_live.sh

# 3. Run full Playwright suite (restart api between batches if >12 auth calls/min)
npm --prefix frontend run e2e -- tests/live-smoke.spec.ts

# 4. Run isolated disposable writable-file verification (P2-08)
make verify-writable-files
```

## 6. Verification Stage Distinction

- **Implementation:** Changes written locally.
- **Automated Testing:** `go test`, `tsc --noEmit`, `runner` tests, `scripts` tests, mocked `page.route` UI specs.
- **Live Browser Verification:** Unmocked interactive + `live-smoke.spec.ts` run against running stack with verified revision, persistence, and clean console/network.
- **Deployment:** Building/pushing/starting a target revision on an environment.
- **Production Acceptance:** Post-deploy `deploy-verify.yml` / read-only smoke against the live URL.
