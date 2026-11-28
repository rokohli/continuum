ALTER TABLE workflows ADD COLUMN automatic boolean NOT NULL DEFAULT false;
ALTER TABLE proactive_suggestions ADD COLUMN preparation_key text NOT NULL DEFAULT '';
ALTER TABLE proactive_suggestions ADD COLUMN preparation_attempts smallint NOT NULL DEFAULT 0;
CREATE INDEX workflows_daily_preparation ON workflows(owner,created_at) WHERE automatic;
ALTER TABLE runs ADD COLUMN reviewed_account text NOT NULL DEFAULT '';
