ALTER TABLE codex_memory_grants RENAME TO agent_memory_grants;
ALTER TABLE agent_memory_grants
 ADD COLUMN agent text NOT NULL DEFAULT 'codex' CHECK(agent IN ('codex','claude-code')),
 DROP CONSTRAINT codex_memory_grants_pkey,
 ADD PRIMARY KEY(owner,project,agent);
ALTER TABLE agent_memory_grants ALTER COLUMN agent DROP DEFAULT;

ALTER TABLE connections DROP CONSTRAINT connections_provider_check;
ALTER TABLE connections ADD CONSTRAINT connections_provider_check
 CHECK(provider IN ('demo','gmail','github','calendar','chatgpt','claude','files','codex','claude-code'));
