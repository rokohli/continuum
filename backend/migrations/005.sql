ALTER TABLE users ADD COLUMN retention_check_at timestamptz NOT NULL DEFAULT now();
CREATE INDEX users_retention_due ON users(retention_check_at);
