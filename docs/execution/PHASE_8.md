# Phase 8 personalization shadow

The read-only ranking diagnostic compares contextual ranks with a small adjustment from the owner’s explicitly recorded useful and irrelevant ratings. It groups by provider and observation reason. An adjustment needs at least three independent subjects, excludes the candidate’s own evidence, and is limited to five points. Clearing or correcting a rating changes the comparison. Resolved observations and missing feedback do not supply negative ratings.

**Verified synthetic.** Three independent useful ratings broke a routine tie while an imminent deadline stayed first. Correcting and clearing a rating changed its adjustment from +5 to +1 to zero. The candidate set and contextual scores stayed constant. The comparison invokes zero models.

**Not evaluated live.** This is a shadow diagnostic. It uses original publication time since there is no rating timestamp. It cannot measure historical lift or the relevance of production recommendations. Project-specific learning, personal routines and owner-rated improvement remain open. Run it with the same authorization and command described for [Phase 6B](PHASE_6B.md).

## Follow-through candidate

`d9ffbf6` adds actual rating timestamps and a weekday-hours reset. Unmerged `354890b` adds opt-in, off-by-default ranking for already-admitted routine Home items outside the trial. It exposes previous ratings and baseline position, preserves the trial order, and reverts with clear or disable. Focused Go race, web build and matching browser fixture passed. Measure owner-rated relevance before expanding personalization. [Handoff](HANDOFF.md)
