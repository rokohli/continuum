CREATE TABLE automatic_external_reservations (
 owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 reserved_at timestamptz NOT NULL DEFAULT now(),
 actions integer NOT NULL CHECK (actions > 0)
);
CREATE INDEX automatic_external_reservations_owner_time ON automatic_external_reservations(owner,reserved_at);

-- Preserve the active window from the previous queue-event accounting.
INSERT INTO automatic_external_reservations(owner,reserved_at,actions)
SELECT owner,created_at,actions FROM (
 SELECT e.owner,e.created_at,CASE WHEN r.workflow IS NULL THEN 1 ELSE (
  SELECT count(*) FROM runs step WHERE (step.owner,step.workflow)=(r.owner,r.workflow)
  AND step.tool NOT IN('file.create','file.edit','file.replace','file.rename','file.move','file.mkdir','file.restore','task.update','email.draft')
 ) END AS actions
 FROM run_events e JOIN runs r ON (r.owner,r.id)=(e.owner,e.run)
 WHERE e.stage='queued' AND e.data->>'autoApproved'='full' AND e.created_at>now()-interval '24 hours'
) recent WHERE actions>0;
