CREATE TABLE computer_use_policies (
 owner uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
 browser_enabled boolean NOT NULL DEFAULT false,
 desktop_enabled boolean NOT NULL DEFAULT false,
 allow_writes boolean NOT NULL DEFAULT false,
 allow_downloads boolean NOT NULL DEFAULT false,
 allow_uploads boolean NOT NULL DEFAULT false,
 isolated_profile boolean NOT NULL DEFAULT true CHECK (isolated_profile = true),
 credential_mode text NOT NULL DEFAULT 'owner_takeover_only' CHECK (credential_mode = 'owner_takeover_only'),
 allowed_origins jsonb NOT NULL DEFAULT '[]',
 allowed_apps jsonb NOT NULL DEFAULT '[]',
 max_download_bytes integer NOT NULL DEFAULT 5242880 CHECK (max_download_bytes BETWEEN 0 AND 52428800),
 emergency_stop boolean NOT NULL DEFAULT false,
 stopped_at timestamptz,
 stop_reason text NOT NULL DEFAULT '',
 policy_version integer NOT NULL DEFAULT 1,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE computer_use_hosts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner uuid NOT NULL REFERENCES users ON DELETE CASCADE,
 label text NOT NULL,
 fingerprint text NOT NULL,
 token_hash text NOT NULL,
 browser_allowed boolean NOT NULL DEFAULT false,
 desktop_allowed boolean NOT NULL DEFAULT false,
 profile_id text NOT NULL,
 status text NOT NULL DEFAULT 'paired' CHECK (status IN ('paired','revoked')),
 paired_at timestamptz NOT NULL DEFAULT now(),
 revoked_at timestamptz,
 UNIQUE(owner, id)
);
CREATE INDEX computer_use_hosts_owner_status ON computer_use_hosts(owner, status, paired_at DESC);
