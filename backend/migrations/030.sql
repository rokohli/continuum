ALTER TABLE connections DROP CONSTRAINT connections_provider_check;
ALTER TABLE connections ADD CONSTRAINT connections_provider_check
 CHECK(provider IN ('demo','gmail','github','calendar','chatgpt','claude','files','codex','claude-code','cursor','grok','antigravity','continuum'));
