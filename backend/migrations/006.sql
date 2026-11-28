ALTER TABLE runs ADD COLUMN parent_run uuid;
ALTER TABLE runs ADD FOREIGN KEY(owner,parent_run) REFERENCES runs(owner,id) ON DELETE CASCADE;
