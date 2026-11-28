# Phase 3B evidence evaluation

The original 50 questions, 65 sources, five similar projects and 70 labeled source references are preserved in the retrieval regression suite. The before measurements came from three runs of the original endpoint with a disposable PostgreSQL 17 and pgvector database. The baseline and the final no-model runs used lexical retrieval on this corpus, with no generated answers or actual embeddings.

## Before and after

| Metric | Original default | Original with fixture project ID | Phase 3B automatic |
|---|---:|---:|---:|
| Recall@5 | 62–63/70 | 70/70 | 70/70 |
| Recall@8 | 63–65/70 | 70/70 | 70/70 |
| MRR@8 | 0.785–0.812 | 0.938 | 0.938 |
| All labeled sources retrieved | 36–37/40 | 40/40 | 40/40 |
| All labeled sources excerpted | 33/40 | 40/40 | 40/40 |
| Appropriate abstentions | 0/10 | 0/10 | 10/10 |
| Endpoint latency p50 / p95 | 1.64–1.78 / 2.33–2.54 ms | 0.62–0.69 / 0.77–0.96 ms | 3.17 / 7.18 ms |

Automatic resolution found the correct project first and included it in the candidate set on 50/50 questions, with 0/50 incorrect single assignments. Every question in this corpus contains a project name, so these numbers describe named questions. The original project-filtered column measures an oracle supplied with the fixture ID. The final automatically scoped lexical run recovered that coverage from the text.

The old excerpt metric required the old source header and preview to appear in the answer. The current metric requires an assessed span from each labeled source to appear in the answer. Thirty-five questions yielded supported or conflicting answers. The other five asked who owned release notes and yielded a cited open question. The 10 absent or quote-only factual questions yielded zero unsupported answers. All 470 displayed raw and cited references in the automatic run matched their fixture IDs and URLs.

## Retrieval and assessment ablation

Each run used the same labeled corpus, date filters and top-eight raw presentation budget. The configured Ollama model was `all-minilm:latest`, digest `1b226e2802dbb772b5fc32a58f103ca1804ef7501331012de126ab22f67475ef`, with 384-dimensional vectors and a reported 256-token loaded context. The search engine considered up to 24 candidate sources for evidence assessment, and could show up to eight distinct cited sources.

| Configuration | Recall@5 | Recall@8 | MRR@8 | Full raw coverage | Full excerpt coverage | Abstained | p50 / p95 |
|---|---:|---:|---:|---:|---:|---:|---:|
| Lexical, no project ID | 62/70 | 63/70 | 0.784 | 36/40 | 36/40 | 10/10 | 1.72 / 3.42 ms |
| Vector, no project ID | 63/70 | 68/70 | 0.946 | 38/40 | 40/40 | 10/10 | 17.17 / 20.75 ms |
| Hybrid, no project ID | 66/70 | 69/70 | 0.946 | 39/40 | 40/40 | 10/10 | 17.02 / 31.16 ms |
| Hybrid with automatic resolution | 70/70 | 70/70 | 0.963 | 40/40 | 40/40 | 10/10 | 16.71 / 21.17 ms |

Assessment is a deterministic downstream stage. The raw columns reflect retrieval before assessment. The excerpt and abstention columns reflect the same run after assessment. In the hybrid-plus-resolution run, the raw list had hits for the negative questions and the assessment withheld factual conclusions on all ten. A lower-ranked source in the 24-candidate pool can contribute to excerpt coverage even when it falls outside the raw top eight.

Indexing took 65 embedding calls and 1,781 prompt tokens, plus 12 local model-validation and digest requests across six connections. Each vector-enabled query variant used 50 embedding calls, 700 prompt tokens, and 100 local model-validation and digest requests. Lexical retrieval and evidence assessment used zero model calls. Ollama reported 26.0 MB of loaded memory for the embedding model. Retrieval ordering uses stable provider and source keys followed by UUID, with explicit handling for missing timestamps. A separate regression repeats the same search ten times against unchanged data and checks source order.

## Claim and answer quality

The ten-case answer test uses explicit fixture claim expectations and checks cited source identity, expected positive excerpts and negative answerability. Runtime validation requires full assessed spans, rejects paraphrased or fabricated spans, and requires each provided source to appear in the output. Proposals, contradictions, open questions, and ambiguous scopes use deterministic presentation. The tests use synthetic expectations written before the model outputs, with no LLM judge or independent human reviewer.

| Local chat model | Final labeled cases | Model outputs accepted | Model fallbacks | Reported tokens | Total measured model-call time |
|---|---:|---:|---:|---:|---:|
| Qwen2.5 3B | 10/10 | 1/5 | 4 | 1,049 | 5.00 s |
| Qwen3 4B | 10/10 | 0/5 | 5 | 3,401 | 57.10 s |

The remaining five cases completed without a chat call for each model. Ollama reported 2.16 GB of loaded memory for Qwen2.5 3B and 3.18 GB for Qwen3 4B. Both used a 4,096-token loaded context. There were no cloud inference charges. The final case score measures the full endpoint, including fallback, and provides no evidence of reliable free-form synthesis.

The 21 additional labeled context and evidence cases passed. They exercise overlapping names, aliases with source provenance, a new project, unnamed and recent context, multiple project scopes, insufficient evidence, assistant-only recommendations, explicit quotations, rejected proposals, supersession, contradictory decisions, unknown dates and partial answers. Open GitHub issues use indexed provider state, and tentative file proposals stay historical candidates. Approval, exact payload binding, idempotency, receipts and read-back reconciliation use the existing workflow and provider protocol simulators.

## Reproduction

Run the backend tests against a disposable PostgreSQL 17 database with pgvector installed and no worker applying retention. The model variables are optional for ordinary regression runs.

```sh
cd backend
TEST_DATABASE_URL='postgres://postgres:password@localhost/test' \
OLLAMA_URL='http://127.0.0.1:11434' \
EVAL_OLLAMA_EMBEDDING_MODEL='all-minilm' \
EVAL_OLLAMA_CHAT_MODEL='qwen2.5:3b' \
go test -count=1 -v ./...
go vet ./...
```

To compare Qwen3, repeat `TestMemoryOllamaAnswerQuality` with `EVAL_OLLAMA_CHAT_MODEL=qwen3:4b`.

## Regression checks

The final Go suite passed 30 top-level tests, including the real local embedding and Qwen2.5 tests. Go vet and frontend TypeScript passed. Four Chromium Playwright scenarios passed on a disposable API, worker and database, including automatic context, abstention with inspectable raw results, AI import, PDF page citations, access revocation, and simulated approval workflows. The OpenAPI document parsed successfully.

## Limitations

Evidence assessment uses lexical spans, indexed attribution, and structured decision status. Paraphrased claims, missing links, implicit relationships, and contradictions without structured markers or explicit dates can still be missed. Uncertain scope retains raw results and may need clarification. Historical decisions with unknown dates preserve their source text and chronology remains qualified. Benchmarks used synthetic data and generalization to private corpora requires an authorized, human-reviewed sample. Real Gmail, Calendar and GitHub writes require a separately authorized test account. Existing task states are retained, including tasks created before the tentative-file check.
