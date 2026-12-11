# Continuum

Search imported sources with citations, review suggested commitments, and approve actions with provider verification. Continuum runs locally. The demo uses synthetic sources and simulated actions.

## Start locally

Install Docker Desktop or Docker Engine with Compose v2, Git, Make, and OpenSSL. Run this command from the project directory.

```sh
make dev
```

The web app defaults to http://localhost:3000 and the API to http://localhost:8080. PostgreSQL and pgvector use a persistent Docker volume without a published database port. First startup generates a private `.env` file with a random database password and AES key. Back up the key with the database if you intend to restore OAuth credentials.

Create an account with a password of at least 12 characters, then choose **Load demo workspace** or connect your accounts. Use `make stop` to stop the stack and retain data. **Settings → Delete account** deletes that account from the local database.

If a port is occupied, set `WEB_PORT` or `API_PORT` and update `WEB_ORIGIN` or `API_ORIGIN` to exactly match in `.env`, then run `make dev` again. Use the same hostname for web and callback URLs. Use `docker compose ps` and `docker compose logs api worker web` to troubleshoot. The API exposes `/health/live` and `/health/ready`.

### Host development

Use local PostgreSQL 17 with pgvector, or temporarily publish the Compose database to loopback. Install Go 1.25+ and Node 22+. Export the API environment values with a local `DATABASE_URL`. Start `go run .` and `go run . worker` from `backend` in separate terminals. Run `npm ci` and `npm run dev` from `frontend`. Set `API_INTERNAL` for Next.js if the Go server differs from 127.0.0.1:8080.

## Index local folders

1. Start Continuum, sign in, then copy **Local account ID** from **Settings → Advanced → Diagnostics and audit log**.
2. Choose a dedicated folder containing the folders and documents you may want to index. Run with the optional read-only worker mount.

   ```sh
   CONTINUUM_FILES_OWNER='<local-account-uuid>' \
   CONTINUUM_FILES_ROOT='/absolute/path/to/chosen-folder' \
   docker compose -f compose.yaml -f compose.files.yaml up --build -d
   ```

3. In **Settings → Connections and data → Local files**, select **Choose folders**. Select **This folder** to approve the entire mount. **Manage Local files** lets you change the selection. **Pause file updates** keeps the current index, and **Check for file changes** checks the approved folders immediately. Periodic scans detect additions, edits, and deletions.
4. Removing a folder from the list removes its indexed excerpts and derived records. **Revoke access → Remove imported data** removes the entire file connection and its derived data. Start the base stack with `make dev` to remove the worker mount as well.

Continuum supports up to 32 non-overlapping folder trees inside the operator-selected mount. It indexes UTF-8 TXT, Markdown, CSV, LOG, JSON, common source code, and PDFs with embedded text. It skips hidden entries, symlinks, and files without supported text. Scans are bounded to 10,000 entries, 128 MiB of supported input, and 2,500 sections. Individual files are limited to 8 MiB with 256 KiB of extracted text. Citations retain the relative path and text section or PDF page. File memory is exempt from the provider retention window. Configure a trusted local Ollama server for semantic search. Cloud answers require consent on each search.

## Gmail and Google Calendar

1. Create a Google Cloud project. Enable **Gmail API** and **Google Calendar API**. For independent Google grant revocation, use separate projects and clients for Gmail and Calendar.
2. In Google Auth Platform set **Branding**, the support contact, and **Audience**. Choose External and add your Google account under **Test users**, or choose Internal if an eligible Workspace organization owns it.
3. In **Data Access** add `https://www.googleapis.com/auth/gmail.readonly` and `https://www.googleapis.com/auth/calendar.readonly` to the respective projects. For writes also add `https://www.googleapis.com/auth/gmail.compose`, `https://www.googleapis.com/auth/gmail.send`, and `https://www.googleapis.com/auth/calendar.events`. **Connect** requests read and write permissions together. Existing read-only connections can use **Authorize writes**. Individual actions still require approval.
4. Under **Clients**, create a **Web application** OAuth client. Register both callback URIs, using the API port for your installation.
   - `http://localhost:8080/api/oauth/gmail/callback`
   - `http://localhost:8080/api/oauth/calendar/callback`
5. Put its client ID and secret in `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`, or use `GMAIL_CLIENT_ID` / `GMAIL_CLIENT_SECRET` and `CALENDAR_CLIENT_ID` / `CALENDAR_CLIENT_SECRET` for separate clients. Run `make dev` and connect in **Connections**. Use **Manage sources** to select calendars and adjust history or exclusions.

External apps in Testing that request these scopes typically receive refresh tokens that expire after seven days. Reconnect after expiry. Gmail read and compose access are restricted and Gmail send is sensitive. Public distribution can require Google verification and, for restricted data stored or transmitted on servers, a security assessment. [Google OAuth web-server guide](https://developers.google.com/identity/protocols/oauth2/web-server) · [Gmail scopes](https://developers.google.com/workspace/gmail/api/auth/scopes) · [Calendar scopes](https://developers.google.com/workspace/calendar/api/auth)

After authorizing Gmail writes, open a communication task and choose **Prepare action**, or choose **Activity → Prepare a single action** and select **Create Gmail draft**. Review the recipient, subject and body before approval. Continuum confirms the saved draft by reading it back and keeps its receipt in the run history. Gmail synchronization excludes draft content from Memory. Open Gmail Drafts to continue the conversation when you are ready. [Gmail draft API](https://developers.google.com/workspace/gmail/api/guides/drafts)

## GitHub

1. Under **Settings → Developer settings → GitHub Apps**, create a private GitHub App. Use your local web URL as its homepage and `http://localhost:8080/api/oauth/github/callback` as its callback URL. Enable user token expiration and disable webhooks for local polling.
2. Grant repository **Metadata: read**, **Contents: read**, **Issues: read**, and **Pull requests: read**. To create issues or post comments, grant **Issues: write** and, as applicable, **Pull requests: write**. Approve any permission change in the installation. App privileges come from GitHub App registration and installation.
3. Install the app on specific repositories. Store its **Client ID** and **Client Secret** as `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` in `.env`. Run `make dev`, connect GitHub, and select repositories under **Manage sources**. An empty selection imports zero repositories.
4. Revoke authorization in GitHub when you want to invalidate the GitHub grant. [GitHub App user access tokens](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-user-access-token-for-a-github-app)

## Models

- **Memory retrieval.** PostgreSQL full-text search supports connected and demo data. Demo records also exercise pgvector with deterministic hash vectors. Answers quote cited excerpts.
- **Ollama.** Run Ollama with a chat model installed. Home automatically selects an installed local chat model when **Reasoning model** is blank. Configure an embedding model separately for semantic memory search. Set `OLLAMA_URL` to your trusted local instance. Docker Desktop can use `http://host.docker.internal:11434`. On Linux, add a host-gateway mapping or run Go on the host. Embeddings are rebuilt in batches after a model identifier change. [Ollama API](https://docs.ollama.com/api/introduction)
- **Cloud inference.** Set `CLOUD_MODEL_KEY`, `CLOUD_MODEL_NAME`, `CLOUD_MODEL_URL` for an OpenAI-compatible endpoint, and a conservative per-call cost ceiling in `CLOUD_MODEL_CENTS_PER_CALL`. Select that model in Settings and explicitly allow it on each Home message or Memory search. Continuum reserves the configured amount against its daily cap and records usage and latency. Set a provider project limit for actual charges. [OpenAI API data controls](https://platform.openai.com/docs/guides/your-data)

## Coding agents

Demo tasks exercise the same approval and progress UI with synthetic results for either provider. Live runs use the official SDKs and bundled runtimes. The isolated runner requires a dedicated provider API key and API billing.

1. Clone the repositories you want to authorize and check out their desired base commits.
2. Copy your local account ID from Settings. Set `CODING_OWNER_ID` to it, `CODING_SPOOL=/coding`, and `CODING_REPOSITORIES=owner/repo,owner/another` in the app’s `.env`. Run `make dev`.
3. Run `make coding-image`. Configure these environment variables in a separate host terminal.
   - `CODING_LOCAL_REPOS='{"owner/repo":"/absolute/local/checkout"}'`
   - `OPENAI_API_KEY` and `CONTINUUM_CODEX_MODEL` for Codex.
   - `ANTHROPIC_API_KEY`, `CONTINUUM_CLAUDE_MODEL`, and optional `CONTINUUM_CLAUDE_BUDGET` for Claude Code. Claude defaults to $2 per session.
4. Start `node runner/host.mjs` from this directory. The host runner needs Docker access and a daemon that supports isolated IPv4 bridge gateway mode. Keep coding keys in that terminal’s environment, outside the app’s `.env`.
5. Prepare a technical task or choose **Activity → Coding sessions → New coding run**. Start the runner first so it can publish the repository commit and configured models. Review the provider, model, commit, prompt, project handoffs, and run limit before approving. **Automatic with approved fallback** can propose a backup provider for pre-start configuration failures. Inspect or download the resulting diff and review the command evidence. Review and triage use read-only snapshots. Use `git apply --check -p2 patch-file` for a live runner patch from the recorded base. [Routing and experimental providers](docs/execution/PHASE_9.md)

The inference gateway limits requests and allowed endpoints. Use provider-side project spending limits, especially for Codex. The runner attempts to stop interrupted sessions and records an uncertain outcome when shutdown cannot be confirmed. If a crash leaves `.continuum/coding/.runner-lock`, verify the old runner has stopped, remove the lock, and restart the runner to reconcile. [Codex SDK](https://learn.chatgpt.com/docs/codex-sdk) · [Claude Agent SDK](https://platform.claude.com/docs/en/agent-sdk/typescript)

## Import AI history

Open **Settings → Imports** to bring in ChatGPT or Claude conversations and memory summaries. Review cited memories, explore project timelines, or promote a historical suggestion from Commitments. [Supported files, processing options, and privacy](docs/imports.md)

Run a private, reviewed evaluation on selected conversations or a project. [Phase 3C results and local evaluation workflow](docs/phase-3c-evaluation.md)

## Personal Actions

Open **Activity → Plan a workflow** to prepare a workflow that can coordinate local documents, Gmail drafts, Calendar events, and GitHub issues. Review and approve it in Activity or Home. Confirmed commitments can also start workflows. The writable file overlay is opt-in. [Setup, recovery, and Phase 4 evaluation](docs/phase-4-personal-actions.md)


## Daily briefing

**Home** brings together conversation, the daily briefing, and the review inbox. Describe the result you want. Home can gather context and combine supported file, Calendar, Gmail draft, and GitHub issue changes in one ordered review. Corrections to an unapproved workflow require a fresh review. Exact changes are approved in Home, and verified outcomes appear in Activity. When cloud inference is configured in **Settings**, Home asks you to review the exact data and destination before each hosted request. A follow-up that includes newly retrieved context requires fresh consent. **Activity** shows progress, receipts, and recovery. Open **Settings → Proactive monitoring** to choose sources and opt into Observe or Prepare. Preparation stays private until you approve the exact workflow. [Phase 6 assistant and autonomy guide](docs/phase-6-assistant.md) · [Phase 5 source rules and live validation fixtures](docs/phase-5-proactive.md)

## Tests and documentation

See the [implementation checklist](docs/status.md), [demo scenarios](docs/demo.md), [architecture](docs/architecture.md), [API](docs/api.md), and [privacy and security](docs/privacy.md).

```sh
(cd backend && go test ./...)
npm --prefix frontend ci
npm --prefix runner ci
npm --prefix frontend run check
npm --prefix runner run check
(cd frontend && npx playwright install chromium)
npm --prefix frontend run e2e
make coding-image
node runner/sandbox-test.mjs
```

Set `TEST_DATABASE_URL` to a disposable pgvector database to include the Go integration tests. Standard tests use mocked provider transport. The browser test requires the running stack and creates a synthetic account. Set `PLAYWRIGHT_BASE_URL` if you changed the web port.

The filesystem browser test requires a separate synthetic account. Mount `backend/testdata/files` read-only as described above and configure that account as the mount owner. Pass its credentials through `CONTINUUM_TEST_FILES_EMAIL` and `CONTINUUM_TEST_FILES_PASSWORD`. The test approves the fixture folder, checks its PDF citation, and revokes the connection.
