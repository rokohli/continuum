ALTER TABLE agent_memory_grants DROP CONSTRAINT agent_memory_grants_agent_check;
ALTER TABLE agent_memory_grants ADD CONSTRAINT agent_memory_grants_agent_check
 CHECK(agent IN ('codex','claude-code','cursor'));

ALTER TABLE connections DROP CONSTRAINT connections_provider_check;
ALTER TABLE connections ADD CONSTRAINT connections_provider_check
 CHECK(provider IN ('demo','gmail','github','calendar','chatgpt','claude','files','codex','claude-code','cursor','grok','antigravity'));
