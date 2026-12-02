ALTER TABLE agent_memory_grants
 DROP CONSTRAINT agent_memory_grants_pkey,
 ALTER COLUMN project DROP NOT NULL,
 ADD UNIQUE NULLS NOT DISTINCT (owner,project,agent);
