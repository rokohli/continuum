# Phase 8 personalization

The read-only ranking diagnostic compares contextual ranks with a small adjustment from the owner’s explicitly recorded useful and irrelevant ratings. It groups by provider and observation reason. An adjustment needs at least three independent subjects, excludes the candidate’s own evidence, and is limited to five points. Clearing or correcting a rating changes the comparison. Resolved observations and missing feedback do not supply negative ratings.

**Verified synthetic.** Three independent useful ratings broke a routine tie while an imminent deadline stayed first. Correcting and clearing a rating changed its adjustment from +5 to +1 to zero. The candidate set and contextual scores stayed constant. The comparison invokes zero models.

**Shadow diagnostic.** Migration 020 records when a rating is set or corrected. The comparison only learns from timestamped ratings that predate the candidate. Legacy ratings stay visible with an unknown date. A correction or clear changes the current model input, so the diagnostic is not a full historical replay. Home keeps the established trial order. Project-specific learning, personal routines and owner-rated improvement remain open. Run it with the same authorization and command described for [Phase 6B](PHASE_6B.md).

Settings lets an owner reset weekday work hours to the default 09:00–17:00. Browser and database fixtures verified persistence, reset, and preservation of the other workspace settings. Production relevance remains unevaluated.

## Optional Home ranking

Settings → Monitoring offers **Use my ratings to rank routine Home suggestions**. The default is off. When enabled outside the observation trial, Home can reorder already-admitted, undated suggestions within the same confidence and classification. Deadlines, blockers, accepted commitments, and approval-bound work stay in their usual positions. A suggestion with an adjustment shows the prior rating counts and its baseline position.

The ranking uses the same bounded rule as the preview: three distinct subjects with Useful or Irrelevant ratings from the same source and reason, recorded before the suggestion was shown. It reads only the owner’s last 60 days of timestamped ratings and uses at most 500 ratings. Clearing or correcting a rating updates the input. Turning the setting off restores the baseline. The trial keeps its ordering even when the setting is saved.

The comparison and the Home ranking use the same admitted suggestions in their respective surfaces. They establish behavior with fixtures. Owner-rated relevance and gains on real data remain unevaluated.

Active ranking excludes ratings whose source is suppressed, disconnected, or outside the current monitoring selections. Historical ratings remain editable.
