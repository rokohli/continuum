# Phases 6–9 completion audit

The [Phases 1–9 acceptance matrix](ACCEPTANCE.md) builds on this historical audit and records the subsequent Home and shared-memory fixes and verification.

The original mission and the supplemental requirements are acceptance criteria for this audit. [STATUS](STATUS.md) records the prior milestone commits. Each row below identifies work still needed for full acceptance.

| Phase | Working slice | Remaining acceptance |
| --- | --- | --- |
| 6A Observation | Opt-in mode, replay-safe publication, feedback and file-sync diagnostics. The owner opted in after local rollout to migration `018.sql`. The first live scan inspected 100 revisions and published zero observations. | Collect usefulness, missed observations and sustained resource measurements. |
| 6B Prioritization | Compare the fixed trial order and contextual ranking in Monitoring. Display evidence behind each score. | Validate candidate discovery, owner-goal and availability ranking, recall and noise against real owner-reviewed observations before enabling a new order. |
| 6C Preparation | Existing private drafts, scheduling and exact document-change proposals. Duplicate evidence is suppressed and stale proposals expire. | Validate live preparation and read-back across authorized providers. Broader preparation for meeting packets, task breakdowns and coding packages still needs product acceptance. |
| 6D Adaptation | Inspect, correct and clear explicit ratings. Preview the effect without changing the trial. | Measure out-of-sample usefulness. Establish how accepted, rejected, corrected and resolved recommendations affect future proposals and verify that the owner can reverse each effect. |
| 7A Integrations | Authorized vault references through existing files, separate warnings and errors, first-sync status and Gmail reconnect. | Walk a fresh installation through Gmail, Calendar, GitHub, local files, Codex and Claude Code. Verify credential expiry, reauthorization, revocation and successful indexing with named test accounts. |
| 7B Memory | Evidence-linked project view, bounded related-entity exploration with name search and filters, timeline and reference exports. | Complete interactive entity expansion, richer typed relationships and temporal/conflict navigation. Verify full project objectives, blockers, open loops and activity against realistic data. Reimport and workspace restoration remain outside the implemented snapshot format. |
| 7C Interface | The existing Home, Activity, Memory and Settings surfaces connect evidence and exact review. Home's example decision prompt reaches a sourced answer in the walkthrough. | Owner walkthrough across real integrations, including the transitions between project evidence, proposed actions and verified outcomes. |
| 8 Personalization | Owner feedback can change the preview ranking with explicit reasons. Home uses saved weekday hours for next-available project review proposals and explains the choice in the review. Historical evidence and Home trial order remain intact. | Validate project-specific learning, routines, goals, useful relationship signals, correction, and real relevance lift. A preview is insufficient for production acceptance. |
| 9 Coding orchestration | Approved commit and model, bounded handoffs, comparable receipt metrics including tokens, isolated concurrency and pre-launch fallback. Experimental read-only Grok and Antigravity adapters. | Validate authenticated providers, native Linux CLIs, live quality and cost comparison, and verified quota signals where supported. Multi-run delegation from one reviewed request and provider-session resume remain open. |

Local checks use synthetic repositories, files and accounts. Live acceptance depends on scoped authorization and measured outcomes. In particular, a real Calendar write requires a named test destination and approval of the exact change. Provider inference requires authorized credentials and an approved test repository.

While the live trial runs, build independent changes against disposable databases and browser accounts. Keep the installed trial configuration, eligibility rules, and briefing order at their accepted baseline. Resume from the latest verified Git revision and open acceptance rows, then record each test and implementation result here before moving to the next gap.

Project memory now displays reported blockers separately from current status and links both to their evidence. The PostgreSQL fixture checks evidence identity and the exclusion of invalidated blockers. This change has not been rolled out to the trial stack.

The project timeline orders blocked and open commitments before recent completed work within the existing 25-item limit. A disposable PostgreSQL fixture verified that 30 recent completions cannot hide older open or blocked commitments and that another project's blocker stays out. Focused project tests and frontend TypeScript passed. This is a local change pending rollout.

## December 3 verification and rollout

- The integrated Go race suite with PostgreSQL and pgvector passed in 148.7 seconds. Go vet, both TypeScript checks, 12 adapter and gateway tests, and the Docker runner smoke passed. Chromium passed 14 journeys in the integrated run. The remaining graph scenario timed out on a label locator and passed on rerun using the accessible combobox locator.
- The user authorized rollout to the installed local stack. The PostgreSQL backup passed a checksum check and was restored in a network-isolated container. The production API ran migrations 017 and 018 on that restored copy before the installed rollout.
- The API, worker, and web were rebuilt and restarted. PostgreSQL kept its existing volume. The API and web proxy passed readiness checks. The file mount stayed read-only for the API and writable for the worker, under the existing approval gates. The first check found no pending action runs, one enabled monitor in Prepare, and no active trial.

The December 3 follow-through, including the installed Home verification and all unresolved branch work, is recorded in [HANDOFF](HANDOFF.md). This earlier audit remains historical.
