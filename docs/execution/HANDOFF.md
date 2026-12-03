# Continuum execution handoff

Use [STATUS](STATUS.md) for current acceptance and [ROADMAP](ROADMAP.md) for dependencies. The active branch is `codex/phase-6a-observation`. The local file override is workspace-specific. Verify effective API and worker mount configuration before recreating the installed stack.

For a fresh disposable evaluation, use a separate checkout and follow the [Compose and integration setup](../../README.md). Set its Compose project, API and web ports, and corresponding origins separately from the installed instance. In the test account, open Settings to choose the vault folder, Memory to browse a project and export evidence, or Home to prepare an exact-payload review.

For database tests, set `TEST_DATABASE_URL` to disposable PostgreSQL 17 with pgvector and run from `backend/`.

```sh
go test -race ./...
go vet ./...
go test -run '^$' -bench '^BenchmarkUnchangedFileScan$' -benchmem
```

For optional local model fixtures, set `OLLAMA_URL` to the local Ollama endpoint, `EVAL_OLLAMA_CHAT_MODEL=qwen3:4b`, and `EVAL_OLLAMA_EMBEDDING_MODEL=all-minilm:latest`. Use the same disposable database.

```sh
go test -run '^Test(PersonalActionsWithLocalOllama|Phase3CStructuredSynthesis|MemoryOllamaAnswerQuality|MemoryRetrievalAblations)$' -v
```

Run frontend and runner checks and the Python launcher tests from the root.

```sh
npm --prefix frontend run check
npm --prefix runner run check
npm --prefix frontend run build
python3 -m unittest discover -s scripts -p 'test_*.py'
node --test runner/antigravity.test.mjs runner/grok.test.mjs runner/gateway.test.mjs
node runner/sandbox-test.mjs
```

Run `npm --prefix frontend run e2e` against a disposable API, worker and web stack via `PLAYWRIGHT_BASE_URL`. The file and workflow cases require the synthetic account and writable fixture mount described in [Phase 4](../phase-4-personal-actions.md). Start with `backend/testdata/files` and a disposable writable copy. The vault fixture contains an objective, wikilink, backlink and attachment reference.

For a live approval run, use specifically authorized test resources and approve the exact displayed payload. Running the Phase 6A trial requires a local rollout of the new schema and explicit opt-in. Complete the approved observation trial before relying on adaptation to order normal Home recommendations.

The coding smoke requires the local runner image from `make coding-image`. Experimental provider setup and the remaining native CLI and authenticated tests are documented in [Phase 9](PHASE_9.md).
