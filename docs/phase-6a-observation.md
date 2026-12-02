# Phase 6A autonomous observation

Phase 6A starts at `a19e4b4` and extends the monitor audited in [Phase 5.5](phase-5.5-acceptance.md).

## Run the trial

In **Settings → Monitoring**, choose **Observation trial**, select which previously authorized sources to observe, and enable monitoring. Home includes observations in the existing daily briefing. Expand an item to inspect the evidence, see an associated project or commitment when available, and optionally mark it **Useful**, **Irrelevant**, **Incorrect**, or **Already resolved**. Feedback applies to the observation only. The latest rating for each item counts in Settings. An item marked useful stays visible while its evidence is current. The other ratings hide it.

Trial processing runs locally alongside the existing worker and sync schedules. It creates no drafts, workflows, external writes, or automatic follow-up. Existing explicit requests in Home still use the normal approval flow. The trial respects current connection scopes, selected calendars and repositories, authorized folders, exclusions, and quiet hours. The in-app signal is optional. Review counts and processing measurements are available under **Private feedback and processing metrics**.

## What the monitor recognizes

| Source | Rules and evidence |
| --- | --- |
| Gmail | Recent direct requests, explicit sent commitments, and unanswered outbound requests after two days. It checks current thread evidence and Open Loops. Bulk, quoted, and explicitly optional requests are excluded. The lookback is seven days. |
| GitHub | Open issues assigned to the owner and pull requests that request their review. An explicit blocker is called out when the owner already has a reason to act on that item. Closure and unassignment suppress the observation. Candidates expire 30 days after the provider's last update. |
| Google Calendar | Explicit deadlines and overlaps between timed, busy events within seven days. A new start time for a previously indexed timed event can surface within a 14-day horizon. Home shows the preceding start when available. Schedule-change observations expire seven days after detection. |
| Authorized local files | Explicit unchecked tasks and lines marked TODO or BLOCKED in indexed documents. Code, JSON, fenced examples, quotations, and checked items are filtered. One signal per indexed section can surface, with expiry 30 days after the file timestamp. Explicit issue references can link it to an Open Loop or suppress it when the issue is closed. |
| Confirmed commitments | Optionally include existing Open Loops that are blocked, near or past a deadline, stalled, or marked high priority. The task is the evidence for a manually entered commitment. |

The monitor uses existing project links, repository identities, and task links. A confirmed source link takes precedence over inferred links. Conflicting project links are left unresolved. Cross-source candidates that point to the same existing Open Loop are grouped in the briefing. The worker does not infer a new goal or mark a commitment complete from an unverified statement.

## Lifecycle and resource limits

The worker consumes the existing source-event cursor. It coalesces revisions in each batch and checks the latest source hashes before publishing. Suggestion IDs are stable across replay. Gmail uses a thread or explicit issue reference, GitHub uses the issue or pull request identity, calendar conflicts use the pair of provider event IDs, and file observations use the indexed section. New evidence updates the existing row. Repeated synchronization keeps the original publication time. A changed or removed source, newer mail, completed task, cancelled or rescheduled event, or expired deadline can hide stale evidence before the next scan. Trial decisions remain attached to the identity. A later cosmetic edit does not erase them.

The cursor, candidate updates, publication, and scan counters commit together under the existing owner lock and job lease. An interrupted attempt can be reclaimed without publishing twice. A complete Calendar resync retains source identities for returned events and drops missing ones. Provider errors use the existing sync retry logic. Other providers continue from their available indexed evidence. Files in particular can remain stale when the authorized mount is unavailable.

Settings control the scan interval, confidence floor, daily publication cap, and 10–200 source revisions per trial scan. A full batch leaves at least one minute before the next scan. Once classification starts, a trial scan has a 15-second processing timeout. Existing Calendar overlap work is also bounded to 250 nearby events per changed event. The trial makes zero model calls, uses zero model tokens, and works without Ollama. Existing ingestion or embedding settings can consume resources separately. The trial records scan count, inspected revisions and bytes, duplicate candidates skipped, average and maximum scan wall time, and feedback totals.

## Synthetic evaluation

The PostgreSQL integration fixture uses a labeled set of requests, optional and quoted mail, assigned and unassigned issues, calendar events, and document checklists. It drives ingestion, the scheduled worker, briefing, and feedback APIs. These figures describe that fixture.

| Metric | Result |
| --- | --- |
| Actionable observation precision and recall | 8/8 surfaced were expected and 8/8 expected surfaced. |
| Project association | 4/4 expected project assignments and 4/4 expected abstentions. |
| Duplicate observation rate | 0 additional publications after duplicate input and lease reclamation. Two duplicate candidates were skipped in the fixture. |
| Stale and resolved suppression | 4/4 disappeared when a reply, closure, checklist completion, or schedule change invalidated the source. Explicit expiry and all four feedback choices were checked. |
| Recovery | The reclaimed monitor processed the redelivered revision without republishing. The Calendar reset regression checks that the retained deadline keeps its observation and source IDs and that the missing event disappears. |
| Model and processing | 0 model calls and 0 tokens. One full-suite sample used 5 scans, 22 inspected revisions, 916 title/body bytes, 3.4 ms average scan wall time, and 7 ms maximum. |

## Authorized real read-only sample

A repeatable-read, read-only transaction evaluated the existing index for the one account with all four providers connected. The sample selected up to 100 current source revisions per provider with events from the preceding seven days. It reused the trial classifier and returned aggregate counters. It did not enable the trial or publish observations. The installed database was on the Phase 5.5 schema, so this probe did not exercise the new schedule history, final briefing filters, persistence, or feedback.

| Provider | Revisions | Title/body bytes | Unique rule candidates | Linked Open Loops |
| --- | ---: | ---: | ---: | ---: |
| Gmail | 100 | 672,614 | 1 | 1 |
| Google Calendar | 26 | 6,506 | 0 | 0 |
| GitHub | 100 | 63,796 | 0 | 0 |
| Local files | 100 | 181,131 | 1 | 0 |

The 326-revision sample took 1.42 seconds to select and load and 7.4 ms to classify. The sampled Go process allocated 2.54 MB of heap during both steps. There were zero repeated candidate keys, zero model calls, and zero tokens. These are single-run processing measurements. The Calendar, Gmail, and GitHub connections had successful syncs within 24 hours and no sync error at inspection. The file connection did not meet that health criterion. A zero candidate count does not establish that a source had no meaningful developments.

Live precision, recall, project accuracy, suppression, ongoing CPU and memory use, and owner-rated usefulness remain unmeasured. The opt-in shadow test can be repeated with an authorized local PostgreSQL connection using `CONTINUUM_OBSERVATION_SHADOW_DSN` and `go test -run '^TestObservationReadOnlyShadow$' -v` from `backend`.

## Limitations and Phase 6B gate

The first trial favors explicit evidence. Indirect requests, implicit deadlines and blockers, general GitHub activity, and work described without a marker may be missed. Section boundaries can change file identity after a large restructure. Recurring Calendar series are excluded from overlap and move detection. Similar observations without a shared source identity or Open Loop can both surface. A provider failure can delay confirmation or invalidate the sample. The pipeline does not have a labeled live corpus.

**Recommendation: continue Phase 6A and collect owner feedback before expanding preparation.** Use a two-week trial with healthy sync on all four sources. Agree on these gates with the owner before evaluating Phase 6B.

- Label at least 30 surfaced observations and independently sample at least 30 actionable source developments to estimate recall. Aim for at least 85% precision, 75% recall, and 90% correct association on observations with an identifiable project. Include all four providers where they produce enough evidence and report denominators by provider.
- Require at least 80% usefulness among owner-rated observations, with at least 20 ratings. Keep feedback optional and report the rating coverage alongside the percentage.
- Require fewer than 2% duplicate publications and at least 95% suppression of known resolved or stale items within one successful sync and scan. Verify safe replay after both a killed scan and an expired provider cursor.
- Target p95 scan wall time under two seconds on typical batches. Measure source-sync-to-Home latency outside quiet hours and keep p95 within one configured scan interval plus a minute of worker scheduling when a source is healthy and the daily cap is available. Record worker and PostgreSQL CPU and memory during the trial.
- Require zero trial-initiated external writes, preparations, or cloud model calls. Use the existing exact-payload approval and read-back flow for any later preparation work.
