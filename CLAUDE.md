# CLAUDE.md — Continuum Engineering & Verification Guide

Read [AGENTS.md](AGENTS.md) and [docs/PRODUCT_VISION.md](docs/PRODUCT_VISION.md) before planning or modifying code.

## Project Architecture
- **Backend (`backend/`):** Go modular monolith + `worker` process backed by PostgreSQL 17 + `pgvector`.
- **Frontend (`frontend/`):** Next.js 16 standalone app (`frontend/app/`), Playwright E2E suite (`frontend/tests/`).
- **Runner (`runner/`):** Isolated coding-agent sandbox and host gateway.
- **Scripts & MCP (`scripts/`):** `continuum_mcp.py` (shared agent memory), `setup_browser_mcp.py` (browser MCP installer), `verify_live.sh` (live verification gate).

## Browser MCP & Live Verification for Claude Code
- Project-scoped browser MCP servers (`playwright` and `chrome-devtools`) are configured in `.mcp.json`. Approve them when prompted or check with `claude mcp list`.
- Machine-level registration (preserving your `continuum` memory MCP): `python3 scripts/setup_browser_mcp.py`.
- Never treat `tsc --noEmit`, `go test`, mocked `page.route` tests, or `/health/ready` alone as proof that a user-facing change works.
- Always launch/rebuild the stack (`make dev`), verify the running revision (`X-Continuum-Revision`, `<meta name="continuum-revision">`, `/api/health/ready`), test interactively via `playwright` / `chrome-devtools` MCP and `./scripts/verify_live.sh`, inspect console & network errors, clean up synthetic accounts, and report all 8 required sections defined in [AGENTS.md](AGENTS.md).
- Full workflow details: [docs/testing/LIVE_VERIFICATION.md](docs/testing/LIVE_VERIFICATION.md).
