ALTER TABLE runs ADD COLUMN source uuid;
ALTER TABLE runs ADD FOREIGN KEY (owner, source) REFERENCES sources(owner,id) ON DELETE CASCADE;
CREATE INDEX runs_evidence ON runs(owner,source);
