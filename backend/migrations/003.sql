CREATE INDEX sources_mail_threads ON sources(owner,connection,(metadata->>'Thread'),occurred_at DESC)
 WHERE kind='mail' AND NOT suppressed;
ALTER TABLE memories ADD CONSTRAINT memories_supersession FOREIGN KEY(owner,superseded_by) REFERENCES memories(owner,id) ON DELETE SET NULL (superseded_by);
