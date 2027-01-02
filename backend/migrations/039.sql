-- P2-03: Unified inference and coding resource budgets, cache-aware token accounting,
-- idempotent single reconciliation, and atomic owner-scoped budget reservations.
-- Purely additive and independent of 038.sql.

ALTER TABLE ai_usage
 ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'inference'
  CHECK (kind IN ('inference','coding','extract')),
 ADD COLUMN IF NOT EXISTS input_tokens integer NOT NULL DEFAULT 0
  CHECK (input_tokens >= 0),
 ADD COLUMN IF NOT EXISTS output_tokens integer NOT NULL DEFAULT 0
  CHECK (output_tokens >= 0),
 ADD COLUMN IF NOT EXISTS cached_input_tokens integer NOT NULL DEFAULT 0
  CHECK (cached_input_tokens >= 0),
 ADD COLUMN IF NOT EXISTS cache_creation_tokens integer NOT NULL DEFAULT 0
  CHECK (cache_creation_tokens >= 0),
 ADD COLUMN IF NOT EXISTS billable_tokens integer NOT NULL DEFAULT 0
  CHECK (billable_tokens >= 0),
 ADD COLUMN IF NOT EXISTS reconciled_at timestamptz,
 ADD COLUMN IF NOT EXISTS run_id uuid;

UPDATE ai_usage
 SET billable_tokens = GREATEST(0, tokens)
 WHERE billable_tokens = 0 AND tokens > 0;

CREATE INDEX IF NOT EXISTS ai_usage_owner_window_kind_idx
 ON ai_usage(owner, created_at, kind);

CREATE UNIQUE INDEX IF NOT EXISTS ai_usage_owner_kind_run_idx
 ON ai_usage(owner, kind, run_id)
 WHERE run_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS budget_reservations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 kind text NOT NULL CHECK (kind IN ('inference','coding','extract')),
 run_id uuid,
 reserved_cents numeric NOT NULL DEFAULT 0 CHECK (reserved_cents >= 0),
 reserved_tokens integer NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
 status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','released','reconciled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 reconciled_at timestamptz
);

CREATE UNIQUE INDEX IF NOT EXISTS budget_reservations_active_run_idx
 ON budget_reservations(owner, kind, run_id)
 WHERE run_id IS NOT NULL AND status = 'active';

CREATE INDEX IF NOT EXISTS budget_reservations_owner_status_idx
 ON budget_reservations(owner, status, expires_at);

CREATE INDEX IF NOT EXISTS budget_reservations_owner_run_idx
 ON budget_reservations(owner, run_id)
 WHERE run_id IS NOT NULL;
