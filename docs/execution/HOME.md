# Home one-prompt acceptance

The project review uses the existing Home conversation, project resolver, evidence retrieval and Personal Actions workflow. A selected checklist that disappears now returns the available choices. For an undated project work session, the planner searches the selected calendar for the requested numeric duration within the next seven days. The default business hours are 9 a.m. to 5 p.m. on weekdays in the workspace timezone.

**Verified synthetic.** The PostgreSQL integration fixture requested a one-hour session, rejected a stale checklist selection and a stale approval hash, left both targets untouched before approval, then edited a disposable checklist and confirmed one simulated Calendar event by read-back. The project recap reported partial completion while Calendar was queued and both verified steps on completion. The open task remained open. A separate test selected the first hour that fit after two busy intervals and a weekend.

Chromium verified the Home prompt, checklist clarification, a single exact review, keyboard navigation and the receipt UI. The checklist-and-Calendar UI path intercepts provider-facing responses. A separate browser test uses a writable disposable file mount and verifies an approved edit through the running worker.

The continuation keeps the original goal and selected checklist when the owner replies with corrected timestamps. A newly prepared review binds selected task revisions and the recorded supersession state of cited decisions. Disposable PostgreSQL verified that task and decision changes invalidate a stale approval, and that task reassignment after the file step prevents the queued Calendar write. Unselected task changes leave the review eligible.

**Verified live on December 3, 2026.** The local installation applied migration 019. Home read the existing DecisionCore checklist and proposed a two-step workflow after project clarification. Two initial proposals substituted an available slot for the requested time and were discarded before approval. Commit `fb46239` preserves explicit RFC3339 Calendar start and end fields, validates the offsets against the time zone, and asks for clarification when the planner cannot confirm a dated request.

The owner approved version 1 of the corrected review. Continuum updated the checklist and created one event on the authorized Test 1 calendar for December 4, 2:00–2:15 p.m. Central, with no attendees. Both steps produced verified receipts. A separate SHA-256 comparison matched the file on disk to the approved body, and Home showed **Complete**.

Run `go test -run '^TestProjectReview' -v` from `backend/` with disposable PostgreSQL in `TEST_DATABASE_URL`. Run `npm --prefix frontend run e2e -- assistant.spec.ts personal-actions.spec.ts` against a disposable stack. The live-file browser test needs the fixture credentials and mount described in [Phase 4](../phase-4-personal-actions.md).
