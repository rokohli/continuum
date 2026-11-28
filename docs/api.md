# Local API

JSON writes require the configured Origin. Authenticated routes use an HTTP-only session cookie and scope all queries to its account. Errors return an `error` string. See the [OpenAPI contract](openapi.yaml) for the core client workflow.

| Routes | Purpose |
| --- | --- |
| GET /health/live, /health/ready | Process and database health |
| POST /api/auth/register, /api/auth/login | Create account or authenticate with email and password |
| GET /api/me, POST /api/me/logout, DELETE /api/me | Account ID, logout, or delete with confirmation |
| GET /api/overview, POST /api/demo | Dashboard counts and synthetic workspace |
| GET/POST /api/tasks, GET/PATCH /api/tasks/{id} | Filtered 50-item pages, task creation, detail and status changes |
| PUT /api/tasks/{id}/dependencies | Replace prerequisites with owner-scoped, cycle-checked IDs |
| POST /api/memory/search | Supply a question and optional kind, provider, entity ID, and RFC3339 boundaries. Cloud synthesis requires `cloudConsent: true` on each search |
| GET/POST /api/memory, PATCH/DELETE /api/memory/{id} | Timelines, preferences, correction and deletion |
| GET/DELETE /api/sources/{id}, GET /api/entities | Suppress source and derived records or browse entity references |
| GET/POST /api/imports | List batches or preview a binary upload with provider and filename query parameters |
| GET /api/imports/{id}, /memories | Read preview, progress, or extracted memory with evidence |
| POST /api/imports/{id}/start, /retry, /reprocess, /cancel, /delete | Select items, control the worker, or remove the batch and exclusive evidence |
| GET /api/import-conversations/{id} | Read normalized conversation and paged turns |
| GET /api/projects, GET /api/projects/{id}, PATCH /api/sources/{id}/project | Browse project timelines and correct a cited source association |
| POST /api/connections/files/connect | Approve relative folder paths with `selected` inside the read-only mount. Omit `selected` to resume the saved selection |
| POST /api/connections/files/pause, /reindex | Pause scheduled indexing or force a new reconciliation of the selected folders |
| GET /api/connections/files/indexed | List indexed files by path with their type, modification time, section count and first citation. Supports `offset` in pages of 100 |
| GET /api/connections, POST /api/connections/{provider}/start | Inspect connection health or start OAuth with optional write authorization |
| GET /api/oauth/{provider}/callback | Validate state, exchange tokens and redirect back to Connections |
| GET /api/connections/{id}/options, PATCH /api/connections/{id} | List authorized sources or save exclusions, history and preferences |
| POST /api/connections/{id}/sync, /cancel-sync, DELETE /api/connections/{id} | Schedule or cancel a sync, or disconnect with optional deleteData. Revoking a file connection requires `deleteData: true` |
| GET/POST /api/runs, GET /api/runs/{id} | Preview or create a proposal, list runs or retrieve progress and outcome |
| POST /api/runs/{id}/approve, /reject, /cancel | Approve the exact payload with hash, reject, or cancel |
| GET/PATCH /api/settings, GET /api/audit, GET /api/diagnostics, GET /api/coding | Preferences, audit events and runner status |

Create a proposal with `tool`, `payload`, and optional `task` or `connection` ID. Set `preview` to true to obtain a draft without creating an approval. Creation persists the payload and returns an ID and hash. The UI polls run detail. Verification appears in `provider_ref` and `outcome`. For uncertainty, check the provider before making another proposal.
