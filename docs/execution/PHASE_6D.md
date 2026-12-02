# Phase 6D rating controls

Monitoring Settings lets the owner inspect, correct, or clear ratings on previously surfaced observations, including observations hidden by a negative rating. The current observation view determines whether an item can return to Home. Expired items remain hidden. The linked task and original publication are preserved.

**Verified synthetic.** The PostgreSQL fixture checked cross-account isolation, corrections, clearing hidden and expired ratings, unchanged task state and original ordering. Chromium cleared a hidden rating through Settings and verified that the observation returned to Home. Ordinary non-trial approval and feedback also passed.

**Not evaluated.** Recommendations use the existing ranking and preparation rules. Learning from the revised labels and measuring improvement over those rules remain future work.
