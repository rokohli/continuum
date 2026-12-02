# Phase 6B shadow comparison

The shadow comparison reads the same visible, deduplicated Phase 6A observations in a read-only repeatable-read transaction. It assigns an explainable score from evidence deadlines, confirmed task priority, waiting or blocked state, dependencies, Calendar conflicts and confidence. Equal scores preserve baseline position.

**Verified synthetic.** The labeled fixture ranked an important blocked commitment ahead of a nearer routine deadline, explained the ranking from confirmed evidence, and kept resolved, expired, unpublished, low-confidence and duplicate records out. The comparison uses zero model calls and tokens.

**Not evaluated live.** The comparison runs only by explicit invocation. It uses the existing displayed candidate set. Candidate discovery, owner goals, available-time ranking and usefulness measurements remain open.

On an authorized local Phase 6A database, set `CONTINUUM_OBSERVATION_SHADOW_DSN` and `CONTINUUM_OBSERVATION_SHADOW_OWNER`, then run `go test -run '^TestObservationPriorityReadOnlyShadow$' -v` from `backend/`. Output reports positions, generic evidence labels and total wall time.
