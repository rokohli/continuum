# Phase 6A sync and trial acceptance

The original [acceptance report](../phase-6a-observation.md) and labeled fixture are preserved. Migration 018 records successful file-scan warnings separately from errors and moves the known legacy skipped-file warning into the new field. Settings shows the last successful sync and the warning.

**Verified live, read-only.** The four-provider account had a successful scan eight minutes before inspection, 139 file checkpoints and 994 indexed sections. One item was skipped. In the sampled 72 hours it had 164 successful sync jobs and eight terminal mount-authorization failures. Another connection belongs to a different local account and is denied by the single configured file owner. The installed stack was at migration 016 in Prepare mode.

**Verified synthetic.** The original database fixture found all eight expected observations with zero additional publications on replay or worker lease reclamation. Calendar resync preserved the remaining source and observation identities. A successful file scan containing an empty document returned a warning with a populated last-sync timestamp and an empty error. A separate legacy-row fixture verified that migration 018 moved only a successful file scan warning and preserved three other errors. Chromium exercised trial opt-in, feedback and preservation of the linked open commitment.

**Blocked for live trial acceptance.** The installed stack needs an authorized local rollout of the trial code and an explicit Observation trial opt-in. Owner usefulness, sustained resource consumption and live precision and recall remain unevaluated.
