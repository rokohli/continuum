ALTER TABLE connections DROP CONSTRAINT connections_provider_check;
ALTER TABLE connections ADD CONSTRAINT connections_provider_check
 CHECK(provider IN ('demo','gmail','github','calendar','chatgpt','claude','files','codex'));

CREATE TABLE codex_memory_grants (
 owner uuid NOT NULL,
 project uuid NOT NULL,
 token_hash text NOT NULL UNIQUE,
 expires_at timestamptz NOT NULL,
 PRIMARY KEY(owner,project),
 FOREIGN KEY(owner,project) REFERENCES entities(owner,id) ON DELETE CASCADE
);
