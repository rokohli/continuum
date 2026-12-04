# Phase 6C preparation recovery

When the first weekday slot is busy, Prepare checks for the next free slot before the task deadline using one bounded Calendar availability request. It stages an attendee-free proposal under the existing exact approval. The observation trial keeps its previous behavior.

The existing Prepare mode stages private email drafts, work sessions and exact user-authored document changes. When a newer revision replaces the evidence for a pending automatic proposal, the worker now expires the old proposal and detaches it within the owner lock. A replacement still needs a new approval and counts toward the existing daily cap. Approved or explicitly rejected proposals retain their history and duplicate protection.

**Verified synthetic.** A newer Gmail request still required approval, the original hash was rejected, and the old proposal and step recorded expiry. The replacement retained the newer message evidence. Replaying the source produced one replacement and made no provider writes. The surrounding preparation tests passed for exact document changes and unavailable Calendar service.

**Not evaluated live.** Fresh Google account authorization and exact-payload approval remain required for a real application of an automatically prepared change.
