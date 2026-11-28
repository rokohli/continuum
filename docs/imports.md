# Import AI history and memory

In Continuum, open **Settings → Data & Memory → Import**.

1. Choose ChatGPT or Claude. Upload a conversation export, upload a separate memory file, or paste a memory summary.
2. Preview the recognized items. Select conversations or summaries individually or by category. Excluded items never enter search or model processing.
3. Keep **Extract memories and historical task suggestions** checked for structured review. **Local rules** works without a model. Choose **Local Ollama and rules** for additional extraction.
4. Start the import. Import history reports processed messages, duplicates, extracted memories, entities, potential tasks, errors, token counts, embedding operations, and estimated cloud cost.
5. Review the extracted memories. Open their source conversation, correct a statement, or dismiss it. Use **Memory → Project timelines** for dated evidence and **Open Loops → Historical candidate** to review possible commitments. Promote candidates individually to open tasks.

## Supported exports

| Provider | Conversation source | Memory source |
| --- | --- | --- |
| ChatGPT | Account ZIP or exported JSON array with a message mapping. Archives can contain numbered conversation JSON parts. | Pasted text or a UTF-8 text or Markdown file. |
| Claude | Account ZIP or exported JSON array with `chat_messages`. Nested conversation entries are supported. | Pasted text, UTF-8 text or Markdown, or Claude memory JSON containing account memory, per-project memory, and memory-file entries. Supported separate files are also recognized inside the account ZIP. |

Get account exports from the provider's settings. Claude can also display memory in Settings so you can copy it separately. Provider exports vary by account and date. [ChatGPT account export](https://help.openai.com/en/articles/7260999-exporting-your-chatgpt-history-and-data) · [Claude account export](https://support.claude.com/en/articles/9450526-export-your-claude-data) · [Claude memory export](https://support.claude.com/en/articles/12123587-import-and-export-your-memory-from-claude)

Conversation records retain provider IDs, timestamps where present, roles, branch relationships, and available metadata. Long messages are indexed in sections. Attachment references, tool records, and supported multimodal metadata remain available in message details. Binary attachments, account metadata files, Claude project documents, and HTML-only exports are outside the parser. The preview counts skipped ZIP entries and reports unsupported conversation or memory files it attempts to parse.

The upload ceiling is 256 MiB. ZIPs also have a 512 MiB expanded-size limit, a 20,000-entry limit, and per-entry compression-ratio checks. Large exports that exceed these limits can be imported as their individual conversation JSON parts. A normalized 32-turn staging page is capped at 32 MiB. A pasted or uploaded text summary can contain up to 2 MiB and a Claude memory JSON file can contain up to 16 MiB.

## Models, search, and reconciliation

PostgreSQL full-text search is available as soon as messages are indexed. In **Settings → Models and privacy**, configure a local Ollama embedding model to add pgvector similarity. Set `OLLAMA_URL` to the local Ollama service. Docker Desktop can use `http://host.docker.internal:11434`. Configure a reasoning model separately for optional model extraction. Select **Retry / change model** after a missing model becomes available. Embeddings record the model digest and dimensions and reuse identical text for the same user and model.

Rules extract explicit preferences, project statements, decisions, events, relationships, and commitments. Model extraction adds verbatim evidence lines and skips lines already covered by rules, quoted text, and fenced examples. Read historical observations in the original conversation, particularly when a project name or claim is uncertain. Alternate or unresolved ChatGPT branches remain searchable and are excluded from automatic extraction. Assistant recommendations and tentative language remain proposals. Dated, explicit database replacements within the same project can supersede earlier approved decisions. The decision date comes from the source turn or an explicit date on a summary or document line. File modification times remain source metadata. Other conflicting evidence is flagged for review. Exact statements from separate sources retain their individual citations. Vector-similar excerpts are surfaced for comparison with existing evidence.

You can filter Memory search by provider, project, or date. Search accepts natural-language questions and links to the evidence. Model-assisted answers using imports select verified excerpts from the cited sources. Timelines include existing connected evidence when it has a matching entity, such as an exact GitHub repository identity. Use **Project association** on a cited excerpt to confirm or change its project, or clear the association. Historical candidates can show later source evidence and related existing tasks to help you decide if the work is still actionable.

## Privacy, recovery, and deletion

The ZIP and JSON parsing run on the local Continuum API. The default discards the original file after preview. Optional raw retention keeps an encrypted copy for 7 or 30 days. Encrypted staging pages are removed after commit. Unstarted previews expire after 24 hours. Indexed message text and derived rows reside in the same PostgreSQL database as existing memory, so use protected disk storage and backups. Explicitly imported history remains available until you delete it. The automated retention window for connected providers does not expire imported conversations.

Cloud extraction requires a configured endpoint and model, consent on the import, and a per-import cost ceiling. It sends bounded excerpts and preceding turns. Cloud answers require consent on each search. When Ollama is unavailable, import still indexes text and marks requested model work pending. Import extraction never switches to cloud automatically.

The worker checkpoints message pages and enrichment progress in PostgreSQL. A stopped worker can resume after its lease expires. Cancelling stops future processing and retains completed work. Retry resumes saved work, and reprocessing with another model adds grounded observations while preserving your corrections and dismissals. Token budgets use a conservative preflight estimate. Cloud cost is the configured reservation, so it can differ from provider billing.

**Delete import** removes the batch, its retained raw file, and its exclusive sources, vectors, and derived memories and tasks. When another retained import links to the same source, its evidence remains available. Separate source observations survive independently. Deletion applies to the running database. Backups follow your existing backup retention policy.

## Verification

The backend fixture suite uses synthetic exports. Set `TEST_DATABASE_URL` to a disposable PostgreSQL database with pgvector available and run `go test ./...` from `backend`. With the API, worker, and web UI running, run `npm --prefix frontend run e2e` for the browser workflow.
