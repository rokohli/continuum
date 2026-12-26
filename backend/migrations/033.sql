ALTER TABLE workflows ADD COLUMN dag boolean NOT NULL DEFAULT false;
ALTER TABLE runs ADD COLUMN depends_on integer[];
ALTER TABLE runs ADD CHECK (depends_on IS NULL OR workflow IS NOT NULL);
