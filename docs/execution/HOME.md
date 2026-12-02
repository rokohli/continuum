# Home one-prompt acceptance

The project review uses the existing Home conversation, project resolver, evidence retrieval and Personal Actions workflow. A selected checklist that disappears now returns the available choices. For an undated project work session, the planner searches the selected calendar for the requested numeric duration within the next seven days. The default business hours are 9 a.m. to 5 p.m. on weekdays in the workspace timezone.

**Verified synthetic.** The PostgreSQL integration fixture requested a one-hour session, rejected a stale checklist selection and a stale approval hash, left both targets untouched before approval, then edited a disposable checklist and confirmed one simulated Calendar event by read-back. The project recap reported partial completion while Calendar was queued and both verified steps on completion. The open task remained open. A separate test selected the first hour that fit after two busy intervals and a weekend.

Chromium verified the Home prompt, checklist clarification, a single exact review, keyboard navigation and the receipt UI. The checklist-and-Calendar UI path intercepts provider-facing responses. A separate browser test uses a writable disposable file mount and verifies an approved edit through the running worker.

**Blocked for live write acceptance.** A live Home-origin run still needs an authorized test calendar and file, followed by approval of the exact payload.

Run `go test -run '^TestProjectReview' -v` from `backend/` with disposable PostgreSQL in `TEST_DATABASE_URL`. Run `npm --prefix frontend run e2e -- assistant.spec.ts personal-actions.spec.ts` against a disposable stack. The live-file browser test needs the fixture credentials and mount described in [Phase 4](../phase-4-personal-actions.md).
