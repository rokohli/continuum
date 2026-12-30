-- P1-22 Slice 2: Add owner_takeover_required run state and scrub browser action titles.

ALTER TABLE runs DROP CONSTRAINT IF EXISTS runs_state_check;
ALTER TABLE runs ADD CONSTRAINT runs_state_check
 CHECK(state IN ('approval','queued','executing','verified','observed','uncertain','failed','rejected','cancelled','expired','owner_takeover_required'));

CREATE OR REPLACE FUNCTION activity_action_title(tool text, payload jsonb) RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
 SELECT concise_activity_title(CASE tool
 WHEN 'coding.run' THEN concat_ws(' · ','Coding task',nullif(payload->>'repository',''))
 WHEN 'github.comment' THEN concat_ws(' ','Comment on',nullif(payload->>'repository',''),nullif('#'||(payload->>'number'),'#'))
 WHEN 'task.update' THEN 'Update task'
 WHEN 'file.create' THEN concat_ws(' · ','Create document',nullif(payload#>>'{file,path}',''))
 WHEN 'file.edit' THEN concat_ws(' · ','Edit document',nullif(payload#>>'{file,path}',''))
 WHEN 'file.replace' THEN concat_ws(' · ','Replace document',nullif(payload#>>'{file,path}',''))
 WHEN 'file.rename' THEN concat_ws(' · ','Rename document',nullif(payload#>>'{file,path}',''))
 WHEN 'file.move' THEN concat_ws(' · ','Move document',nullif(payload#>>'{file,path}',''))
 WHEN 'file.mkdir' THEN concat_ws(' · ','Create folder',nullif(payload#>>'{file,path}',''))
 WHEN 'file.restore' THEN concat_ws(' · ','Restore document',nullif(payload#>>'{file,path}',''))
 WHEN 'browser.inspect' THEN 'Inspect web page'
 WHEN 'browser.submit' THEN 'Submit web form'
 ELSE coalesce(nullif(payload->>'subject',''),nullif(payload->>'title',''),'Prepared action') END)
$$;
