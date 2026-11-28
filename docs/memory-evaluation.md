# Continuum before-and-after memory evaluation

November 23, 2026

The same 50 synthetic questions were run against Continuum’s current search endpoint with and without the correct project entity ID. Supplying the ID raised top-five evidence recall from **63–64 of 70** to **70 of 70**. Neither configuration abstained on any of the ten questions with absent or quoted-only evidence. The earlier extraction and database-decision fixture scores reproduced. The workspace contained one implementation snapshot, so the paired results measure the existing project filter. Phase 3 implementation gains remain unmeasured.

## Historical baseline and current rerun

| Measure | Previous evaluation reported in the Phase 3 brief | Current rerun |
| --- | ---: | ---: |
| Expected rule facts matched | 8/8 | 8/8 recall and 8/8 precision |
| Extracted quotes present verbatim in source | 8/8 | 8/8 |
| Database conflict outcomes | 4/4 | 4/4 |
| Local model extraction | 5 observations from 5 lines | Unmeasured in this run |

The extraction fixture counts a fact only when its exact quote, type, decision state where applicable, and project agree with the label. The conflict test covers one outcome each for superseded, current, proposal, and needs review. These are small fixture checks. [Extraction and conflict tests](../backend/import_test.go)

## Paired retrieval and excerpt results

The corpus contains 65 synthetic sources across five deliberately similar project names and six source types. Each project has ten questions covering preference, decision reversals, a rejected proposal, an unresolved question, issue completion, conflicting dates, a date window, repeated evidence, a quoted-only claim, and an absent fact. The 40 evidence-bearing questions have 70 labeled question–source pairs. All five projects reuse the same scenario patterns to stress disambiguation. Sources enter through shared ingestion and project-linking code. The benchmark bypasses the provider fetchers and the AI export parser. [Questions, labels, and scoring](../backend/memory_evaluation_test.go)

| Measure | Before · default search | After · correct project ID supplied |
| --- | ---: | ---: |
| Recall@5 | 63–64/70 | 70/70 |
| Recall@8 | 64–65/70 | 70/70 |
| Precision@5 | 63–64/200 | 70/200 |
| Mean reciprocal rank at 8 | 0.796–0.807 | 0.938 |
| Mean distinct providers returned per evidence-bearing question | 2.52 | 5.42–5.45 |
| All required evidence retrieved | 37/40 | 40/40 |
| All required evidence visibly excerpted | 32–33/40 | 40/40 |
| Appropriate abstention for quoted-only or missing evidence | 0/10 | 0/10 |
| Returned citation IDs and URLs matched stored source rows | 400/400 | 370/370 |
| Request latency p50 | 1.46–1.60 ms | 0.56–0.61 ms |
| Request latency p95 | 2.26–2.34 ms | 0.63–0.76 ms |

Ranges span three runs. Recall counts labeled sources across evidence-bearing questions. Precision uses five rank slots per evidence-bearing question, so its fixture ceiling is 70/200. MRR scores the first relevant result and assigns zero on a miss. Recall@10 cannot be observed through the endpoint’s eight-result limit. Provider diversity counts all returned providers, including irrelevant ones. Excerpt coverage requires every labeled source to appear with its numbered excerpt in the fallback response. Citation traceability checks source identity and stored URL, while claim-level citation correctness requires a model answer and separate review. Latency covers the in-process HTTP handler and disposable database, with default mode run first each time. No configured embeddings or model inference were used. [Search implementation](../backend/memory.go)

Three default searches for **Atlas** consistently missed required evidence. They retrieved zero or one of three database-history sources, zero of two sources for an email–calendar conflict, and one of two corroborating sources. The project ID recovered all seven labels. The ID came from fixture ground truth, so this measures the value of a correctly resolved project and leaves automatic entity resolution untested. Some baseline ranks varied across identical runs. The query ends in a UUID tie-break after relevance and date, and some imported-style fixtures carry no source date metadata. [Scenarios and ranking](../backend/memory_evaluation_test.go) · [Search implementation](../backend/memory.go)

Both modes returned citations and excerpts for every negative question. The endpoint accepts a match on any useful term and enters its no-evidence branch only when the result set is empty. A project-name match can therefore return project excerpts for an unknown pager PIN. Raw evidence also retains fictional quotations, which can surface even when extraction correctly ignores them. The evaluation recorded a failure to abstain. It did not score an invented factual assertion. [Search implementation](../backend/memory.go) · [Extraction rules](../backend/import_extract.go)

## Pipeline audit

| Stage | Verified behavior and open gap |
| --- | --- |
| Ingestion and normalization | Existing fixture tests exercise ChatGPT and Claude formats, ambiguous branch preservation, import recovery, and source access controls. The new retrieval corpus starts at shared ingestion. Private official exports and large histories still need evaluation. |
| Extraction, persistence, and provenance | Rules preserve verbatim evidence and keep an assistant suggestion from becoming an approved decision in the fixture. Persistence uses source-scoped fact keys and structured provenance. The current evaluation has no broad fact precision, entity association accuracy, or duplicate-memory rate. |
| Consolidation and lifecycle | Source updates invalidate previous derived rows, search can favor a user correction, and exact matches can corroborate a fact. No consolidation ablation was measured. The retention worker deletes aged eligible provider sources and exempts imported conversations, summaries, and local files. This behavior does not establish archival or preservation of all long-term provider history. |
| Temporal reasoning | The decision view handles dated replacements inside a shared project and topic. The imported extraction rules assign a topic for database decisions. The new benchmark tests retrieval of a reversal and an explicit date window. Neither result verifies generalized validity intervals or reconstruction of a project timeline. |
| Embeddings, retrieval, and context | SQL combines lexical matching, optional model-matched vectors, filters, and recency. There are separate caps of eight citations and three fallback excerpts. The paired run isolates the entity filter. Vector-only, hybrid, and consolidation effects remain unmeasured. |
| Answers and OpenLoop | Existing tests cover verbatim evidence validation, historical commitment gating, task transitions, and approval or recovery paths. The benchmark measures fallback excerpt coverage and abstention. Generated factual correctness, unsupported claims, temporal or conflict reasoning, and live action outcomes remain unmeasured in this run. |

Pipeline sources include [import staging](../backend/import_worker.go), [fact extraction and persistence](../backend/import_extract.go), [decision view](../backend/migrations/007.sql), [model answer validation](../backend/models.go), and [retention](../backend/retention.go).

## Performance and regression checks

| Check | Observed result |
| --- | --- |
| Existing ChatGPT parsing benchmark, 10,000 repeated synthetic conversation records | 75.1–79.6 ms per iteration, 19.86–21.03 MB/s, about 80.3 MB allocated per iteration |
| Existing unchanged-file scan benchmark | 4.67–5.66 ms per iteration, about 4.92 MB allocated per iteration |
| Backend tests, race detector, and `go vet ./...` | Passed. The test suite ran against disposable PostgreSQL with pgvector, including the historical import fixtures and approval or recovery regressions. |
| Frontend and runner TypeScript checks | Both passed |

Parsing throughput covers only the parser. Allocated bytes count total allocations during the benchmark and do not measure peak memory. Model extraction throughput, model tokens, embedding operations, processing cost, and peak memory remain unmeasured. No private account data or live provider actions were used. Playwright was not rerun. [Parser benchmark](../backend/import_test.go) · [File scan benchmark](../backend/files_test.go)

## Reproduce

Use a disposable PostgreSQL 17 database with pgvector and Go 1.25. Set `TEST_DATABASE_URL` to that database before running the commands from `backend/`. The fixtures create and clean up synthetic users. The database test skips when the environment variable is unset.

```sh
go test -run '^TestMemoryRetrievalEvaluation$' -count=3 -v
go test -run '^(TestImportRulesEvaluation|TestImportRoundTrip)$' -count=1 -v
go test -race -count=1 ./...
go vet ./...
go test -run '^$' -bench . -benchmem -count=3
```
