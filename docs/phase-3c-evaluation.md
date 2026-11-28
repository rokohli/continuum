# Phase 3C grounded answer evaluation

Continuum uses the existing owner-scoped retrieval and evidence assessment to determine which passages and conclusions can appear in an answer. The model suggests an ordering for those passages. Go validates the selection and renders the final answer and citation numbers. This phase measures grounded presentation of known facts. Broader semantic synthesis and real-data answer quality remain open.

## Why the old answers failed

I reran the pre-change implementation on the same 10 synthetic Atlas cases and captured the five model responses per model. The endpoint passed all 10 labeled cases for each model because it retained assessed excerpts on failure.

| Model | Observed failure | Synthetic example |
|---|---|---|
| Qwen2.5 3B | Incomplete answer | Quoted the original MySQL decision but omitted the PostgreSQL migration and the rollback. The source ID it supplied was valid. |
| Qwen2.5 3B | Overly restrictive citation layout | Put the profiler completion and earlier commitment on the same line. Both exact passages and both citation numbers were present. |
| Qwen2.5 3B | Verbatim mismatch and lost qualifier | Changed “The profiler cleanup in issue #42 shipped” to “The profiler cleanup shipped.” The event stayed the same and the issue reference was lost. |
| Qwen2.5 3B | Overly restrictive citation layout | Used one identical rollout passage with two supporting citations. The old validator required a separate copy for each source. |
| Qwen3 4B | Response truncation | Every call used the full 500 generation tokens and returned `done_reason: length` with empty answer content. The old validator reported this as invalid structured output. |

No invented IDs, reversed attributions, promoted proposals, or invented dates were observed in the captured responses. Qwen3's missing final content is consistent with the default thinking behavior consuming the budget. Phase 3C sends `think: false` on the bounded ordering request. The Qwen2.5 diagnosis points mainly to the interaction between the prompt and validator. [Ollama thinking controls](https://docs.ollama.com/capabilities/thinking)

## Answer contract and verification

The registry records stable IDs within each search, the associated source ID and type, the exact passage, provider, available attribution and date, decision state, assessment category, and question part. The prompt receives the scoped records with evidence IDs. Go keeps the actual source IDs and URLs.

The Ollama request constrains the response with a per-request JSON schema. The expected answer status comes from assessment, and the ordering array can contain only supplied IDs. For example:

```json
{
  "answer_status": "supported",
  "claim_order": ["E2_1", "E1_1", "E3_1"]
}
```

The endpoint preserves supported, partial, conflicting, ambiguous, and insufficient-evidence outcomes. Only eligible supported and partial answers with several distinct passages use synthesis. Conflicts, mixed proposals, ambiguity, and missing evidence use the existing assessment output. A single distinct eligible claim can bypass the model, including when several sources corroborate it.

Go checks the response shape, expected status, unique known IDs, and coverage of the assessed passages. Comparisons and histories also require provider coverage. Only identical passages with matching attribution, decision state, and support category can be combined into one claim. Go emits citation numbers from the associated source records and retains their original evidence spans. It preserves proposal and rejection wording, limits rewriting to a controlled decision phrase, and sorts dated histories by recorded source time when the dates are comparable. The server returns the existing extractive answer with a machine-readable fallback reason if verification fails. Inference is bounded and each search gets at most one chat attempt. [Ollama structured outputs](https://docs.ollama.com/capabilities/structured-outputs)

These checks verify the selection and presentation of assessed passages. The underlying assessment still determines whether a passage answers the question, and no general natural-language entailment check is used. The model cannot introduce an independently worded factual claim.

## Private evaluation with an authorized account

Run from the Continuum checkout with the local API and worker running. The CLI defaults to `http://127.0.0.1:8187`. Supply `--api http://127.0.0.1:8080` before the subcommand if your API uses the Compose default. The script prompts for local credentials. To locate IDs, use your signed-in browser's local API responses from `GET /api/imports/{batch}` for imported conversations or `GET /api/projects` for projects.

```sh
python3 scripts/memory_eval.py draft trial --conversation CONVERSATION_UUID
python3 scripts/memory_eval.py draft project-trial --project PROJECT_UUID
```

Repeat `--conversation` to evaluate several conversations together. The draft samples up to 20 candidate questions from the selected indexed material. In `.continuum/evals/trial.labels.json`, replace draft wording as needed, fill in the expected answer and status, and confirm the source UUIDs. Mark each completed case with `"reviewed": true`. Remove unneeded draft cases before running. Expected states are `supported`, `partial`, `conflicting`, `unsupported`, `no_sources`, and `ambiguous`.

```sh
python3 scripts/memory_eval.py run trial --report trial-run-1
```

Open `.continuum/evals/trial-run-1.report.json` locally. It records each label, returned answer and citation passages, fallback reason and timings, plus checks for missing or additional source IDs. Record human judgments in each case's `review` object, including any incorrect conclusions. The automated checks compare status and IDs. They do not grade the prose or infer that an expected answer is supported. The tool refuses unreviewed labels and existing report names.

The CLI contacts only the loopback API, disables proxies and redirects, and always sends `cloudConsent: false`. The evaluation directory and files are private and covered by the existing `.continuum/` Git ignore rule. Reports contain personal text when run against personal data. Keep the JSON local and share aggregate counts only.

I tested both conversation and project selection against a disposable API, worker, and PostgreSQL database with a synthetic ChatGPT import. Both flows drafted candidates, rejected an unreviewed run, retrieved the expected source after label review, and saved mode-0600 reports. The Go import regression also checked that a foreign or excluded conversation ID returns no sources. Real-data validation remains pending because no private exports or authorization were provided.

## Reproduction

Use an isolated PostgreSQL 17 database with pgvector and the already installed Ollama models. The regular suite can run with inference unset. The explicit model flags start the optional benchmarks.

```sh
cd backend
export TEST_DATABASE_URL='postgres://postgres:password@localhost/continuum_test'
export OLLAMA_URL='http://127.0.0.1:11434'
EVAL_OLLAMA_EMBEDDING_MODEL=all-minilm EVAL_OLLAMA_CHAT_MODEL=qwen2.5:3b go test -count=1 -v ./...
EVAL_OLLAMA_CHAT_MODEL=qwen3:4b go test -count=1 -v -run 'Test(Phase3CStructuredSynthesis|MemoryOllamaAnswerQuality)$'
go vet ./...
```

## Measured results

### Before and after on the matched 10 questions

| Local model | Before accepted / attempted | After accepted / attempted | Before fallbacks | After fallbacks | Before input / output tokens | After input / output tokens |
|---|---:|---:|---:|---:|---:|---:|
| Qwen2.5 3B | 1/5 | 2/2 | 4 | 0 | 891 / 158 | 489 / 73 |
| Qwen3 4B | 0/5 | 2/2 | 5 | 0 | 901 / 2,500 | 493 / 73 |

All 10 final answers per model matched their fixture checks before and after. The new path sent three fewer requests per model, because the single claim and corroborating passage cases could be handled deterministically. In the baseline, mean/p95 time per attempted call was 765/984 ms for Qwen2.5 and 13,949/16,076 ms for Qwen3. Those measurements include the old reservation and validation steps. The new inference-only timing is below. The changed allocation of calls limits direct per-call latency comparison.

### Larger local-model run

Each model ran 50 original-corpus questions and eight additional multi-source questions with distinct topics and qualifiers. The 50-case corpus repeats ten question families across five projects. The eight new cases broaden the sample. Both models produced 18/18 schema-valid and accepted selections across the two suites, with no retries or fallbacks. Mocked invalid output separately exercised fallback through the endpoint.

| Check | Qwen2.5 3B | Qwen3 4B |
|---|---:|---:|
| Supported answers containing labeled facts | 30/30 | 30/30 |
| Correct abstentions, including five open questions | 15/15 | 15/15 |
| Contradictions surfaced | 5/5 | 5/5 |
| Labeled temporal content retained | 15/15 | 15/15 |
| Labeled source/passage citation matches | 70/70 | 70/70 |
| Separate diverse multi-source cases | 8/8 | 8/8 |
| Input / output tokens, original 50 cases | 2,453 / 365 | 2,473 / 365 |

The temporal score checks labeled dates, filter outcomes, and historical facts. A deterministic unit test also checks chronological rendering when source dates are known. Neither score establishes correctness on arbitrary event timelines. All scores use explicit fixture labels and deterministic checks. The models generated ordering plans. No model judge or independent human grader scored the answers.

### Latency

Mean/p95 in milliseconds, with 50 samples for whole-request stages and 10 chat calls per model for inference and verification. The answer benchmark used lexical retrieval.

| Stage | Qwen2.5 3B | Qwen3 4B |
|---|---:|---:|
| Initial context resolution | 1.65 / 2.90 | 1.51 / 2.81 |
| Database retrieval | 2.77 / 5.07 | 2.56 / 6.01 |
| Evidence assessment and evidence-derived scope | 0.62 / 1.01 | 0.54 / 1.00 |
| Chat inference request | 827 / 959 | 1,037 / 1,187 |
| Claim and citation verification | 0.10 / 0.25 | 0.09 / 0.19 |
| End-to-end, including deterministic answers | 172 / 913 | 213 / 1,181 |

### Deterministic regression and expanded coverage

The original benchmark source stayed unchanged. Automatic lexical retrieval achieved Recall@5 and Recall@8 of 70/70, MRR@8 of 0.938, correct project resolution on 50/50, complete cited excerpt coverage on 40/40, and abstention on 10/10. Endpoint p50/p95 was 2.66/3.63 ms. Hybrid retrieval with the installed `all-minilm` model and automatic scope achieved Recall@5 and Recall@8 of 70/70 and MRR@8 of 0.963 at 15.77/18.81 ms p50/p95.

The separate expanded deterministic suite matched 10/12 labels. It covered unnamed project resolution and ambiguity, similar names, a lexically anchored paraphrase, assistant attribution, conflicting dates, a three-source question, partial support, and negative questions. Both misses were false abstentions. A distant paraphrase returned no sources, and an implicit user confirmation did not establish a decision. The negative and ambiguous cases withheld factual conclusions as expected.

The full Go suite passed with the disposable PostgreSQL database. It covered imports, access boundaries and deletion, Open Loop discovery, provider protocol simulators, and approval and reconciliation. The frontend TypeScript and OpenAPI YAML checks passed.

## Remaining limitations

The generated output is compact, ordered evidence with constrained wording changes. The current study establishes citation reliability and factual retention on the synthetic cases. It does not establish a substantial human-rated improvement in natural-language usefulness. Arbitrary paraphrases, implicit approvals, historical event ordering when dates are absent, and questions that require facts across larger or noisier private corpora remain open. No stronger model was tested because both installed models reliably produced the bounded output on this sample. The test did not use private imports or real provider actions.
